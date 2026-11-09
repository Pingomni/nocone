package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/Pingomni/nocone/internal/db"
)

// VerifySecondFactor finishes a sign-in with an authenticator or recovery code.
func (s *Service) VerifySecondFactor(ctx context.Context, ticket, code string, client Client) (User, string, error) {
	var user User
	var sealed []byte
	var lastStep int64
	var attempts int
	hash := hashToken(ticket)
	err := s.pool.QueryRow(ctx, `
		SELECT u.id::text, u.tenant_id::text, u.username, u.display_name, u.role, u.must_change_password, u.totp_secret, u.totp_last_step, t.attempts
		FROM two_factor_tickets t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.expires_at > now() AND u.disabled_at IS NULL AND u.totp_secret IS NOT NULL`, hash).
		Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role, &user.MustChangePassword, &sealed, &lastStep, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrTicketInvalid
	}
	if err != nil {
		return User{}, "", fmt.Errorf("look up ticket: %w", err)
	}
	user.TwoFactorEnabled = true
	if err := s.checkLock(ctx, user.Username, client.IP); err != nil {
		return User{}, "", err
	}
	secretKey, err := s.box.Open(sealed, totpContext(user.ID))
	if err != nil {
		return User{}, "", fmt.Errorf("open two-factor secret: %w", err)
	}

	matched, method, err := s.consumeCode(ctx, user, secretKey, normalizeCode(code), lastStep)
	if err != nil {
		return User{}, "", err
	}
	if !matched {
		s.recordFailure(ctx, user.Username, client, user.TenantID)
		if attempts+1 >= maxTicketTries {
			if _, err := s.pool.Exec(ctx, `DELETE FROM two_factor_tickets WHERE token_hash = $1`, hash); err != nil {
				return User{}, "", fmt.Errorf("end ticket: %w", err)
			}
			return User{}, "", ErrTicketInvalid
		}
		if _, err := s.pool.Exec(ctx, `UPDATE two_factor_tickets SET attempts = attempts + 1 WHERE token_hash = $1`, hash); err != nil {
			return User{}, "", fmt.Errorf("count attempt: %w", err)
		}
		return User{}, "", ErrInvalidCredentials
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM two_factor_tickets WHERE token_hash = $1`, hash); err != nil {
		return User{}, "", fmt.Errorf("end ticket: %w", err)
	}
	token, err := s.startSession(ctx, user, client, method)
	if err != nil {
		return User{}, "", err
	}
	return user, token, nil
}

// consumeCode accepts a code once. The conditional updates make two simultaneous uses of the
// same code impossible, because only one can change the row.
func (s *Service) consumeCode(ctx context.Context, user User, secretKey []byte, code string, lastStep int64) (bool, string, error) {
	if step, ok := matchTOTP(secretKey, code, lastStep, time.Now()); ok {
		tag, err := s.pool.Exec(ctx, `UPDATE users SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2`, user.ID, step)
		if err != nil {
			return false, "", fmt.Errorf("record code: %w", err)
		}
		return tag.RowsAffected() == 1, "authenticator", nil
	}
	if len(code) != recoveryLen {
		return false, "", nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE recovery_codes SET used_at = now() WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, user.ID, hashToken(code))
	if err != nil {
		return false, "", fmt.Errorf("use recovery code: %w", err)
	}
	return tag.RowsAffected() == 1, "recovery_code", nil
}

func totpContext(userID string) string { return "totp:" + userID }

// checkPassword verifies a signed-in user's current password, sharing the sign-in lockout so
// that a stolen session can't be used to guess the password.
func (s *Service) checkPassword(ctx context.Context, user User, password string, client Client) error {
	if err := s.checkLock(ctx, user.Username, client.IP); err != nil {
		return err
	}
	var hash, subject string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash, COALESCE(oidc_subject, '') FROM users WHERE id = $1`, user.ID).Scan(&hash, &subject); err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	var ok bool
	var err error
	if directory := s.ldap.Load(); directory != nil && strings.HasPrefix(subject, ldapSubjectPrefix) {
		// A directory account's password lives in the directory, so that is where it's checked. This
		// lets directory accounts set up two-factor sign-in when their tenant requires it.
		found, derr := directory.authenticate(ctx, user.Username, password, client)
		switch {
		case derr == nil:
			ok = found.ID == user.ID
		case errors.Is(derr, ErrInvalidCredentials):
		default:
			return derr
		}
	} else if ok, err = s.verify(ctx, hash, password); err != nil {
		return err
	}
	if !ok {
		s.recordFailure(ctx, user.Username, client, user.TenantID)
		return FormError("Your current password isn't right.")
	}
	return nil
}

// ChangePassword sets a new password and ends the user's other sessions.
func (s *Service) ChangePassword(ctx context.Context, user User, keepToken, current, next string, client Client) error {
	if err := ValidateNewPassword(next); err != nil {
		return FormError(capitalize(err.Error()) + ".")
	}
	if current == next {
		return FormError("Choose a password different from your current one.")
	}
	if err := s.checkPassword(ctx, user, current, client); err != nil {
		return err
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = false, updated_at = now() WHERE id = $1`, user.ID, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, user.ID, hashToken(keepToken)); err != nil {
			return err
		}
		// A sign-in half done with the old password can't be finished with it either.
		if _, err := tx.Exec(ctx, `DELETE FROM two_factor_tickets WHERE user_id = $1`, user.ID); err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "user.password_change", user.Username, client.IP, nil)
	})
}

// TwoFactorSetup is what a user needs to add NOCOne to an authenticator app.
type TwoFactorSetup struct {
	Key   string `json:"key"`
	URI   string `json:"uri"`
	QRPNG string `json:"qr_png"`
}

// BeginTwoFactor creates a pending secret. It takes effect only once a code from it is confirmed.
func (s *Service) BeginTwoFactor(ctx context.Context, user User, password string, client Client) (TwoFactorSetup, error) {
	if user.TwoFactorEnabled {
		return TwoFactorSetup{}, FormError("Two-factor sign-in is already on.")
	}
	if err := s.checkPassword(ctx, user, password, client); err != nil {
		return TwoFactorSetup{}, err
	}
	key, err := newTOTPSecret()
	if err != nil {
		return TwoFactorSetup{}, err
	}
	sealed, err := s.box.Seal(key, totpContext(user.ID))
	if err != nil {
		return TwoFactorSetup{}, err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET totp_pending = $2 WHERE id = $1`, user.ID, sealed); err != nil {
		return TwoFactorSetup{}, fmt.Errorf("store pending secret: %w", err)
	}
	uri := totpURI(user.Username, key)
	png, err := qrcode.Encode(uri, qrcode.Medium, 240)
	if err != nil {
		return TwoFactorSetup{}, fmt.Errorf("draw QR code: %w", err)
	}
	return TwoFactorSetup{
		Key:   totpEncoding.EncodeToString(key),
		URI:   uri,
		QRPNG: "data:image/png;base64," + base64.StdEncoding.EncodeToString(bytes.Clone(png)),
	}, nil
}

// EnableTwoFactor confirms the pending secret with a code and returns one-time recovery codes.
func (s *Service) EnableTwoFactor(ctx context.Context, user User, keepToken, code string, client Client) ([]string, error) {
	var sealed []byte
	if err := s.pool.QueryRow(ctx, `SELECT totp_pending FROM users WHERE id = $1`, user.ID).Scan(&sealed); err != nil {
		return nil, fmt.Errorf("read pending secret: %w", err)
	}
	if sealed == nil {
		return nil, FormError("Start setup again.")
	}
	key, err := s.box.Open(sealed, totpContext(user.ID))
	if err != nil {
		return nil, fmt.Errorf("open pending secret: %w", err)
	}
	step, ok := matchTOTP(key, normalizeCode(code), 0, time.Now())
	if !ok {
		return nil, FormError("That code isn't right. Check your authenticator app and try again.")
	}
	codes := make([]string, 10)
	for i := range codes {
		if codes[i], err = newRecoveryCode(); err != nil {
			return nil, err
		}
	}
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_secret = $2, totp_pending = NULL, totp_last_step = $3, updated_at = now() WHERE id = $1`, user.ID, sealed, step); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, user.ID); err != nil {
			return err
		}
		for _, c := range codes {
			if _, err := tx.Exec(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2)`, user.ID, hashToken(normalizeCode(c))); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, user.ID, hashToken(keepToken)); err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "user.2fa_enable", user.Username, client.IP, nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// DisableTwoFactor turns two-factor sign-in off after checking the password.
func (s *Service) DisableTwoFactor(ctx context.Context, user User, password string, client Client) error {
	if err := s.checkPassword(ctx, user, password, client); err != nil {
		return err
	}
	return s.clearTwoFactor(ctx, user.TenantID, user.ID, user.ID, user.Username, user.Username, "user.2fa_disable", client.IP)
}

func (s *Service) clearTwoFactor(ctx context.Context, tenantID, userID, actorID, actorName, target, action, ip string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_secret = NULL, totp_pending = NULL, totp_last_step = 0, updated_at = now() WHERE id = $1 AND tenant_id = $2`, userID, tenantID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, userID); err != nil {
			return err
		}
		return Audit(ctx, tx, tenantID, actorID, actorName, action, target, ip, nil)
	})
}

// Account is a user as shown on the administration page.
type Account struct {
	ID               string     `json:"id"`
	Username         string     `json:"username"`
	DisplayName      string     `json:"display_name"`
	Role             string     `json:"role"`
	Disabled         bool       `json:"disabled"`
	TwoFactorEnabled bool       `json:"two_factor_enabled"`
	MustChange       bool       `json:"must_change_password"`
	LastLoginAt      *time.Time `json:"last_login_at"`
	CreatedAt        time.Time  `json:"created_at"`
	Scoped           bool       `json:"scoped"`
	Groups           []string   `json:"groups"`
	Access           []Access   `json:"access"`
	CustomRoleID     string     `json:"custom_role_id"`
}

// Access is one group or device a scoped user may reach.
type Access struct {
	Kind     string `json:"kind"` // "group" or "device"
	ID       string `json:"id"`
	ViewOnly bool   `json:"view_only"`
}

// ListUsers returns the accounts in the admin's tenant. The users table has no row-level
// security because sign-in reads it before a tenant is known, so every query here filters by tenant.
func (s *Service) ListUsers(ctx context.Context, tenantID string) ([]Account, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, username, display_name, role, disabled_at IS NOT NULL, totp_secret IS NOT NULL, must_change_password, last_login_at, created_at, scoped,
			ARRAY(SELECT a.group_id::text FROM user_group_access a WHERE a.user_id = users.id),
			COALESCE((SELECT jsonb_agg(jsonb_build_object('kind', 'group', 'id', a.group_id, 'view_only', a.view_only)) FROM user_group_access a WHERE a.user_id = users.id), '[]')
			  || COALESCE((SELECT jsonb_agg(jsonb_build_object('kind', 'device', 'id', a.device_id, 'view_only', a.view_only)) FROM user_device_access a WHERE a.user_id = users.id), '[]'),
			COALESCE(custom_role_id::text, '')
		FROM users WHERE tenant_id = $1 ORDER BY username`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Username, &a.DisplayName, &a.Role, &a.Disabled, &a.TwoFactorEnabled, &a.MustChange, &a.LastLoginAt, &a.CreatedAt, &a.Scoped, &a.Groups, &a.Access, &a.CustomRoleID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func validRole(role string) bool { return role == "admin" || role == "operator" || role == "viewer" }

// AdminCreateUser adds an account whose password must be changed at first sign-in.
func (s *Service) AdminCreateUser(ctx context.Context, admin User, username, displayName, role, password, ip string) error {
	name := NormalizeUsername(username)
	if name == "" || len(name) > maxUsernameLen {
		return FormError("Enter a username.")
	}
	if !validRole(role) {
		return FormError("Choose a role.")
	}
	if err := ValidateNewPassword(password); err != nil {
		return FormError(capitalize(err.Error()) + ".")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO users (tenant_id, username, display_name, password_hash, role, must_change_password)
			VALUES ($1, $2, $3, $4, $5, true)`, admin.TenantID, name, displayName, hash, role)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return FormError("That username is already taken.")
		}
		if err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.create", name, ip, map[string]any{"role": role})
	})
}

// errProtected stops a tenant administrator changing an installation administrator who lives in
// the same tenant. Their password, second factor, role and scope would otherwise be one reset
// away from the whole installation.
var errProtected = FormError("Only an installation administrator can change this account, because it is an installation administrator or can work in another tenant.")

// guardTarget refuses a change to a platform administrator unless the actor is one too.
func guardTarget(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, admin User, id string) error {
	if admin.PlatformAdmin {
		return nil
	}
	var protected bool
	// An account that can also work in another tenant is protected too: resetting it would hand
	// that other tenant's access to someone who has none there.
	err := q.QueryRow(ctx, `
		SELECT u.platform_admin OR EXISTS (
			SELECT 1 FROM user_tenant_access x WHERE x.user_id = u.id AND x.tenant_id <> u.tenant_id)
		FROM users u WHERE u.id = $1 AND u.tenant_id = $2`, id, admin.TenantID).Scan(&protected)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if protected {
		return errProtected
	}
	return nil
}

// UpdateUser changes an account's name, role or disabled state. It refuses any change that
// would leave the tenant with no working administrator.
func (s *Service) UpdateUser(ctx context.Context, admin User, id, displayName, role string, disabled bool, ip string) error {
	if !validRole(role) {
		return FormError("Choose a role.")
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if err := guardTarget(ctx, tx, admin, id); err != nil {
			return err
		}
		if role != "admin" || disabled {
			rows, err := tx.Query(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND role = 'admin' AND disabled_at IS NULL FOR UPDATE`, admin.TenantID)
			if err != nil {
				return err
			}
			others, isAdmin := 0, false
			for rows.Next() {
				var adminID string
				if err := rows.Scan(&adminID); err != nil {
					rows.Close()
					return err
				}
				if adminID == id {
					isAdmin = true
				} else {
					others++
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if isAdmin && others == 0 {
				return FormError("This is the last administrator. Make another user an administrator first.")
			}
		}
		var username string
		err := tx.QueryRow(ctx, `
			UPDATE users SET display_name = $3, role = $4, custom_role_id = CASE WHEN $4 = 'viewer' THEN custom_role_id END,
				disabled_at = CASE WHEN $5 THEN COALESCE(disabled_at, now()) ELSE NULL END, updated_at = now()
			WHERE id = $1 AND tenant_id = $2 RETURNING username`, id, admin.TenantID, displayName, role, disabled).Scan(&username)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if disabled {
			// A disabled account's sessions and API tokens end, so they don't come back with it.
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		if role == "admin" {
			// Administrators always see every device, so a promoted user's device limit goes.
			if _, err := tx.Exec(ctx, `UPDATE users SET scoped = false WHERE id = $1`, id); err != nil {
				return err
			}
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.update", username, ip, map[string]any{"role": role, "disabled": disabled})
	})
}

// SetUserScope limits a user to some device groups, or lifts the limit. Administrators can't be
// scoped, because they manage the groups themselves.
func (s *Service) SetUserScope(ctx context.Context, admin User, id string, scoped bool, access []Access, ip string) error {
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if err := guardTarget(ctx, tx, admin, id); err != nil {
			return err
		}
		var username, role string
		err := tx.QueryRow(ctx, `SELECT username, role FROM users WHERE id = $1 AND tenant_id = $2`, id, admin.TenantID).Scan(&username, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if scoped && role == "admin" {
			return FormError("Administrators always see every device.")
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET scoped = $2, updated_at = now() WHERE id = $1`, id, scoped); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_group_access WHERE user_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_device_access WHERE user_id = $1`, id); err != nil {
			return err
		}
		groups, devices, viewOnly := 0, 0, 0
		for _, a := range access {
			if !scoped {
				break
			}
			// Selecting through device_groups and devices means row-level security rejects another
			// tenant's groups and devices.
			var sql string
			switch a.Kind {
			case "group":
				sql = `INSERT INTO user_group_access (user_id, group_id, view_only) SELECT $1, g.id, $3 FROM device_groups g WHERE g.id = $2::uuid ON CONFLICT DO NOTHING`
				groups++
			case "device":
				sql = `INSERT INTO user_device_access (user_id, device_id, view_only) SELECT $1, d.id, $3 FROM devices d WHERE d.id = $2::uuid ON CONFLICT DO NOTHING`
				devices++
			default:
				return FormError("Each entry must be a group or a device.")
			}
			if _, err := tx.Exec(ctx, sql, id, a.ID, a.ViewOnly); err != nil {
				return err
			}
			if a.ViewOnly {
				viewOnly++
			}
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.scope", username, ip, map[string]any{"scoped": scoped, "groups": groups, "devices": devices, "view_only": viewOnly})
	})
}

// ErrUserNotFound means no such account exists in the tenant.
var ErrUserNotFound = errors.New("user not found")

// ResetPassword sets a temporary password, requires a change at next sign-in and ends all sessions.
func (s *Service) ResetPassword(ctx context.Context, admin User, id, password, ip string) error {
	if err := ValidateNewPassword(password); err != nil {
		return FormError(capitalize(err.Error()) + ".")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if err := guardTarget(ctx, tx, admin, id); err != nil {
			return err
		}
		var username string
		err := tx.QueryRow(ctx, `
			UPDATE users SET password_hash = $3, must_change_password = true, updated_at = now()
			WHERE id = $1 AND tenant_id = $2 RETURNING username`, id, admin.TenantID, hash).Scan(&username)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		// A reset usually means the account was lost or taken, so its API tokens go too, rather than
		// coming back once the new password is set.
		if _, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM two_factor_tickets WHERE user_id = $1`, id); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.password_reset", username, ip, nil)
	})
}

// ResetTwoFactor lets an administrator recover a user who lost their authenticator.
func (s *Service) ResetTwoFactor(ctx context.Context, admin User, id, ip string) error {
	if err := guardTarget(ctx, s.pool, admin, id); err != nil {
		return err
	}
	var username string
	err := s.pool.QueryRow(ctx, `SELECT username FROM users WHERE id = $1 AND tenant_id = $2`, id, admin.TenantID).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	return s.clearTwoFactor(ctx, admin.TenantID, id, admin.ID, admin.Username, username, "user.2fa_reset", ip)
}

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	ID        int64          `json:"id"`
	ActorName string         `json:"actor_name"`
	Action    string         `json:"action"`
	Target    string         `json:"target"`
	IP        string         `json:"ip"`
	Detail    map[string]any `json:"detail"`
	At        time.Time      `json:"at"`
}

// ListAudit returns a tenant's audit records, newest first. beforeID pages backwards; 0 starts at the newest.
func (s *Service) ListAudit(ctx context.Context, tenantID string, beforeID int64, limit int) ([]AuditEntry, error) {
	out := []AuditEntry{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, actor_name, action, target, ip, detail, at FROM audit_log
			WHERE ($1 = 0 OR id < $1) ORDER BY id DESC LIMIT $2`, beforeID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e AuditEntry
			if err := rows.Scan(&e.ID, &e.ActorName, &e.Action, &e.Target, &e.IP, &e.Detail, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// ExportAudit returns audit records after an ID, oldest first, so that an export can resume.
func (s *Service) ExportAudit(ctx context.Context, tenantID string, afterID int64, limit int) ([]AuditEntry, error) {
	out := []AuditEntry{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, actor_name, action, target, ip, detail, at FROM audit_log WHERE id > $1 ORDER BY id LIMIT $2`, afterID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e AuditEntry
			if err := rows.Scan(&e.ID, &e.ActorName, &e.Action, &e.Target, &e.IP, &e.Detail, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	first := s[0]
	if first >= 'a' && first <= 'z' {
		return string(first-32) + s[1:]
	}
	return s
}

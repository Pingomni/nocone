// Package auth handles accounts, sign-in, sessions and lockout.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

var (
	// ErrInvalidCredentials is returned for any failed sign-in, so a caller can't tell
	// a wrong password from an unknown or disabled account.
	ErrInvalidCredentials = errors.New("invalid credentials")
	// ErrUnauthenticated means the session token is missing, expired or revoked.
	ErrUnauthenticated = errors.New("unauthenticated")
)

// TwoFactorRequired is returned when the password was right but a code is still needed.
type TwoFactorRequired struct{ Ticket string }

func (e *TwoFactorRequired) Error() string { return "two-factor code required" }

// ErrTicketInvalid means the two-factor step expired or had too many wrong codes.
var ErrTicketInvalid = errors.New("two-factor sign-in expired")

// FormError is a problem the user can fix, with a message fit to show them.
type FormError string

func (e FormError) Error() string { return string(e) }

// LockedError is returned when too many recent sign-in failures block another attempt.
type LockedError struct{ RetryAfter time.Duration }

func (e *LockedError) Error() string { return "too many failed sign-in attempts" }

const (
	lockWindow      = 15 * time.Minute
	maxFailsPerPair = 5  // same username from the same address
	maxFailsPerUser = 20 // same username from anywhere, against distributed guessing
	maxFailsPerIP   = 50 // any username from one address, against password spraying
	maxUsernameLen  = 128
	maxHashWorkers  = 4
	ticketLifetime  = 5 * time.Minute
	maxTicketTries  = 5
)

// User is an authenticated account.
type User struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	// HomeTenantID is the tenant the account belongs to. TenantID differs from it while the user
	// works in another tenant they've been let into.
	HomeTenantID string `json:"home_tenant_id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Role         string `json:"role"`
	// MustChangePassword is set for an account an administrator created or reset.
	MustChangePassword bool `json:"must_change_password"`
	TwoFactorEnabled   bool `json:"two_factor_enabled"`
	// Scoped users see only the devices in Groups, and the Devices named one by one. Those of
	// them in ViewOnly they can look at but not change.
	Scoped   bool     `json:"scoped"`
	Groups   []string `json:"groups"`
	Devices  []string `json:"devices"`
	ViewOnly []string `json:"view_only"`
	// Permissions are what a custom role grants on top of the viewer role.
	Permissions []string `json:"permissions"`
	// PlatformAdmin may create tenants, across the whole installation.
	PlatformAdmin bool `json:"platform_admin"`
	// Organization is what the tenant's administrators call it.
	Organization string `json:"organization"`
	// TwoFactorRequired means this account must set up two-factor sign-in before doing anything else.
	TwoFactorRequired bool `json:"two_factor_setup_required"`
	// ViaToken is set when the request used an API token rather than a browser session.
	ViaToken bool `json:"-"`
}

// Client identifies where a request came from, for lockout and auditing.
type Client struct {
	IP        string
	UserAgent string
}

// Service implements sign-in and session handling.
type Service struct {
	ldap     atomic.Pointer[LDAP]
	pool     *pgxpool.Pool
	idle     time.Duration
	absolute time.Duration
	// hashSlots caps concurrent password hashing, which is deliberately memory-hungry,
	// so a burst of sign-in requests can't exhaust the server.
	hashSlots chan struct{}
	dummyHash string
	box       *secret.Box
}

// NewService creates a Service with the given session lifetimes.
func NewService(pool *pgxpool.Pool, box *secret.Box, idle, absolute time.Duration) (*Service, error) {
	dummy, err := HashPassword("nocone-timing-equaliser")
	if err != nil {
		return nil, err
	}
	return &Service{pool: pool, box: box, idle: idle, absolute: absolute, hashSlots: make(chan struct{}, maxHashWorkers), dummyHash: dummy}, nil
}

// NormalizeUsername returns the stored form of a username.
func NormalizeUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// Login verifies credentials and returns the user and a new session token.
func (s *Service) Login(ctx context.Context, username, password string, client Client) (User, string, error) {
	name := NormalizeUsername(username)
	if name == "" || len(name) > maxUsernameLen || len(password) > maxPasswordLen {
		return User{}, "", ErrInvalidCredentials
	}
	if err := s.checkLock(ctx, name, client.IP); err != nil {
		return User{}, "", err
	}

	var user User
	var hash, subject string
	var scimManaged bool
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, tenant_id::text, username, display_name, role, must_change_password, totp_secret IS NOT NULL, password_hash, COALESCE(oidc_subject, ''), scim_managed
		FROM users WHERE username = $1 AND disabled_at IS NULL AND `+db.TenantActive, name).
		Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role, &user.MustChangePassword, &user.TwoFactorEnabled, &hash, &subject, &scimManaged)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", fmt.Errorf("look up user: %w", err)
	}
	// A local account always uses its own password, so administrators can still get in when the
	// directory is down, and a directory entry can't take over a local name.
	method := "password"
	directory := s.ldap.Load()
	if directory != nil && (!found || strings.HasPrefix(subject, ldapSubjectPrefix) || (scimManaged && subject == "")) {
		method = "ldap"
		user, err = directory.authenticate(ctx, name, password, client)
		if errors.Is(err, ErrInvalidCredentials) {
			s.recordFailure(ctx, name, client, user.TenantID)
			return User{}, "", ErrInvalidCredentials
		}
		if err != nil {
			return User{}, "", err
		}
	} else {
		if !found {
			hash = s.dummyHash // same work as a real check, so timing doesn't reveal the account exists
		}
		ok, err := s.verify(ctx, hash, password)
		if err != nil {
			return User{}, "", err
		}
		if !found || !ok {
			s.recordFailure(ctx, name, client, user.TenantID)
			return User{}, "", ErrInvalidCredentials
		}
	}

	if user.TwoFactorEnabled {
		ticket, err := newToken()
		if err != nil {
			return User{}, "", err
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO two_factor_tickets (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
			hashToken(ticket), user.ID, time.Now().Add(ticketLifetime)); err != nil {
			return User{}, "", fmt.Errorf("create two-factor ticket: %w", err)
		}
		return User{}, "", &TwoFactorRequired{Ticket: ticket}
	}
	token, err := s.startSession(ctx, user, client, method)
	if err != nil {
		return User{}, "", err
	}
	return user, token, nil
}

// startSession creates a session and clears the failures for this username and address.
func (s *Service) startSession(ctx context.Context, user User, client Client, method string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM login_failures WHERE username = $1 AND ip = $2`, user.Username, client.IP); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO sessions (token_hash, user_id, expires_at, ip, user_agent)
			VALUES ($1, $2, $3, $4, $5)`,
			hashToken(token), user.ID, time.Now().Add(s.absolute), client.IP, truncate(client.UserAgent, 512)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, user.ID); err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "auth.login", user.Username, client.IP, map[string]any{"method": method})
	})
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return token, nil
}

func (s *Service) verify(ctx context.Context, hash, password string) (bool, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return VerifyPassword(hash, password)
}

func (s *Service) checkLock(ctx context.Context, username, ip string) error {
	var pair, user, addr int
	var oldest *time.Time
	since := time.Now().Add(-lockWindow)
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE username = $1 AND ip = $2),
		       count(*) FILTER (WHERE username = $1),
		       count(*) FILTER (WHERE ip = $2),
		       min(at) FILTER (WHERE username = $1 OR ip = $2)
		FROM login_failures WHERE at > $3 AND (username = $1 OR ip = $2)`, username, ip, since).
		Scan(&pair, &user, &addr, &oldest)
	if err != nil {
		return fmt.Errorf("check lockout: %w", err)
	}
	if pair < maxFailsPerPair && user < maxFailsPerUser && addr < maxFailsPerIP {
		return nil
	}
	retry := lockWindow
	if oldest != nil {
		retry = time.Until(oldest.Add(lockWindow))
	}
	return &LockedError{RetryAfter: max(retry, time.Second)}
}

// recordFailure stores a failed attempt. A failure to write it is logged rather than returned,
// because the caller is already reporting a failed sign-in.
func (s *Service) recordFailure(ctx context.Context, username string, client Client, tenantID string) {
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO login_failures (username, ip) VALUES ($1, $2)`, username, client.IP); err != nil {
			return err
		}
		return Audit(ctx, tx, tenantID, "", truncate(username, maxUsernameLen), "auth.login_failed", truncate(username, maxUsernameLen), client.IP, nil)
	})
	if err != nil {
		slog.Error("record sign-in failure", "error", err)
	}
}

// Authenticate resolves a session token to its user and keeps the session alive.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrUnauthenticated
	}
	var user User
	var lastSeen time.Time
	var customRole string
	var awayGroups []string
	var away bool
	hash := hashToken(token)
	err := s.pool.QueryRow(ctx, `
		-- In another tenant, the session works with the role granted there, and the device groups and
		-- custom role of a sign-in rule if that gave it; if that access has been taken away, it is back in the user's own tenant.
		SELECT u.id::text, t.id::text, u.tenant_id::text, u.username, u.display_name, COALESCE(x.role, u.role), u.must_change_password, u.totp_secret IS NOT NULL,
			CASE WHEN x.role IS NULL THEN u.scoped ELSE x.scoped END, COALESCE(x.group_ids::text[], '{}'), x.role IS NOT NULL,
			`+scopeColumns+`, s.last_seen_at,
			COALESCE((CASE WHEN x.role IS NULL THEN u.custom_role_id ELSE x.custom_role_id END)::text, ''), u.platform_admin, COALESCE(NULLIF(t.organization, ''), t.name),
			t.require_two_factor AND u.totp_secret IS NULL AND `+passwordSignIn+`
		FROM sessions s JOIN users u ON u.id = s.user_id
		LEFT JOIN user_tenant_access x ON x.user_id = u.id AND x.tenant_id = s.tenant_id AND x.tenant_id <> u.tenant_id
		JOIN tenants t ON t.id = COALESCE(x.tenant_id, u.tenant_id)
		WHERE s.token_hash = $1 AND s.expires_at > now() AND s.last_seen_at > $2 AND u.disabled_at IS NULL AND u.`+db.TenantActive+` AND t.suspended_at IS NULL
		  AND (t.idle_minutes IS NULL OR s.last_seen_at > now() - make_interval(mins => t.idle_minutes))`,
		hash, time.Now().Add(-s.idle)).
		Scan(&user.ID, &user.TenantID, &user.HomeTenantID, &user.Username, &user.DisplayName, &user.Role, &user.MustChangePassword, &user.TwoFactorEnabled, &user.Scoped, &awayGroups, &away, &user.Groups, &user.Devices, &user.ViewOnly, &lastSeen, &customRole, &user.PlatformAdmin, &user.Organization, &user.TwoFactorRequired)
	if err == nil && away {
		user.Groups, user.Devices, user.ViewOnly = awayGroups, nil, nil // their own tenant's limits don't apply elsewhere
	}
	if err == nil && !user.Scoped {
		user.Groups, user.Devices, user.ViewOnly = nil, nil, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthenticated
	}
	if err != nil {
		return User{}, fmt.Errorf("look up session: %w", err)
	}
	if user.Permissions, err = s.rolePermissions(ctx, user.TenantID, customRole); err != nil {
		return User{}, fmt.Errorf("read role: %w", err)
	}
	if time.Since(lastSeen) > time.Minute {
		if _, err := s.pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() WHERE token_hash = $1`, hash); err != nil {
			slog.Warn("update session activity", "error", err)
		}
	}
	return user, nil
}

// Logout revokes a session and records it.
func (s *Service) Logout(ctx context.Context, token string, user User, client Client) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token)); err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "auth.logout", user.Username, client.IP, nil)
	})
}

// Cleanup removes expired sessions and old failure records.
func (s *Service) Cleanup(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now() OR last_seen_at < $1`, time.Now().Add(-s.idle)); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM two_factor_tickets WHERE expires_at < now()`); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM login_failures WHERE at < $1`, time.Now().Add(-lockWindow))
	return err
}

// CreateUser adds an account, creating the tenant if needed.
func CreateUser(ctx context.Context, pool *pgxpool.Pool, tenantName, username, displayName, role, password string) error {
	name := NormalizeUsername(username)
	if name == "" || len(name) > maxUsernameLen {
		return errors.New("username is required")
	}
	if role != "admin" && role != "operator" && role != "viewer" {
		return fmt.Errorf("unknown role %q", role)
	}
	if err := ValidateNewPassword(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	var tenantID, userID string
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO tenants (name, internal_targets) VALUES ($1, true)
			ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id::text`, tenantName).Scan(&tenantID)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, display_name, password_hash, role)
			VALUES ($1, $2, $3, $4, $5) RETURNING id::text`, tenantID, name, displayName, hash, role).Scan(&userID)
	})
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, tenantID, userID, "cli", "user.create", name, "", map[string]any{"role": role})
	})
}

// Audit writes one audit record in the caller's transaction, so it commits with the change it describes.
func Audit(ctx context.Context, tx pgx.Tx, tenantID, actorID, actorName, action, target, ip string, detail map[string]any) error {
	data := []byte("{}")
	if detail != nil {
		encoded, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("encode audit detail: %w", err)
		}
		data = encoded
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_log (tenant_id, actor_id, actor_name, action, target, ip, detail)
		VALUES (NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7)`,
		tenantID, actorID, actorName, action, target, ip, data)
	if err != nil {
		return fmt.Errorf("write audit record: %w", err)
	}
	return nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

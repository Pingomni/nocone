package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// TokenPrefix marks API tokens, so that leaked ones are easy to spot in logs and code scanners.
const TokenPrefix = "noc_"

// APIToken is a token as listed to its owner. The secret part is only shown once, at creation.
type APIToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	ReadOnly   bool       `json:"read_only"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// CreateToken makes an API token for a user and returns its secret value.
func (s *Service) CreateToken(ctx context.Context, user User, name string, readOnly bool, days int, ip string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 {
		return "", FormError("Enter a name of up to 128 characters.")
	}
	if days < 0 || days > 3650 {
		return "", FormError("Expiry must be between 0 and 3650 days.")
	}
	if !readOnly && user.Role == "viewer" && len(user.Permissions) == 0 {
		return "", FormError("Your role can only have read-only tokens.")
	}
	secretPart, err := newToken()
	if err != nil {
		return "", err
	}
	token := TokenPrefix + secretPart
	var expires *time.Time
	if days > 0 {
		t := time.Now().AddDate(0, 0, days)
		expires = &t
	}
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO api_tokens (tenant_id, user_id, name, token_hash, read_only, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			user.TenantID, user.ID, name, hashToken(token), readOnly, expires)
		if err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "token.create", name, ip, map[string]any{"read_only": readOnly, "days": days})
	})
	if err != nil {
		return "", fmt.Errorf("create token: %w", err)
	}
	return token, nil
}

// ListTokens returns a user's own tokens.
func (s *Service) ListTokens(ctx context.Context, user User) ([]APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, name, read_only, expires_at, last_used_at, created_at FROM api_tokens WHERE user_id = $1 ORDER BY created_at DESC`, user.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.Name, &t.ReadOnly, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken deletes one of a user's own tokens.
func (s *Service) RevokeToken(ctx context.Context, user User, id, ip string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2 RETURNING name`, id, user.ID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "token.revoke", name, ip, nil)
	})
}

// AuthenticateToken resolves an API token. A read-only token acts as a viewer, whatever its
// owner's role, and an account with a temporary password can't use tokens at all.
func (s *Service) AuthenticateToken(ctx context.Context, token string) (User, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return User{}, ErrUnauthenticated
	}
	var user User
	var readOnly bool
	var id, customRole string
	hash := hashToken(token)
	err := s.pool.QueryRow(ctx, `
		SELECT t.id::text, t.read_only, u.id::text, u.tenant_id::text, u.username, u.display_name, u.role, u.scoped,
			`+scopeColumns+`,
			COALESCE(u.custom_role_id::text, '')
		FROM api_tokens t JOIN users u ON u.id = t.user_id JOIN tenants tn ON tn.id = u.tenant_id
		WHERE t.token_hash = $1 AND (t.expires_at IS NULL OR t.expires_at > now())
		  AND u.disabled_at IS NULL AND NOT u.must_change_password AND u.`+db.TenantActive+`
		  -- A tenant that requires two-factor sign-in holds tokens to it too, so an account that hasn't
		  -- set it up can't keep working through a token made before the rule.
		  AND NOT (tn.require_two_factor AND u.totp_secret IS NULL AND `+passwordSignIn+`)`, hash).
		Scan(&id, &readOnly, &user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role, &user.Scoped, &user.Groups, &user.Devices, &user.ViewOnly, &customRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthenticated
	}
	if err != nil {
		return User{}, fmt.Errorf("look up token: %w", err)
	}
	if readOnly {
		user.Role = "viewer"
	} else if user.Permissions, err = s.rolePermissions(ctx, user.TenantID, customRole); err != nil {
		return User{}, fmt.Errorf("read role: %w", err)
	}
	user.ViaToken = true
	if _, err := s.pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = now() WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, id); err != nil {
		return User{}, fmt.Errorf("record token use: %w", err)
	}
	return user, nil
}

// passwordSignIn is true for accounts that prove themselves with a password NOCOne checks: local
// accounts and directory (LDAP) accounts. Accounts that sign in at an outside identity provider are
// left to it. A SCIM account with no subject yet signs in through the directory, if anything.
const passwordSignIn = `(u.oidc_subject IS NULL OR u.oidc_subject LIKE 'ldap|%')`

// scopeColumns reads a user u's groups, single devices, and which of either are view only.
const scopeColumns = `ARRAY(SELECT a.group_id::text FROM user_group_access a WHERE a.user_id = u.id),
			ARRAY(SELECT a.device_id::text FROM user_device_access a WHERE a.user_id = u.id),
			ARRAY(SELECT a.group_id::text FROM user_group_access a WHERE a.user_id = u.id AND a.view_only
			      UNION ALL SELECT a.device_id::text FROM user_device_access a WHERE a.user_id = u.id AND a.view_only)`

// DeviceScope returns the groups and devices limiting what a user sees, for db.WithDeviceScope.
// An unscoped user returns nil. A scoped user with neither returns a value matching nothing.
func (u User) DeviceScope() []string {
	if !u.Scoped {
		return nil
	}
	scope := append(append([]string{}, u.Groups...), u.Devices...)
	if len(scope) == 0 {
		return []string{"00000000-0000-0000-0000-000000000000"}
	}
	return scope
}

// FullAccess returns the groups and devices a scoped user may change, not only look at.
func (u User) FullAccess() (groups, devices []string) {
	for _, g := range u.Groups {
		if !slices.Contains(u.ViewOnly, g) {
			groups = append(groups, g)
		}
	}
	for _, d := range u.Devices {
		if !slices.Contains(u.ViewOnly, d) {
			devices = append(devices, d)
		}
	}
	return groups, devices
}

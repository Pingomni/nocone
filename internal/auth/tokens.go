package auth

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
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
	ID       string `json:"id"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"read_only"`
	// Limited is true for a token that may only do what Permissions lists.
	Limited     bool       `json:"limited"`
	Permissions []string   `json:"permissions"`
	Networks    []string   `json:"networks"`
	ExpiresAt   *time.Time `json:"expires_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	LastUsedIP  string     `json:"last_used_ip"`
	CreatedAt   time.Time  `json:"created_at"`
}

// TokenOptions describe a new token.
type TokenOptions struct {
	Name     string
	ReadOnly bool
	Days     int
	// Limited makes the token able to change only what Permissions lists, each of which its owner
	// must be able to do. It then never acts as an administrator, whatever its owner is.
	Limited     bool
	Permissions []string
	// Networks are the addresses or prefixes the token works from. Empty means anywhere.
	Networks []string
}

// CreateToken makes an API token that can do what its owner can, or only read.
func (s *Service) CreateToken(ctx context.Context, user User, name string, readOnly bool, days int, ip string) (string, error) {
	return s.CreateScopedToken(ctx, user, TokenOptions{Name: name, ReadOnly: readOnly, Days: days}, ip)
}

func cleanNetworks(list []string) ([]string, error) {
	out := []string{}
	for _, n := range list {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(n)
		if err != nil {
			addr, aerr := netip.ParseAddr(n)
			if aerr != nil {
				return nil, FormError("Enter each network as an address or a prefix, such as 203.0.113.0/24.")
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		if text := prefix.Masked().String(); !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	if len(out) > 20 {
		return nil, FormError("List at most 20 networks.")
	}
	return out, nil
}

// CreateScopedToken makes an API token for a user and returns its secret value.
func (s *Service) CreateScopedToken(ctx context.Context, user User, o TokenOptions, ip string) (string, error) {
	name := strings.TrimSpace(o.Name)
	if name == "" || len(name) > 128 {
		return "", FormError("Enter a name of up to 128 characters.")
	}
	if o.Days < 0 || o.Days > 3650 {
		return "", FormError("Expiry must be between 0 and 3650 days.")
	}
	if !o.ReadOnly && user.Role == "viewer" && len(user.Permissions) == 0 {
		return "", FormError("Your role can only have read-only tokens.")
	}
	var permissions []string // nil is stored as NULL: not limited
	if o.Limited && !o.ReadOnly {
		permissions = []string{}
		for _, p := range o.Permissions {
			if _, ok := Permissions[p]; !ok {
				return "", FormError("Unknown permission: " + truncate(p, 64) + ".")
			}
			if !user.Can(p) {
				return "", FormError("You can't give a token something your own role doesn't allow: " + strings.ToLower(Permissions[p][:1]) + Permissions[p][1:] + ".")
			}
			if !slices.Contains(permissions, p) {
				permissions = append(permissions, p)
			}
		}
		if len(permissions) == 0 {
			return "", FormError("Choose what the token may do, or make it read-only.")
		}
	}
	networks, err := cleanNetworks(o.Networks)
	if err != nil {
		return "", err
	}
	secretPart, err := newToken()
	if err != nil {
		return "", err
	}
	token := TokenPrefix + secretPart
	var expires *time.Time
	if o.Days > 0 {
		t := time.Now().AddDate(0, 0, o.Days)
		expires = &t
	}
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO api_tokens (tenant_id, user_id, name, token_hash, read_only, expires_at, permissions, allowed_networks) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			user.TenantID, user.ID, name, hashToken(token), o.ReadOnly, expires, permissions, networks)
		if err != nil {
			return err
		}
		return Audit(ctx, tx, user.TenantID, user.ID, user.Username, "token.create", name, ip, map[string]any{"read_only": o.ReadOnly, "days": o.Days, "permissions": permissions, "networks": networks})
	})
	if err != nil {
		return "", fmt.Errorf("create token: %w", err)
	}
	return token, nil
}

// ListTokens returns a user's own tokens.
func (s *Service) ListTokens(ctx context.Context, user User) ([]APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, name, read_only, permissions IS NOT NULL, COALESCE(permissions, '{}'), allowed_networks, expires_at, last_used_at, last_used_ip, created_at FROM api_tokens WHERE user_id = $1 ORDER BY created_at DESC`, user.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.Name, &t.ReadOnly, &t.Limited, &t.Permissions, &t.Networks, &t.ExpiresAt, &t.LastUsedAt, &t.LastUsedIP, &t.CreatedAt); err != nil {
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

// AuthenticateToken resolves an API token used from an unknown address. A token limited to some
// networks is refused, because where it came from can't be checked.
func (s *Service) AuthenticateToken(ctx context.Context, token string) (User, error) {
	return s.AuthenticateTokenFrom(ctx, token, "")
}

// allowedFrom says whether an address is within a token's networks. No networks means anywhere.
func allowedFrom(networks []string, ip string) bool {
	if len(networks) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, n := range networks {
		if prefix, err := netip.ParsePrefix(n); err == nil && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// AuthenticateTokenFrom resolves an API token used from ip. A read-only token acts as a viewer,
// whatever its owner's role; a limited one as a viewer with only the permissions it lists that its
// owner still has. An account with a temporary password can't use tokens at all.
func (s *Service) AuthenticateTokenFrom(ctx context.Context, token, ip string) (User, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return User{}, ErrUnauthenticated
	}
	var user User
	var readOnly, limited bool
	var id, customRole string
	var permissions, networks []string
	hash := hashToken(token)
	err := s.pool.QueryRow(ctx, `
		SELECT t.id::text, t.read_only, t.permissions IS NOT NULL, COALESCE(t.permissions, '{}'), t.allowed_networks,
			u.id::text, u.tenant_id::text, u.username, u.display_name, u.role, u.scoped,
			`+scopeColumns+`,
			COALESCE(u.custom_role_id::text, '')
		FROM api_tokens t JOIN users u ON u.id = t.user_id JOIN tenants tn ON tn.id = u.tenant_id
		WHERE t.token_hash = $1 AND (t.expires_at IS NULL OR t.expires_at > now())
		  AND u.disabled_at IS NULL AND NOT u.must_change_password AND u.`+db.TenantActive+`
		  -- A tenant that requires two-factor sign-in holds tokens to it too, so an account that hasn't
		  -- set it up can't keep working through a token made before the rule.
		  AND NOT (tn.require_two_factor AND u.totp_secret IS NULL AND `+passwordSignIn+`)`, hash).
		Scan(&id, &readOnly, &limited, &permissions, &networks, &user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role, &user.Scoped, &user.Groups, &user.Devices, &user.ViewOnly, &customRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthenticated
	}
	if err != nil {
		return User{}, fmt.Errorf("look up token: %w", err)
	}
	if !allowedFrom(networks, ip) {
		return User{}, ErrUnauthenticated
	}
	if readOnly {
		user.Role = "viewer"
	} else {
		if user.Permissions, err = s.rolePermissions(ctx, user.TenantID, customRole); err != nil {
			return User{}, fmt.Errorf("read role: %w", err)
		}
		if limited {
			// Only what the token lists and its owner can still do. It is never an administrator.
			kept := []string{}
			for _, p := range permissions {
				if user.Can(p) {
					kept = append(kept, p)
				}
			}
			user.Role, user.Permissions = "viewer", kept
		}
	}
	user.ViaToken = true
	if _, err := s.pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = now(), last_used_ip = $2 WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute' OR last_used_ip <> $2)`, id, ip); err != nil {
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

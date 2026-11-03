package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/db"
)

// ProvisionedUser is an account an identity provider manages through SCIM.
type ProvisionedUser struct {
	ID, Username, DisplayName, Role string
	Active                          bool
	CreatedAt, UpdatedAt            time.Time
}

// ErrUsernameTaken means the name is already used, by a local account or in another tenant.
var ErrUsernameTaken = errors.New("that username is already in use")

const provisionedColumns = `id::text, username, display_name, role, disabled_at IS NULL, created_at, updated_at`

func scanProvisioned(row pgx.Row) (ProvisionedUser, error) {
	var u ProvisionedUser
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Active, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrUserNotFound
	}
	return u, err
}

// The users table has no row-level security, because sign-in has to look across tenants, so every
// query here names the tenant itself.

// ListProvisioned returns the accounts SCIM manages, optionally only the one with this username.
func (s *Service) ListProvisioned(ctx context.Context, tenantID, username string) ([]ProvisionedUser, error) {
	out := []ProvisionedUser{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+provisionedColumns+` FROM users WHERE tenant_id = $1 AND scim_managed AND ($2 = '' OR username = $2) ORDER BY username`, tenantID, NormalizeUsername(username))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanProvisioned(rows)
			if err != nil {
				return err
			}
			out = append(out, u)
		}
		return rows.Err()
	})
	return out, err
}

// GetProvisioned returns one account SCIM manages.
func (s *Service) GetProvisioned(ctx context.Context, tenantID, id string) (ProvisionedUser, error) {
	var out ProvisionedUser
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) (err error) {
		out, err = scanProvisioned(tx.QueryRow(ctx, `SELECT `+provisionedColumns+` FROM users WHERE id = $1 AND tenant_id = $2 AND scim_managed`, id, tenantID))
		return err
	})
	return out, err
}

// CreateProvisioned adds an account that can only sign in through the identity provider.
func (s *Service) CreateProvisioned(ctx context.Context, admin User, ip, username, displayName, role string, active bool) (ProvisionedUser, error) {
	var out ProvisionedUser
	username = NormalizeUsername(username)
	if username == "" || len(username) > maxUsernameLen || safeName.MatchString(username) {
		return out, FormError("userName must use letters, digits and . _ @ - only.")
	}
	if !validRole(role) {
		return out, FormError("Unknown role.")
	}
	hash, err := unusableHash()
	if err != nil {
		return out, err
	}
	err = db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) (err error) {
		out, err = scanProvisioned(tx.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, display_name, password_hash, role, scim_managed, disabled_at)
			VALUES ($1, $2, $3, $4, $5, true, CASE WHEN $6 THEN NULL ELSE now() END) RETURNING `+provisionedColumns,
			admin.TenantID, username, truncate(strings.TrimSpace(displayName), 128), hash, role, active))
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrUsernameTaken
		}
		if err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.create", username, ip, map[string]any{"role": role, "source": "scim"})
	})
	return out, err
}

// UpdateProvisioned changes an account SCIM manages. Disabling one ends its sessions and tokens.
func (s *Service) UpdateProvisioned(ctx context.Context, admin User, ip, id, displayName, role string, active bool) (ProvisionedUser, error) {
	if _, err := s.GetProvisioned(ctx, admin.TenantID, id); err != nil {
		return ProvisionedUser{}, err
	}
	if err := s.UpdateUser(ctx, admin, id, truncate(strings.TrimSpace(displayName), 128), role, !active, ip); err != nil {
		return ProvisionedUser{}, err
	}
	return s.GetProvisioned(ctx, admin.TenantID, id)
}

// DeleteProvisioned removes an account SCIM manages.
func (s *Service) DeleteProvisioned(ctx context.Context, admin User, ip, id string) error {
	current, err := s.GetProvisioned(ctx, admin.TenantID, id)
	if err != nil {
		return err
	}
	if current.Role == "admin" && current.Active {
		// Goes through the last-administrator check first.
		if err := s.UpdateUser(ctx, admin, id, current.DisplayName, current.Role, true, ip); err != nil {
			return err
		}
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1 AND tenant_id = $2 AND scim_managed`, id, admin.TenantID); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.delete", current.Username, ip, map[string]any{"source": "scim"})
	})
}

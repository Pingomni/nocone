package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// A platform administrator can let a user into other tenants, each with a role there. The user
// then picks which tenant to work in, and their session remembers it.

// ErrNoTenantAccess means the user may not work in that tenant.
var ErrNoTenantAccess = errors.New("no access to that tenant")

// TenantChoice is a tenant someone can work in.
type TenantChoice struct {
	ID           string `json:"id"`
	Organization string `json:"organization"`
	Role         string `json:"role"`
	Home         bool   `json:"home"`
	Current      bool   `json:"current"`
}

// TenantsFor lists the tenants a user can work in: their own first, then the others by name.
func (s *Service) TenantsFor(ctx context.Context, user User) ([]TenantChoice, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text, COALESCE(NULLIF(t.organization, ''), t.name), u.role, true FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.id = $1
		UNION ALL
		SELECT t.id::text, COALESCE(NULLIF(t.organization, ''), t.name), x.role, false FROM user_tenant_access x JOIN tenants t ON t.id = x.tenant_id
		JOIN users u ON u.id = x.user_id
		WHERE x.user_id = $1 AND x.tenant_id <> u.tenant_id AND t.suspended_at IS NULL
		ORDER BY 4 DESC, 2`, user.ID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TenantChoice, error) {
		var c TenantChoice
		return c, r.Scan(&c.ID, &c.Organization, &c.Role, &c.Home)
	})
	for i := range list {
		list[i].Current = list[i].ID == user.TenantID
	}
	return list, err
}

// SwitchTenant moves a browser session to another tenant the user may work in, or back home.
func (s *Service) SwitchTenant(ctx context.Context, token string, user User, tenantID string, client Client) error {
	choices, err := s.TenantsFor(ctx, user)
	if err != nil {
		return err
	}
	var to *TenantChoice
	for i := range choices {
		if choices[i].ID == tenantID {
			to = &choices[i]
		}
	}
	if to == nil {
		return ErrNoTenantAccess
	}
	var session *string
	if !to.Home {
		session = &to.ID
	}
	if _, err := s.pool.Exec(ctx, `UPDATE sessions SET tenant_id = $2 WHERE token_hash = $1 AND user_id = $3`, hashToken(token), session, user.ID); err != nil {
		return err
	}
	// Recorded in the tenant being entered, so its administrators can see who came in.
	return db.InTenant(ctx, s.pool, to.ID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, to.ID, user.ID, user.Username, "auth.switch_tenant", to.Organization, client.IP, map[string]any{"role": to.Role, "home": to.Home})
	})
}

// TenantGrant is one user let into a tenant other than their own.
type TenantGrant struct {
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	HomeName   string    `json:"home_organization"`
	TenantID   string    `json:"tenant_id"`
	TenantName string    `json:"tenant_organization"`
	Role       string    `json:"role"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	// ByRule is set when a sign-in rule gave it, which gives it again at the next sign-in.
	ByRule bool `json:"by_rule"`
}

// TenantGrants lists every user let into another tenant, for platform administrators.
func (s *Service) TenantGrants(ctx context.Context) ([]TenantGrant, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id::text, u.username, COALESCE(NULLIF(h.organization, ''), h.name), t.id::text, COALESCE(NULLIF(t.organization, ''), t.name), x.role, x.created_by_name, x.created_at, x.rule_id IS NOT NULL
		FROM user_tenant_access x JOIN users u ON u.id = x.user_id JOIN tenants h ON h.id = u.tenant_id JOIN tenants t ON t.id = x.tenant_id
		ORDER BY COALESCE(NULLIF(t.organization, ''), t.name), u.username`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TenantGrant])
}

// GrantTenant lets a user into another tenant with a role there, or changes that role.
func (s *Service) GrantTenant(ctx context.Context, admin User, username, tenantID, role string, client Client) error {
	if role != "admin" && role != "operator" && role != "viewer" {
		return FormError("Choose a role for that tenant.")
	}
	var userID, home string
	err := s.pool.QueryRow(ctx, `SELECT id::text, tenant_id::text FROM users WHERE username = $1 AND disabled_at IS NULL`, NormalizeUsername(username)).Scan(&userID, &home)
	if errors.Is(err, pgx.ErrNoRows) {
		return FormError("There's no active user with that username.")
	}
	if err != nil {
		return err
	}
	if home == tenantID {
		return FormError("That tenant is already their own.")
	}
	var organization string
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(NULLIF(organization, ''), name) FROM tenants WHERE id = $1::uuid`, tenantID).Scan(&organization); err != nil {
		return FormError("That tenant doesn't exist.")
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO user_tenant_access (user_id, tenant_id, role, created_by_name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = $3, rule_id = NULL, custom_role_id = NULL, scoped = false, group_ids = '{}', created_by_name = $4`, userID, tenantID, role, admin.Username); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, tenantID, admin.ID, admin.Username, "tenant.grant", username, client.IP, map[string]any{"role": role, "tenant": organization})
	})
}

// RevokeTenant takes a user's access to another tenant away. Their sessions there go back home.
func (s *Service) RevokeTenant(ctx context.Context, admin User, userID, tenantID string, client Client) error {
	var username string
	err := s.pool.QueryRow(ctx, `DELETE FROM user_tenant_access x USING users u WHERE x.user_id = $1 AND x.tenant_id = $2 AND u.id = x.user_id RETURNING u.username`, userID, tenantID).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE sessions SET tenant_id = NULL WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, tenantID, admin.ID, admin.Username, "tenant.revoke", username, client.IP, nil)
	})
}

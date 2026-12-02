package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/db"
)

// Sign-in rules say which tenants someone signing in through the identity provider may work in, and
// with what access. A platform administrator writes them. They're applied at every sign-in, so what
// the provider says about a person's groups stays true here.

// ErrNoSignInAccess means no rule matches someone, and those people are refused.
var ErrNoSignInAccess = errors.New("no sign-in rule gives this person access")

var errGroupsMissing = errors.New("the provider sent a link instead of the person's groups")

// samlGroupClaims are where providers list a person's groups or application roles.
var samlGroupClaims = []string{
	"http://schemas.microsoft.com/ws/2008/06/identity/claims/groups", "http://schemas.microsoft.com/ws/2008/06/identity/claims/role",
	"http://schemas.xmlsoap.org/claims/group", "groups", "group", "memberof", "roles", "role", "urn:oid:1.3.6.1.4.1.5923.1.1.1.1",
}

// SignInRule is one rule.
type SignInRule struct {
	ID           string    `json:"id"`
	Match        string    `json:"match"` // person, group or everyone
	Value        string    `json:"value"`
	Label        string    `json:"label"`
	TenantID     string    `json:"tenant_id"`
	TenantName   string    `json:"tenant_name"`
	Role         string    `json:"role"`
	CustomRoleID string    `json:"custom_role_id"`
	Scoped       bool      `json:"scoped"`
	GroupIDs     []string  `json:"group_ids"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
	People       int       `json:"people"`
}

// SignInTenant is a tenant a rule can name, with the roles and device groups it has.
type SignInTenant struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Roles  []NamedItem `json:"roles"`
	Groups []NamedItem `json:"groups"`
}

// NamedItem is something with an ID and a name.
type NamedItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type signInPerson struct {
	Username      string
	Groups        []string
	GroupsMissing bool
}

// grantedAccess is access to one tenant. The first one of a list is the person's own tenant.
type grantedAccess struct {
	RuleID, TenantID, TenantName, Role, CustomRoleID string
	Scoped                                           bool
	GroupIDs                                         []string
}

const signInRuleColumns = `r.id::text, r.match, r.value, r.label, r.tenant_id::text, COALESCE(NULLIF(t.organization, ''), t.name), r.role, COALESCE(r.custom_role_id::text, ''), r.scoped, r.group_ids::text[], r.created_by_name, r.created_at,
	(SELECT count(*) FROM users u WHERE u.access_rule_id = r.id)::int + (SELECT count(*) FROM user_tenant_access x WHERE x.rule_id = r.id)::int`

// SignInRules lists the rules, and what a new one can choose from.
func (s *Service) SignInRules(ctx context.Context) ([]SignInRule, []SignInTenant, error) {
	var rules []SignInRule
	tenants := []SignInTenant{}
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+signInRuleColumns+` FROM signin_access_rules r JOIN tenants t ON t.id = r.tenant_id ORDER BY 6, r.match, r.label, r.value`)
		if err != nil {
			return err
		}
		if rules, err = pgx.CollectRows(rows, pgx.RowToStructByPos[SignInRule]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id::text, COALESCE(NULLIF(organization, ''), name) FROM tenants WHERE suspended_at IS NULL ORDER BY 2`)
		if err != nil {
			return err
		}
		named, err := pgx.CollectRows(rows, pgx.RowToStructByPos[NamedItem])
		if err != nil {
			return err
		}
		for _, n := range named {
			t := SignInTenant{ID: n.ID, Name: n.Name}
			for sql, into := range map[string]*[]NamedItem{
				`SELECT id::text, name FROM roles WHERE tenant_id = $1 ORDER BY name`:         &t.Roles,
				`SELECT id::text, name FROM device_groups WHERE tenant_id = $1 ORDER BY name`: &t.Groups,
			} {
				rows, err := tx.Query(ctx, sql, n.ID)
				if err != nil {
					return err
				}
				if *into, err = pgx.CollectRows(rows, pgx.RowToStructByPos[NamedItem]); err != nil {
					return err
				}
			}
			tenants = append(tenants, t)
		}
		return nil
	})
	if rules == nil {
		rules = []SignInRule{}
	}
	return rules, tenants, err
}

// AddSignInRule adds a rule. It applies from each person's next sign-in.
func (s *Service) AddSignInRule(ctx context.Context, admin User, in SignInRule, client Client) error {
	in.Value, in.Label = strings.TrimSpace(in.Value), strings.TrimSpace(in.Label)
	switch in.Match {
	case "person":
		in.Value = NormalizeUsername(in.Value)
	case "group":
	case "everyone":
		in.Value = ""
	default:
		return FormError("Choose who the rule is for.")
	}
	if in.Match != "everyone" && in.Value == "" {
		return FormError("Enter who the rule is for.")
	}
	if len(in.Value) > 300 || len(in.Label) > 100 {
		return FormError("That's too long.")
	}
	if !validRole(in.Role) {
		return FormError("Choose a role.")
	}
	if in.CustomRoleID != "" && in.Role != "viewer" {
		return FormError("A custom role adds to the viewer role.")
	}
	if in.Match == "everyone" && in.Role == "admin" {
		return FormError("A rule for everyone can't make administrators.")
	}
	if in.Scoped && in.Role == "admin" {
		return FormError("Administrators always see every device.")
	}
	if !in.Scoped {
		in.GroupIDs = nil
	} else if len(in.GroupIDs) == 0 {
		return FormError("Choose at least one device group.")
	}
	var tenantName string
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(organization, ''), name) FROM tenants WHERE id = $1 AND suspended_at IS NULL`, in.TenantID).Scan(&tenantName)
		if errors.Is(err, pgx.ErrNoRows) {
			return FormError("That tenant doesn't exist or is suspended.")
		}
		if err != nil {
			return err
		}
		if in.CustomRoleID != "" {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM roles WHERE id = $1 AND tenant_id = $2)`, in.CustomRoleID, in.TenantID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return FormError("That role isn't in that tenant.")
			}
		}
		in.GroupIDs = slices.Compact(slices.Sorted(slices.Values(in.GroupIDs)))
		var found int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_groups WHERE id = ANY ($1::uuid[]) AND tenant_id = $2`, in.GroupIDs, in.TenantID).Scan(&found); err != nil {
			return err
		}
		if found != len(in.GroupIDs) {
			return FormError("One of those device groups isn't in that tenant.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO signin_access_rules (match, value, label, tenant_id, role, custom_role_id, scoped, group_ids, created_by_name)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, $7, COALESCE($8::uuid[], '{}'), $9)`, in.Match, in.Value, in.Label, in.TenantID, in.Role, in.CustomRoleID, in.Scoped, in.GroupIDs, admin.Username)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return FormError("There's already a rule for them in that tenant. Remove it first to change it.")
		}
		return err
	})
	if err != nil {
		return err
	}
	return s.auditRule(ctx, admin, client, in.TenantID, "signin_rule.add", in)
}

// DeleteSignInRule removes a rule and the access it gave, and signs those people out.
func (s *Service) DeleteSignInRule(ctx context.Context, admin User, id string, client Client) error {
	var r SignInRule
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM signin_access_rules WHERE id = $1 RETURNING match, value, label, tenant_id::text, role`, id).Scan(&r.Match, &r.Value, &r.Label, &r.TenantID, &r.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return FormError("That rule no longer exists.")
		}
		return err
	})
	if err != nil {
		return err
	}
	return s.auditRule(ctx, admin, client, r.TenantID, "signin_rule.remove", r)
}

// auditRule records a change in the tenant it's about, so that its administrators can see it.
func (s *Service) auditRule(ctx context.Context, admin User, client Client, tenantID, action string, r SignInRule) error {
	target := r.Value
	if r.Match == "everyone" {
		target = "everyone"
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, tenantID, admin.ID, admin.Username, action, target, client.IP, map[string]any{"match": r.Match, "label": r.Label, "role": r.Role, "scoped": r.Scoped})
	})
}

// accessFor decides what someone signing in may reach: one entry for each tenant, the first being
// where their account belongs. An empty list means they're refused.
func (s *Service) accessFor(ctx context.Context, who signInPerson, p externalProfile) ([]grantedAccess, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+signInRuleColumns+` FROM signin_access_rules r JOIN tenants t ON t.id = r.tenant_id WHERE t.suspended_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("read sign-in rules: %w", err)
	}
	rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[SignInRule])
	if err != nil {
		return nil, fmt.Errorf("read sign-in rules: %w", err)
	}
	matched, err := matchRules(rules, who)
	if err != nil {
		return nil, err
	}
	out := make([]grantedAccess, 0, len(matched))
	for _, r := range matched {
		out = append(out, grantedAccess{RuleID: r.ID, TenantID: r.TenantID, TenantName: r.TenantName, Role: r.Role, CustomRoleID: r.CustomRoleID, Scoped: r.Scoped, GroupIDs: r.GroupIDs})
	}
	if len(out) > 0 { // accounts are made by the tenant's name, not what it's shown as
		for i := range out {
			if err := s.pool.QueryRow(ctx, `SELECT name FROM tenants WHERE id = $1`, out[i].TenantID).Scan(&out[i].TenantName); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	if p.Role == LDAPRoleNone {
		return nil, nil
	}
	d := grantedAccess{TenantName: p.Tenant, Role: p.Role}
	if err := s.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1 AND suspended_at IS NULL`, p.Tenant).Scan(&d.TenantID); err != nil {
		return nil, fmt.Errorf("find tenant %q: %w", p.Tenant, err)
	}
	return []grantedAccess{d}, nil
}

// provisioned reports whether SCIM manages the account. Provisioning then decides its tenant and role.
func (s *Service) provisioned(ctx context.Context, p externalProfile) (bool, error) {
	var yes bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE scim_managed AND (oidc_subject = $1 OR (oidc_subject IS NULL AND username = $2)))`, p.Subject, p.Username).Scan(&yes)
	return yes, err
}

// matchRules picks one rule for each tenant, the strongest first: a rule for the person beats one
// for a group, which beats one for everyone. Between equals, the one that gives more wins.
func matchRules(rules []SignInRule, who signInPerson) ([]SignInRule, error) {
	username := NormalizeUsername(who.Username)
	// Folding can turn another letter into an ASCII one, and so one person's name into another's.
	if strings.ContainsFunc(who.Username, func(c rune) bool { return c > 127 }) {
		username = ""
	}
	var matched []SignInRule
	for _, r := range rules {
		switch r.Match {
		case "person":
			if username == "" || r.Value != username {
				continue
			}
		case "group":
			if who.GroupsMissing {
				return nil, errGroupsMissing
			}
			if !slices.ContainsFunc(who.Groups, func(g string) bool { return strings.EqualFold(strings.TrimSpace(g), r.Value) }) {
				continue
			}
		case "everyone":
		default:
			continue
		}
		matched = append(matched, r)
	}
	strength := func(r SignInRule) []int {
		kind := map[string]int{"person": 2, "group": 1}[r.Match]
		role := map[string]int{"admin": 3, "operator": 2}[r.Role]
		if r.CustomRoleID != "" {
			role = 1
		}
		all := 1
		if r.Scoped {
			all = 0
		}
		return []int{kind, role, all}
	}
	slices.SortFunc(matched, func(a, b SignInRule) int {
		if c := slices.Compare(strength(b), strength(a)); c != 0 {
			return c
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	seen := map[string]bool{}
	return slices.DeleteFunc(matched, func(r SignInRule) bool {
		had := seen[r.TenantID]
		seen[r.TenantID] = true
		return had
	}), nil
}

// syncAccess makes an account's access what the rules say. Access a person gave by hand stays, and an
// installation administrator's own account is never changed.
func (s *Service) syncAccess(ctx context.Context, user User, access []grantedAccess, client Client) (User, error) {
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		var platform, scim, byRules bool
		var home string
		if err := tx.QueryRow(ctx, `SELECT platform_admin, scim_managed, access_by_rules, tenant_id::text FROM users WHERE id = $1 FOR UPDATE`, user.ID).Scan(&platform, &scim, &byRules, &home); err != nil {
			return err
		}
		// Their home is kept while a rule still gives it, so that they don't move between tenants.
		own := grantedAccess{TenantID: home}
		if len(access) > 0 {
			own = access[0]
		}
		for _, a := range access {
			if a.TenantID == home {
				own = a
			}
		}
		if scim {
			own = grantedAccess{TenantID: home} // provisioning decides it
		}
		if !platform && !scim && (own.RuleID != "" || byRules) {
			if own.TenantID != home {
				if err := moveHome(ctx, tx, user.ID, own.TenantID); err != nil {
					return err
				}
				home = own.TenantID
			}
			tag, err := tx.Exec(ctx, `UPDATE users SET role = $2, custom_role_id = NULLIF($3, '')::uuid, scoped = $4, access_rule_id = NULLIF($5, '')::uuid, access_by_rules = $5 <> '', updated_at = now()
				WHERE id = $1 AND (role, custom_role_id, scoped, access_rule_id, access_by_rules) IS DISTINCT FROM ($2, NULLIF($3, '')::uuid, $4::boolean, NULLIF($5, '')::uuid, $5 <> '')`, user.ID, own.Role, own.CustomRoleID, own.Scoped, own.RuleID)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM user_device_access WHERE user_id = $1`, user.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM user_group_access WHERE user_id = $1`, user.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO user_group_access (user_id, group_id) SELECT $1, id FROM device_groups WHERE id = ANY ($2::uuid[]) AND tenant_id = $3`, user.ID, own.GroupIDs, home); err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err := auditAs(ctx, tx, home, user.ID, user.Username, "user.update", user.Username, client.IP, map[string]any{"role": own.Role, "scoped": own.Scoped, "source": "sign-in rule"}); err != nil {
					return err
				}
			}
		}
		keep := []string{}
		for _, a := range access {
			if a.TenantID == home || a.RuleID == "" {
				continue
			}
			keep = append(keep, a.TenantID)
			tag, err := tx.Exec(ctx, `
				INSERT INTO user_tenant_access (user_id, tenant_id, role, rule_id, custom_role_id, scoped, group_ids, created_by_name)
				VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid, $6, COALESCE($7::uuid[], '{}'), 'sign-in rule')
				ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = $3, rule_id = $4, custom_role_id = NULLIF($5, '')::uuid, scoped = $6, group_ids = COALESCE($7::uuid[], '{}')
				WHERE user_tenant_access.rule_id IS NOT NULL AND user_tenant_access.rule_id <> $4`, user.ID, a.TenantID, a.Role, a.RuleID, a.CustomRoleID, a.Scoped, a.GroupIDs)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err := auditAs(ctx, tx, a.TenantID, user.ID, user.Username, "tenant.grant", user.Username, client.IP, map[string]any{"role": a.Role, "source": "sign-in rule"}); err != nil {
					return err
				}
			}
		}
		return dropRuleGrants(ctx, tx, user, keep, client)
	})
	if err != nil {
		return User{}, fmt.Errorf("apply sign-in rules: %w", err)
	}
	var fresh User
	if err := scanExternal(s.pool.QueryRow(ctx, `SELECT `+externalColumns+` FROM users WHERE id = $1 AND disabled_at IS NULL`, user.ID), &fresh); err != nil {
		return User{}, err
	}
	return fresh, nil
}

// dropRuleGrants takes away access to other tenants that rules gave and no longer do.
func dropRuleGrants(ctx context.Context, tx pgx.Tx, user User, keep []string, client Client) error {
	rows, err := tx.Query(ctx, `DELETE FROM user_tenant_access WHERE user_id = $1 AND rule_id IS NOT NULL AND NOT tenant_id = ANY ($2::uuid[]) RETURNING tenant_id::text`, user.ID, keep)
	if err != nil {
		return err
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, tenant := range gone {
		if _, err := tx.Exec(ctx, `UPDATE sessions SET tenant_id = NULL WHERE user_id = $1 AND tenant_id = $2`, user.ID, tenant); err != nil {
			return err
		}
		if err := auditAs(ctx, tx, tenant, user.ID, user.Username, "tenant.revoke", user.Username, client.IP, map[string]any{"source": "sign-in rule"}); err != nil {
			return err
		}
	}
	return nil
}

// auditAs records in a tenant from a transaction that isn't in it. A tenant's log takes only its own records.
func auditAs(ctx context.Context, tx pgx.Tx, tenantID, actorID, actorName, action, target, ip string, detail map[string]any) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return err
	}
	return Audit(ctx, tx, tenantID, actorID, actorName, action, target, ip, detail)
}

// moveHome moves an account to another tenant. What it could do in the old one must not follow it.
func moveHome(ctx context.Context, tx pgx.Tx, userID, tenantID string) error {
	for _, sql := range []string{
		`DELETE FROM sessions WHERE user_id = $1`, `DELETE FROM api_tokens WHERE user_id = $1`, `DELETE FROM push_subscriptions WHERE user_id = $1`,
		`DELETE FROM user_group_access WHERE user_id = $1`, `DELETE FROM user_device_access WHERE user_id = $1`,
	} {
		if _, err := tx.Exec(ctx, sql, userID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_tenant_access WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE users SET tenant_id = $2, custom_role_id = NULL, updated_at = now() WHERE id = $1`, userID, tenantID)
	return err
}

// withdrawAccess takes everything away from someone rules gave access to who's now refused.
func (s *Service) withdrawAccess(ctx context.Context, p externalProfile, client Client) error {
	return db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		var user User
		var byRules bool
		err := tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, username, access_by_rules AND NOT platform_admin FROM users WHERE oidc_subject = $1 FOR UPDATE`, p.Subject).Scan(&user.ID, &user.TenantID, &user.Username, &byRules)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := dropRuleGrants(ctx, tx, user, []string{}, client); err != nil {
			return err
		}
		if !byRules {
			return nil
		}
		for _, sql := range []string{
			`DELETE FROM sessions WHERE user_id = $1`, `DELETE FROM api_tokens WHERE user_id = $1`, `DELETE FROM user_group_access WHERE user_id = $1`, `DELETE FROM user_device_access WHERE user_id = $1`,
			`UPDATE users SET role = 'viewer', custom_role_id = NULL, scoped = true, access_rule_id = NULL, updated_at = now() WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, user.ID); err != nil {
				return err
			}
		}
		return auditAs(ctx, tx, user.TenantID, user.ID, user.Username, "user.update", user.Username, client.IP, map[string]any{"role": "none", "source": "sign-in rule"})
	})
}

package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// GroupRule picks devices by one of their fields.
type GroupRule struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// What a rule can look at, and the column it reads.
var ruleFields = map[string]string{
	"name":     `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`,
	"host":     `d.host`,
	"location": `d.sys_location`,
	"vendor":   `d.vendor`,
	"type":     `d.device_type`,
	"system":   `d.sys_descr`,
	"profile":  `d.profile_id`,
	"site":     `d.collector_site`,
	"status":   `d.status`,
	"notes":    `d.notes`,
}

const maxRules = 20

var fieldRule = regexp.MustCompile(`^field:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ruleColumn is the SQL a rule reads for a field, or "" for one that doesn't exist. A tenant's own
// device fields are "field:" and their id; the id is checked, so it's safe in the SQL.
func ruleColumn(field string) string {
	if col, ok := ruleFields[field]; ok {
		return col
	}
	if fieldRule.MatchString(field) {
		return `(d.custom->>'` + strings.TrimPrefix(field, "field:") + `')`
	}
	return ""
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// CheckRules tidies rules and says what's wrong with them, if anything.
func CheckRules(rules []GroupRule) ([]GroupRule, error) {
	if len(rules) == 0 {
		return nil, auth.FormError("Add at least one rule, or choose the devices by hand.")
	}
	if len(rules) > maxRules {
		return nil, auth.FormError("A group can have up to 20 rules.")
	}
	out := make([]GroupRule, 0, len(rules))
	for _, r := range rules {
		r.Value = strings.TrimSpace(r.Value)
		if ruleColumn(r.Field) == "" {
			return nil, auth.FormError("Choose what each rule looks at.")
		}
		switch r.Op {
		case "contains", "not_contains", "equals", "not_equals", "starts", "ends":
		case "regex":
			if _, err := regexp.Compile("(?i)" + r.Value); err != nil {
				return nil, auth.FormError(fmt.Sprintf("%q isn't a pattern NOCOne understands.", r.Value))
			}
		case "in_subnet":
			prefix, err := netip.ParsePrefix(r.Value)
			if err != nil || r.Field != "host" {
				return nil, auth.FormError("\"In subnet\" works on the address, with a subnet such as 10.0.0.0/24.")
			}
			r.Value = prefix.Masked().String()
		default:
			return nil, auth.FormError("Choose how each rule compares.")
		}
		if r.Value == "" && r.Op != "equals" && r.Op != "not_equals" {
			return nil, auth.FormError("Each rule needs something to look for.")
		}
		if len(r.Value) > 200 {
			return nil, auth.FormError("Keep each rule's value to 200 characters.")
		}
		out = append(out, r)
	}
	return out, nil
}

// rulesWhere turns rules into a condition on devices d, with its arguments numbered from first.
func rulesWhere(rules []GroupRule, matchAny bool, first int) (string, []any) {
	parts := make([]string, 0, len(rules))
	args := make([]any, 0, len(rules))
	for _, r := range rules {
		col := `COALESCE(` + ruleColumn(r.Field) + `, '')`
		n := fmt.Sprintf("$%d", first+len(args))
		value := r.Value
		var cond string
		switch r.Op {
		case "contains":
			cond, value = col+` ILIKE '%' || `+n+` || '%'`, likeEscape(value)
		case "not_contains":
			cond, value = col+` NOT ILIKE '%' || `+n+` || '%'`, likeEscape(value)
		case "starts":
			cond, value = col+` ILIKE `+n+` || '%'`, likeEscape(value)
		case "ends":
			cond, value = col+` ILIKE '%' || `+n, likeEscape(value)
		case "equals":
			cond = `lower(` + col + `) = lower(` + n + `)`
		case "not_equals":
			cond = `lower(` + col + `) <> lower(` + n + `)`
		case "regex":
			cond = col + ` ~* ` + n
		case "in_subnet":
			// A host name isn't in any subnet; the CASE keeps it from being cast.
			cond = `CASE WHEN d.host ~ '^[0-9.]+$' OR d.host ~ '^[0-9a-fA-F:]+$' THEN d.host::inet <<= ` + n + `::cidr ELSE false END`
		}
		parts = append(parts, "("+cond+")")
		args = append(args, value)
	}
	join := " AND "
	if matchAny {
		join = " OR "
	}
	return "(" + strings.Join(parts, join) + ")", args
}

func ruleError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "2201B" {
		return auth.FormError("One of the patterns isn't valid: " + pg.Message)
	}
	return err
}

// MatchingDevices lists the devices rules would pick now, for trying them before saving.
func (s *Store) MatchingDevices(ctx context.Context, tenantID string, rules []GroupRule, matchAny bool) ([]string, error) {
	rules, err := CheckRules(rules)
	if err != nil {
		return nil, err
	}
	out := []string{}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		where, args := rulesWhere(rules, matchAny, 1)
		rows, err := tx.Query(ctx, `SELECT d.id::text FROM devices d WHERE `+where+` ORDER BY 1`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, ruleError(err)
}

// refreshGroup makes a rule group's members match its rules. It reports whether anything changed.
func refreshGroup(ctx context.Context, tx pgx.Tx, groupID string, rules []GroupRule, matchAny bool) (bool, error) {
	where, args := rulesWhere(rules, matchAny, 2)
	args = append([]any{groupID}, args...)
	gone, err := tx.Exec(ctx, `DELETE FROM device_group_members m WHERE m.group_id = $1
		AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.id = m.device_id AND `+where+`)`, args...)
	if err != nil {
		return false, ruleError(err)
	}
	added, err := tx.Exec(ctx, `INSERT INTO device_group_members (group_id, device_id, tenant_id)
		SELECT $1, d.id, d.tenant_id FROM devices d JOIN device_groups g ON g.id = $1 AND g.tenant_id = d.tenant_id
		WHERE `+where+` ON CONFLICT DO NOTHING`, args...)
	if err != nil {
		return false, ruleError(err)
	}
	return gone.RowsAffected()+added.RowsAffected() > 0, nil
}

// RefreshRuleGroups brings every rule group, in every tenant, up to date with its rules. Devices
// are renamed and moved by polls, so this runs every minute as well as when a group is saved.
func RefreshRuleGroups(ctx context.Context, tx pgx.Tx) (changed int, err error) {
	rows, err := tx.Query(ctx, `SELECT id::text, rules, match_any FROM device_groups WHERE rules IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	type group struct {
		id       string
		rules    []GroupRule
		matchAny bool
	}
	var groups []group
	for rows.Next() {
		var g group
		var raw []byte
		if err := rows.Scan(&g.id, &raw, &g.matchAny); err != nil {
			rows.Close()
			return 0, err
		}
		if json.Unmarshal(raw, &g.rules) == nil && len(g.rules) > 0 {
			groups = append(groups, g)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, g := range groups {
		// A bad pattern in one group mustn't stop the others.
		if _, err := tx.Exec(ctx, `SAVEPOINT rule_group`); err != nil {
			return changed, err
		}
		did, err := refreshGroup(ctx, tx, g.id, g.rules, g.matchAny)
		if err != nil {
			if _, rb := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT rule_group`); rb != nil {
				return changed, rb
			}
			continue
		}
		if did {
			changed++
		}
	}
	return changed, nil
}

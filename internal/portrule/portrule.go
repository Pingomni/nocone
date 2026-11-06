// Package portrule applies rules that decide, for every device at once, which ports NOCOne leaves
// out or keeps quiet. A rule matches by name, description and type, optionally only on one device
// group's devices.
//
// "skip" leaves matching ports out entirely: they aren't stored, graphed or alerted on. "mute" keeps
// them, with alerts and problems off, as if each had been turned off by hand. A rule applies to the
// ports there are when it's saved, and to each port the first time it's seen. A later change by hand
// to one port wins, and deleting a rule turns alerts back on for the ports it turned off.
package portrule

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

// Actions a rule can take.
const (
	Skip = "skip"
	Mute = "mute"
)

// ErrUnknown is returned for a rule that doesn't exist in this tenant.
var ErrUnknown = errors.New("unknown port rule")

// Types are the interface types rules can pick, by the name people know them by.
var Types = []struct {
	Name  string `json:"name"`
	Types []int  `json:"types"`
}{
	{"Ethernet", []int{6, 7, 26, 62, 69, 117}},
	{"Loopback", []int{24}},
	{"VLAN", []int{135, 136}},
	{"Tunnel", []int{131}},
	{"Bridge", []int{209}},
	{"PPP", []int{23}},
	{"Aggregate (LAG)", []int{161}},
	{"Wireless", []int{71}},
	{"Virtual", []int{53}},
	{"Other", []int{1}},
}

// Rule is one port rule.
type Rule struct {
	ID           string    `json:"id"`
	Label        string    `json:"label"`
	NamePattern  string    `json:"name_pattern"`
	DescrPattern string    `json:"descr_pattern"`
	Types        []int     `json:"types"`
	GroupID      string    `json:"group_id"`
	GroupName    string    `json:"group_name"`
	Action       string    `json:"action"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
	Ports        int       `json:"ports"` // ports it has turned alerts off for
	names        []*regexp.Regexp
	descrs       []*regexp.Regexp
}

// glob turns patterns such as "vlan* <l2tp-*>" into expressions, ignoring case. * is any text,
// including / as in Gi1/0/1, and ? is one character. Several patterns are separated by spaces.
func glob(text string) ([]*regexp.Regexp, error) {
	var out []*regexp.Regexp
	for _, p := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' }) {
		var b strings.Builder
		b.WriteString("(?i)^")
		for _, r := range p {
			switch r {
			case '*':
				b.WriteString(".*")
			case '?':
				b.WriteString(".")
			default:
				b.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		b.WriteString("$")
		re, err := regexp.Compile(b.String())
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", p, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// compile prepares a rule's patterns.
func (r *Rule) compile() error {
	var err error
	if r.names, err = glob(r.NamePattern); err != nil {
		return err
	}
	r.descrs, err = glob(r.DescrPattern)
	return err
}

func anyMatch(list []*regexp.Regexp, text string) bool {
	if len(list) == 0 {
		return true
	}
	return slices.ContainsFunc(list, func(re *regexp.Regexp) bool { return re.MatchString(text) })
}

// Match says whether a port is one the rule is about. Every part given must match.
func (r *Rule) Match(name, descr string, ifType int) bool {
	if r.names == nil && r.descrs == nil && r.NamePattern+r.DescrPattern != "" {
		if r.compile() != nil {
			return false
		}
	}
	return anyMatch(r.names, name) && anyMatch(r.descrs, descr) && (len(r.Types) == 0 || slices.Contains(r.Types, ifType))
}

// Validate checks a new rule.
func (r *Rule) Validate() error {
	r.Label = strings.TrimSpace(r.Label)
	r.NamePattern = strings.TrimSpace(r.NamePattern)
	r.DescrPattern = strings.TrimSpace(r.DescrPattern)
	if r.Action != Skip && r.Action != Mute {
		return auth.FormError("Choose what the rule does.")
	}
	if r.NamePattern == "" && r.DescrPattern == "" && len(r.Types) == 0 {
		return auth.FormError("Give a name, a description or a type to match, or the rule would match every port.")
	}
	if len(r.Label) > 80 || len(r.NamePattern) > 300 || len(r.DescrPattern) > 300 {
		return auth.FormError("That's too long.")
	}
	known := map[int]bool{}
	for _, t := range Types {
		for _, n := range t.Types {
			known[n] = true
		}
	}
	for _, t := range r.Types {
		if !known[t] {
			return auth.FormError(fmt.Sprintf("Interface type %d isn't one of the types listed.", t))
		}
	}
	if err := r.compile(); err != nil {
		return auth.FormError("That pattern isn't valid.")
	}
	if r.Label == "" {
		r.Label = r.describe()
	}
	return nil
}

// describe names a rule after what it matches, for one saved without a name.
func (r *Rule) describe() string {
	var parts []string
	if r.NamePattern != "" {
		parts = append(parts, "named "+r.NamePattern)
	}
	if r.DescrPattern != "" {
		parts = append(parts, "described "+r.DescrPattern)
	}
	if len(r.Types) > 0 {
		var names []string
		for _, t := range Types {
			if slices.ContainsFunc(t.Types, func(n int) bool { return slices.Contains(r.Types, n) }) {
				names = append(names, t.Name)
			}
		}
		parts = append(parts, strings.Join(names, " or "))
	}
	return "Ports " + strings.Join(parts, ", ")
}

const ruleColumns = `r.id::text, r.label, r.name_pattern, r.descr_pattern, r.if_types, COALESCE(r.group_id::text, ''), COALESCE(g.name, ''), r.action, r.created_by_name, r.created_at`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	err := row.Scan(&r.ID, &r.Label, &r.NamePattern, &r.DescrPattern, &r.Types, &r.GroupID, &r.GroupName, &r.Action, &r.CreatedBy, &r.CreatedAt)
	if err == nil {
		err = r.compile()
	}
	return r, err
}

// List gives a tenant's rules, oldest first; the transaction must be in that tenant.
func List(ctx context.Context, tx pgx.Tx) ([]Rule, error) {
	rows, err := tx.Query(ctx, `
		SELECT `+ruleColumns+`, (SELECT count(*) FROM ports p WHERE p.ignored_by_rule = r.id)::int
		FROM port_rules r LEFT JOIN device_groups g ON g.id = r.group_id ORDER BY r.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Label, &r.NamePattern, &r.DescrPattern, &r.Types, &r.GroupID, &r.GroupName, &r.Action, &r.CreatedBy, &r.CreatedAt, &r.Ports); err != nil {
			return nil, err
		}
		if err := r.compile(); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ForDevice gives the rules that apply to one device.
func ForDevice(ctx context.Context, tx pgx.Tx, deviceID string) ([]Rule, error) {
	rows, err := tx.Query(ctx, `
		SELECT `+ruleColumns+` FROM port_rules r LEFT JOIN device_groups g ON g.id = r.group_id
		WHERE r.group_id IS NULL OR EXISTS (SELECT 1 FROM device_group_members m WHERE m.group_id = r.group_id AND m.device_id = $1)
		ORDER BY r.created_at`, deviceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Rule, error) { return scanRule(row) })
}

// Skipped says whether any skip rule leaves a port out.
func Skipped(rules []Rule, name, descr string, ifType int) bool {
	return slices.ContainsFunc(rules, func(r Rule) bool { return r.Action == Skip && r.Match(name, descr, ifType) })
}

// muting is the first mute rule matching a port, if any.
func muting(rules []Rule, name, descr string, ifType int) (string, bool) {
	for _, r := range rules {
		if r.Action == Mute && r.Match(name, descr, ifType) {
			return r.ID, true
		}
	}
	return "", false
}

// portRow is a stored port, as rules see it.
type portRow struct {
	id, deviceID, name, descr string
	ifType                    int
	ignored                   bool
}

// matching lists the stored ports a rule matches, on the devices it covers.
func matching(ctx context.Context, tx pgx.Tx, r Rule) ([]portRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT p.id::text, p.device_id::text, p.name, p.alias, COALESCE(p.if_type, 0), p.ignored FROM ports p
		WHERE $1 = '' OR EXISTS (SELECT 1 FROM device_group_members m WHERE m.group_id = $1::uuid AND m.device_id = p.device_id)`, r.GroupID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (portRow, error) {
		var p portRow
		return p, row.Scan(&p.id, &p.deviceID, &p.name, &p.descr, &p.ifType, &p.ignored)
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(p portRow) bool { return !r.Match(p.name, p.descr, p.ifType) }), nil
}

// Preview counts the ports and devices a rule would match now.
func Preview(ctx context.Context, tx pgx.Tx, r Rule) (ports, devices int, examples []string, err error) {
	list, err := matching(ctx, tx, r)
	if err != nil {
		return 0, 0, nil, err
	}
	seen := map[string]bool{}
	for _, p := range list {
		seen[p.deviceID] = true
		if len(examples) < 8 && !slices.Contains(examples, p.name) {
			examples = append(examples, p.name)
		}
	}
	return len(list), len(seen), examples, nil
}

// Add saves a rule and applies it to the ports there are now. It reports how many ports it changed.
func Add(ctx context.Context, tx pgx.Tx, user auth.User, ip string, r Rule) (string, int, error) {
	if err := r.Validate(); err != nil {
		return "", 0, err
	}
	if r.GroupID != "" {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_groups WHERE id = $1::uuid)`, r.GroupID).Scan(&ok); err != nil || !ok {
			return "", 0, auth.FormError("That device group doesn't exist.")
		}
	}
	if r.Types == nil {
		r.Types = []int{}
	}
	err := tx.QueryRow(ctx, `
		INSERT INTO port_rules (tenant_id, label, name_pattern, descr_pattern, if_types, group_id, action, created_by_name)
		VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, NULLIF($5, '')::uuid, $6, $7) RETURNING id::text`,
		r.Label, r.NamePattern, r.DescrPattern, r.Types, r.GroupID, r.Action, user.Username).Scan(&r.ID)
	if err != nil {
		return "", 0, err
	}
	list, err := matching(ctx, tx, r)
	if err != nil {
		return "", 0, err
	}
	changed := 0
	for _, p := range list {
		var tag pgconnTag
		switch {
		case r.Action == Skip:
			tag, err = exec(ctx, tx, `DELETE FROM ports WHERE id = $1`, p.id)
		case !p.ignored:
			tag, err = exec(ctx, tx, `UPDATE ports SET ignored = true, ignored_by_rule = $2 WHERE id = $1`, p.id, r.ID)
		}
		if err != nil {
			return "", 0, err
		}
		changed += int(tag)
	}
	return r.ID, changed, auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "port_rule.add", r.Label, ip, map[string]any{"action": r.Action, "name": r.NamePattern, "description": r.DescrPattern, "types": r.Types, "group": r.GroupID, "ports": changed})
}

type pgconnTag int64

func exec(ctx context.Context, tx pgx.Tx, sql string, args ...any) (pgconnTag, error) {
	tag, err := tx.Exec(ctx, sql, args...)
	return pgconnTag(tag.RowsAffected()), err
}

// Delete removes a rule. Ports it turned alerts off for get them back; ports it left out come back at
// their device's next poll.
func Delete(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string) error {
	var label string
	if _, err := tx.Exec(ctx, `UPDATE ports SET ignored = false, ignored_by_rule = NULL WHERE ignored_by_rule = $1`, id); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, `DELETE FROM port_rules WHERE id = $1 RETURNING label`, id).Scan(&label)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknown
	}
	if err != nil {
		return err
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "port_rule.delete", label, ip, nil)
}

// ApplyToNew turns alerts off on a device's ports seen for the first time that a mute rule matches,
// and marks every new port as seen by the rules, so a later change by hand stays.
func ApplyToNew(ctx context.Context, tx pgx.Tx, deviceID string, rules []Rule) error {
	rows, err := tx.Query(ctx, `SELECT id::text, name, alias, COALESCE(if_type, 0) FROM ports WHERE device_id = $1 AND NOT rules_applied`, deviceID)
	if err != nil {
		return err
	}
	fresh, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (portRow, error) {
		var p portRow
		return p, row.Scan(&p.id, &p.name, &p.descr, &p.ifType)
	})
	if err != nil || len(fresh) == 0 {
		return err
	}
	batch := &pgx.Batch{}
	for _, p := range fresh {
		if rule, ok := muting(rules, p.name, p.descr, p.ifType); ok {
			batch.Queue(`UPDATE ports SET rules_applied = true, ignored = true, ignored_by_rule = $2 WHERE id = $1 AND NOT ignored`, p.id, rule)
		}
		batch.Queue(`UPDATE ports SET rules_applied = true WHERE id = $1`, p.id)
	}
	return tx.SendBatch(ctx, batch).Close()
}

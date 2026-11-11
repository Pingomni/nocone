package configbackup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

// Configuration rules say what every backed-up configuration must have, or must not: "service
// password-encryption" on every router, no "snmp-server community public" anywhere. Each device's
// latest stored configuration is checked against them. A device that breaks a rule has a finding
// until its configuration is put right, and findings raise an alert.
//
// A rule looks at one line at a time. Plain text is found anywhere in a line, whatever its case;
// a regular expression (RE2, which can't be made to run for long) is tried on each line.

const (
	maxConfigRules = 100
	maxExamples    = 10
)

// ErrRuleNotFound means there is no such rule in this tenant.
var ErrRuleNotFound = errors.New("rule not found")

// Rule is one configuration rule.
type Rule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Match   string `json:"match"`
	Pattern string `json:"pattern"`
	GroupID string `json:"group_id"`
	Group   string `json:"group"`
	Enabled bool   `json:"enabled"`
	// Failing is how many devices break the rule now.
	Failing int `json:"failing"`
}

// Finding is one device breaking one rule.
type Finding struct {
	RuleID     string    `json:"rule_id"`
	Rule       string    `json:"rule"`
	Kind       string    `json:"kind"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Line       int       `json:"line"`
	Since      time.Time `json:"since"`
}

// Preview is how a rule would do on the configurations stored now.
type Preview struct {
	Checked int      `json:"checked"`
	Failing int      `json:"failing"`
	Devices []string `json:"devices"`
}

type matcher func(line string) bool

func (r *Rule) compile() (matcher, error) {
	r.Name, r.Pattern = strings.TrimSpace(r.Name), strings.TrimSpace(r.Pattern)
	if r.Name == "" || len(r.Name) > 128 {
		return nil, auth.FormError("Enter a name of up to 128 characters.")
	}
	if r.Kind != "require" && r.Kind != "forbid" {
		return nil, auth.FormError("Choose whether the line must be there or must not.")
	}
	if r.Pattern == "" || len(r.Pattern) > 300 {
		return nil, auth.FormError("Enter the text to look for, up to 300 characters.")
	}
	switch r.Match {
	case "text":
		want := strings.ToLower(r.Pattern)
		return func(line string) bool { return strings.Contains(strings.ToLower(line), want) }, nil
	case "regex":
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, auth.FormError("That regular expression isn't valid: " + strings.TrimPrefix(err.Error(), "error parsing regexp: ") + ".")
		}
		return re.MatchString, nil
	}
	return nil, auth.FormError("Choose plain text or a regular expression.")
}

// breaks says whether a configuration breaks a rule, and for a forbidden line, where it is.
func breaks(kind string, match matcher, config string) (bool, int) {
	for i, line := range splitLines(config) {
		if match(line) {
			return kind == "forbid", i + 1
		}
	}
	return kind == "require", 0
}

// Rules keeps configuration rules and their findings.
type Rules struct {
	pool *pgxpool.Pool
	box  *secret.Box
}

// NewRules creates a Rules.
func NewRules(pool *pgxpool.Pool, box *secret.Box) *Rules { return &Rules{pool, box} }

// List returns a tenant's rules with how many devices break each.
func (s *Rules) List(ctx context.Context, tenantID string) ([]Rule, error) {
	out := []Rule{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id::text, r.name, r.kind, r.match, r.pattern, COALESCE(r.group_id::text, ''), COALESCE(g.name, ''), r.enabled,
				(SELECT count(*) FROM config_findings f WHERE f.rule_id = r.id)
			FROM config_rules r LEFT JOIN device_groups g ON g.id = r.group_id ORDER BY lower(r.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Rule
			if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Match, &r.Pattern, &r.GroupID, &r.Group, &r.Enabled, &r.Failing); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// Findings lists what breaks which rule now, for one device or, with an empty id, all of them.
func (s *Rules) Findings(ctx context.Context, tenantID, deviceID string) ([]Finding, error) {
	out := []Finding{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT f.rule_id::text, r.name, r.kind, f.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), f.line, f.since
			FROM config_findings f JOIN config_rules r ON r.id = f.rule_id JOIN devices d ON d.id = f.device_id
			WHERE $1 = '' OR f.device_id::text = $1 ORDER BY f.since DESC LIMIT 1000`, deviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Finding
			if err := rows.Scan(&f.RuleID, &f.Rule, &f.Kind, &f.DeviceID, &f.DeviceName, &f.Line, &f.Since); err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

type stored struct {
	deviceID, name string
	config         string
}

// latest reads each device's newest stored configuration, for a group's devices or all of them.
func (s *Rules) latest(ctx context.Context, tx pgx.Tx, groupID string) ([]stored, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT ON (c.device_id) c.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), c.sealed
		FROM device_configs c JOIN devices d ON d.id = c.device_id
		WHERE $1 = '' OR EXISTS (SELECT 1 FROM device_group_members m WHERE m.device_id = c.device_id AND m.group_id::text = $1)
		ORDER BY c.device_id, c.fetched_at DESC`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stored
	for rows.Next() {
		var d stored
		var sealed []byte
		if err := rows.Scan(&d.deviceID, &d.name, &sealed); err != nil {
			return nil, err
		}
		plain, err := s.box.Open(sealed, sealContext(d.deviceID))
		if err != nil {
			continue // a configuration that can't be read can't be judged
		}
		d.config = string(plain)
		out = append(out, d)
	}
	return out, rows.Err()
}

func knownGroup(ctx context.Context, tx pgx.Tx, id string) error {
	if id == "" {
		return nil
	}
	known := false
	if ruleID.MatchString(id) {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_groups WHERE id = $1)`, id).Scan(&known); err != nil {
			return err
		}
	}
	if !known {
		return auth.FormError("That device group doesn't exist.")
	}
	return nil
}

var ruleID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Preview says how a rule would do on the configurations stored now, without saving it.
func (s *Rules) Preview(ctx context.Context, tenantID string, r Rule) (Preview, error) {
	var out Preview
	if r.Name == "" {
		r.Name = "Preview"
	}
	match, err := r.compile()
	if err != nil {
		return out, err
	}
	out.Devices = []string{}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if err := knownGroup(ctx, tx, r.GroupID); err != nil {
			return err
		}
		configs, err := s.latest(ctx, tx, r.GroupID)
		if err != nil {
			return err
		}
		for _, d := range configs {
			out.Checked++
			if bad, _ := breaks(r.Kind, match, d.config); bad {
				out.Failing++
				if len(out.Devices) < maxExamples {
					out.Devices = append(out.Devices, d.name)
				}
			}
		}
		return nil
	})
	return out, err
}

// Save adds a rule, or changes the one with id, and checks every configuration against it at once.
func (s *Rules) Save(ctx context.Context, user auth.User, ip, id string, r Rule) (string, error) {
	if _, err := r.compile(); err != nil {
		return "", err
	}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := knownGroup(ctx, tx, r.GroupID); err != nil {
			return err
		}
		verb := "config_rule.update"
		var err error
		if id == "" {
			verb = "config_rule.create"
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM config_rules`).Scan(&count); err != nil {
				return err
			}
			if count >= maxConfigRules {
				return auth.FormError(fmt.Sprintf("You can have at most %d configuration rules.", maxConfigRules))
			}
			err = tx.QueryRow(ctx, `
				INSERT INTO config_rules (tenant_id, name, kind, match, pattern, group_id, enabled, created_by)
				VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, $7, $8) RETURNING id::text`,
				user.TenantID, r.Name, r.Kind, r.Match, r.Pattern, r.GroupID, r.Enabled, user.Username).Scan(&id)
		} else {
			var tag pgconn.CommandTag
			tag, err = tx.Exec(ctx, `UPDATE config_rules SET name = $2, kind = $3, match = $4, pattern = $5, group_id = NULLIF($6, '')::uuid, enabled = $7 WHERE id = $1`,
				id, r.Name, r.Kind, r.Match, r.Pattern, r.GroupID, r.Enabled)
			if err == nil && tag.RowsAffected() == 0 {
				return ErrRuleNotFound
			}
		}
		if err != nil {
			return err
		}
		if err := s.evaluate(ctx, tx); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, r.Name, ip, map[string]any{"kind": r.Kind, "match": r.Match, "pattern": r.Pattern, "group": r.GroupID, "enabled": r.Enabled})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", auth.FormError("Another rule already has that name.")
	}
	return id, err
}

// Delete removes a rule and its findings.
func (s *Rules) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM config_rules WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "config_rule.delete", name, ip, nil)
	})
}

// evaluate brings the tenant's findings into line with its rules and latest configurations. A
// finding that still holds keeps the time it was first seen.
func (s *Rules) evaluate(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT id::text, name, kind, match, pattern, COALESCE(group_id::text, '') FROM config_rules WHERE enabled`)
	if err != nil {
		return err
	}
	var rules []Rule
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Match, &r.Pattern, &r.GroupID); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	byGroup := map[string][]stored{}
	var ruleIDs, deviceIDs []string
	var lines []int32
	for _, r := range rules {
		match, err := r.compile()
		if err != nil {
			continue
		}
		configs, ok := byGroup[r.GroupID]
		if !ok {
			if configs, err = s.latest(ctx, tx, r.GroupID); err != nil {
				return err
			}
			byGroup[r.GroupID] = configs
		}
		for _, d := range configs {
			if bad, line := breaks(r.Kind, match, d.config); bad {
				ruleIDs, deviceIDs, lines = append(ruleIDs, r.ID), append(deviceIDs, d.deviceID), append(lines, int32(line))
			}
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM config_findings f WHERE NOT EXISTS (
			SELECT 1 FROM unnest($1::uuid[], $2::uuid[]) AS cur(rule_id, device_id) WHERE cur.rule_id = f.rule_id AND cur.device_id = f.device_id)`,
		ruleIDs, deviceIDs); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO config_findings (rule_id, device_id, tenant_id, line)
		SELECT cur.rule_id, cur.device_id, current_setting('app.tenant_id')::uuid, cur.line
		FROM unnest($1::uuid[], $2::uuid[], $3::int[]) AS cur(rule_id, device_id, line)
		ON CONFLICT (rule_id, device_id) DO UPDATE SET line = EXCLUDED.line`, ruleIDs, deviceIDs, lines)
	return err
}

// CheckAll evaluates every tenant that has rules.
func (s *Rules) CheckAll(ctx context.Context) error {
	var tenants []string
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT r.tenant_id::text FROM config_rules r JOIN tenants t ON t.id = r.tenant_id WHERE t.suspended_at IS NULL`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tenants = append(tenants, id)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	var firstErr error
	for _, id := range tenants {
		if err := db.InTenant(ctx, s.pool, id, func(tx pgx.Tx) error { return s.evaluate(ctx, tx) }); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Run checks every few minutes, so a configuration that changed is judged soon after it is stored.
func (s *Rules) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.CheckAll(ctx); err != nil && ctx.Err() == nil {
				slog.Error("check configuration rules", "error", err)
			}
		}
	}
}

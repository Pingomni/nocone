package alert

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

// ErrNotFound means the tenant has no such alert, rule or channel.
var ErrNotFound = errors.New("not found")

// Alert is an alert as shown to users.
type Alert struct {
	ID             string     `json:"id"`
	RuleName       string     `json:"rule_name"`
	DeviceID       string     `json:"device_id"`
	DeviceName     string     `json:"device_name"`
	State          string     `json:"state"`
	Severity       string     `json:"severity"`
	Message        string     `json:"message"`
	StartedAt      time.Time  `json:"started_at"`
	FiredAt        *time.Time `json:"fired_at"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	AckedAt        *time.Time `json:"acked_at"`
	AckedBy        string     `json:"acked_by"`
	Details        []Failed   `json:"details"`
	IgnoredUntil   *time.Time `json:"ignored_until"`
	IgnoredUntilOK bool       `json:"ignored_until_ok"`
	// What it's about, and when things last happened, for the list of alerts.
	EntityType  string     `json:"entity_type"`
	EntityKey   string     `json:"entity_key"`
	EntityName  string     `json:"entity_name"`
	RuleID      string     `json:"rule_id"`
	RuleKind    string     `json:"rule_kind"`
	CheckedAt   *time.Time `json:"checked_at"`
	LastAlerted *time.Time `json:"last_alerted"`
}

// Rule is an alert rule as shown to users.
type Rule struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Threshold  *float64 `json:"threshold"`
	ForSeconds int      `json:"for_seconds"`
	Severity   string   `json:"severity"`
	Enabled    bool     `json:"enabled"`
	OpenAlerts int      `json:"open_alerts"`
	// EscalateAfter repeats a firing alert to all channels, including escalation-only ones, until acknowledged.
	EscalateAfter int `json:"escalate_after_s"`
	// EscalationPolicyID is the chain an unacknowledged alert follows instead, if set.
	EscalationPolicyID string `json:"escalation_policy_id"`
	// Pattern is what a syslog or trap rule looks for: text in a message, or the start of a trap OID.
	Pattern string `json:"pattern"`
	// The rest are for custom checkers: what to watch, what counts as a problem, and who hears.
	EntityType   string      `json:"entity_type"`
	Conditions   []Condition `json:"conditions"`
	MatchAll     bool        `json:"match_all"`
	Ruleset      Ruleset     `json:"ruleset"`
	Message      string      `json:"message"`
	SendRecovery bool        `json:"send_recovery"`
	ChannelIDs   []string    `json:"channel_ids"`
	// TemplateID makes the rule part of a template: it then covers only the template's devices.
	TemplateID   string `json:"template_id"`
	TemplateName string `json:"template_name,omitempty"`
	// KeepTemplate leaves the rule's template as it is when it is changed.
	KeepTemplate bool `json:"-"`
}

// Validate applies the rules for a kind and clears a threshold that doesn't apply.
func (r *Rule) Validate() error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len(r.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	switch r.Kind {
	case "checker":
		r.Threshold = nil
		if err := r.validateChecker(); err != nil {
			return err
		}
	case "device_down", "snmp_down", "port_down", "entity_state", "check_failed", "collector_offline", "service_down", "service_restart", "loop_detected", "ddos", "config_rule":
		r.Threshold = nil
	case "syslog_match", "trap_match":
		r.Threshold = nil
		r.Pattern = strings.TrimSpace(r.Pattern)
		if r.Pattern == "" || len(r.Pattern) > 200 {
			return auth.FormError("Enter the text to match, up to 200 characters.")
		}
	case "port_anomaly":
		if r.Threshold == nil || *r.Threshold < 2 || *r.Threshold > 20 {
			return auth.FormError("Enter a sensitivity between 2 and 20. Lower numbers catch more, and 6 is a good start.")
		}
	case "device_cpu", "port_use":
		if r.Threshold == nil || *r.Threshold <= 0 || *r.Threshold > 100 {
			return auth.FormError("Enter a threshold between 1 and 100 percent.")
		}
	default:
		return auth.FormError("Choose what to watch.")
	}
	if _, ok := severityRank[r.Severity]; !ok {
		return auth.FormError("Choose a severity.")
	}
	if r.ForSeconds < 0 || r.ForSeconds > 86400 {
		return auth.FormError("The wait must be between 0 and 86400 seconds.")
	}
	if r.EscalateAfter != 0 && (r.EscalateAfter < 60 || r.EscalateAfter > 604800) {
		return auth.FormError("Escalation must be off, or between 60 seconds and 7 days.")
	}
	return nil
}

// Channel is a notification channel as shown to users. It never carries secrets.
type Channel struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Target         string     `json:"target"`
	MinSeverity    string     `json:"min_severity"`
	Enabled        bool       `json:"enabled"`
	EscalationOnly bool       `json:"escalation_only"`
	LastError      string     `json:"last_error"`
	LastSentAt     *time.Time `json:"last_sent_at"`
	// Duty is when the channel is on call; nil means always. OnDutyNow says whether it is now.
	Duty      *Duty `json:"duty"`
	OnDutyNow bool  `json:"on_duty_now"`
	// Template is the message template; nil means one kept in the encrypted settings, if any.
	Template *string `json:"template"`
}

// Store is the alert data layer for API requests. Every method is scoped to one tenant.
type Store struct {
	pool   *pgxpool.Pool
	box    *secret.Box
	sender *Sender
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, box *secret.Box, sender *Sender) *Store {
	return &Store{pool: pool, box: box, sender: sender}
}

const alertColumns = `a.id::text, r.name, COALESCE(a.device_id::text, ''), COALESCE(` + deviceLabel + `, CASE r.kind WHEN 'collector_offline' THEN 'Collector' WHEN 'loop_detected' THEN 'Network' WHEN 'ddos' THEN 'Network' ELSE 'Service check' END), a.state, a.severity, a.message, a.started_at, a.fired_at, a.resolved_at, a.acked_at, a.acked_by, a.details, a.ignored_until, a.ignored_until_ok,
	CASE WHEN r.kind = 'checker' THEN r.entity_type WHEN r.kind IN ('port_down', 'port_use', 'port_anomaly') THEN 'port'
		WHEN r.kind IN ('device_down', 'snmp_down', 'device_cpu') THEN 'device'
		WHEN r.kind IN ('service_down', 'service_restart') THEN 'service'
		WHEN r.kind = 'entity_state' THEN COALESCE((SELECT e.kind FROM entities e WHERE e.id = CASE WHEN a.entity_key ~ '^[0-9a-f-]{36}$' THEN a.entity_key::uuid END), 'item')
		ELSE r.kind END,
	a.entity_key,
	COALESCE((SELECT p.name FROM ports p WHERE p.id = CASE WHEN a.entity_key ~ '^[0-9a-f-]{36}$' THEN a.entity_key::uuid END),
		(SELECT e.name FROM entities e WHERE e.id = CASE WHEN a.entity_key ~ '^[0-9a-f-]{36}$' THEN a.entity_key::uuid END), ''),
	r.id::text, r.kind, d.last_polled_at, COALESCE(a.last_escalated_at, a.fired_at)`

func scanAlerts(rows pgx.Rows) ([]Alert, error) {
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.RuleName, &a.DeviceID, &a.DeviceName, &a.State, &a.Severity, &a.Message, &a.StartedAt, &a.FiredAt, &a.ResolvedAt, &a.AckedAt, &a.AckedBy, &a.Details, &a.IgnoredUntil, &a.IgnoredUntilOK, &a.EntityType, &a.EntityKey, &a.EntityName, &a.RuleID, &a.RuleKind, &a.CheckedAt, &a.LastAlerted); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Firing returns current alerts, most severe first, for the tenant or one device.
func (s *Store) Firing(ctx context.Context, tenantID, deviceID string) ([]Alert, error) {
	var out []Alert
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id LEFT JOIN devices d ON d.id = a.device_id
			WHERE a.state = 'firing' AND ($1 = '' OR a.device_id = NULLIF($1, '')::uuid)
			ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 ELSE 2 END, a.acked_at IS NOT NULL, a.fired_at DESC`, deviceID)
		if err != nil {
			return err
		}
		out, err = scanAlerts(rows)
		return err
	})
	return out, err
}

// Open returns current alerts including those still waiting out their delay, worst first.
func (s *Store) Open(ctx context.Context, tenantID string) ([]Alert, error) {
	var out []Alert
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id LEFT JOIN devices d ON d.id = a.device_id
			WHERE a.state <> 'resolved'
			ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 ELSE 2 END, a.state = 'pending', a.acked_at IS NOT NULL, COALESCE(a.fired_at, a.started_at) DESC`)
		if err != nil {
			return err
		}
		out, err = scanAlerts(rows)
		return err
	})
	return out, err
}

// History returns resolved alerts, newest first.
func (s *Store) History(ctx context.Context, tenantID, deviceID string, limit int) ([]Alert, error) {
	var out []Alert
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id LEFT JOIN devices d ON d.id = a.device_id
			WHERE a.state = 'resolved' AND ($2 = '' OR a.device_id::text = $2) ORDER BY a.resolved_at DESC LIMIT $1`, limit, deviceID)
		if err != nil {
			return err
		}
		out, err = scanAlerts(rows)
		return err
	})
	return out, err
}

// Acknowledge marks a firing alert as being handled.
func (s *Store) Acknowledge(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var message string
		err := tx.QueryRow(ctx, `
			UPDATE alerts SET acked_at = now(), acked_by = $2 WHERE id = $1 AND state = 'firing' AND acked_at IS NULL RETURNING message`,
			id, user.Username).Scan(&message)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, db.AckProblemOfAlert, id, user.Username); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert.ack", message, ip, nil)
	})
}

// Rules lists the tenant's rules.
func (s *Store) Rules(ctx context.Context, tenantID string) ([]Rule, error) {
	out := []Rule{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM alert_rules r ORDER BY lower(r.name)`)
		if err != nil {
			return err
		}
		out, err = scanRules(rows)
		return err
	})
	return out, err
}

const ruleColumns = `r.id::text, r.name, r.kind, r.threshold, r.for_seconds, r.severity, r.enabled,
	(SELECT count(*) FROM alerts a WHERE a.rule_id = r.id AND a.state = 'firing'), r.escalate_after_s, r.pattern,
	r.entity_type, r.conditions, r.match_all, r.ruleset, r.message, r.send_recovery, r.channel_ids, COALESCE(r.escalation_policy_id::text, ''),
	COALESCE(r.template_id::text, ''), COALESCE((SELECT t.name FROM templates t WHERE t.id = r.template_id), '')`

func scanRules(rows pgx.Rows) ([]Rule, error) {
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Threshold, &r.ForSeconds, &r.Severity, &r.Enabled, &r.OpenAlerts, &r.EscalateAfter, &r.Pattern,
			&r.EntityType, &r.Conditions, &r.MatchAll, &r.Ruleset, &r.Message, &r.SendRecovery, &r.ChannelIDs, &r.EscalationPolicyID, &r.TemplateID, &r.TemplateName); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func knownTemplate(ctx context.Context, tx pgx.Tx, id string) error {
	if id == "" {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM templates WHERE id::text = $1)`, id).Scan(&ok); err != nil || !ok {
		return auth.FormError("That template no longer exists.")
	}
	return nil
}

func (r *Rule) normalize() {
	// Only a checker offers these, so saving any other rule mustn't turn them off.
	if r.Kind != "checker" {
		r.SendRecovery, r.MatchAll = true, true
		r.EntityType, r.Message = "", ""
		r.Conditions, r.Ruleset = nil, Ruleset{}
	}
	if r.Conditions == nil {
		r.Conditions = []Condition{}
	}
	if r.Kind != "checker" {
		r.TemplateID = ""
	}
	if r.ChannelIDs == nil {
		r.ChannelIDs = []string{}
	}
	if r.Ruleset.Condition == "" && r.Ruleset.Metric == "" {
		r.Ruleset.Condition = "AND"
	}
	if r.Ruleset.Rules == nil && r.Ruleset.Metric == "" {
		r.Ruleset.Rules = []Ruleset{}
	}
}

func ruleDetail(r Rule) map[string]any {
	return map[string]any{"template_id": r.TemplateID, "entity_type": r.EntityType, "conditions": r.Conditions, "match_all": r.MatchAll, "ruleset": r.Ruleset, "send_recovery": r.SendRecovery, "channel_ids": r.ChannelIDs, "kind": r.Kind, "threshold": r.Threshold, "for_seconds": r.ForSeconds, "severity": r.Severity, "enabled": r.Enabled, "escalate_after_s": r.EscalateAfter}
}

// CreateRule adds a rule.
func (s *Store) CreateRule(ctx context.Context, user auth.User, ip string, r Rule) error {
	r.normalize()
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := knownPolicy(ctx, tx, r.EscalationPolicyID); err != nil {
			return err
		}
		if err := knownTemplate(ctx, tx, r.TemplateID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity, enabled, escalate_after_s, pattern, entity_type, conditions, match_all, ruleset, message, send_recovery, channel_ids, escalation_policy_id, template_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, NULLIF($17, '')::uuid, NULLIF($18, '')::uuid)`,
			user.TenantID, r.Name, r.Kind, r.Threshold, r.ForSeconds, r.Severity, r.Enabled, r.EscalateAfter, r.Pattern, r.EntityType, r.Conditions, r.MatchAll, r.Ruleset, r.Message, r.SendRecovery, r.ChannelIDs, r.EscalationPolicyID, r.TemplateID)
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert_rule.create", r.Name, ip, ruleDetail(r))
	})
}

// UpdateRule changes a rule.
func (s *Store) UpdateRule(ctx context.Context, user auth.User, ip, id string, r Rule) error {
	r.normalize()
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := knownPolicy(ctx, tx, r.EscalationPolicyID); err != nil {
			return err
		}
		if r.KeepTemplate {
			r.TemplateID = ""
		}
		if err := knownTemplate(ctx, tx, r.TemplateID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE alert_rules SET name = $2, kind = $3, threshold = $4, for_seconds = $5, severity = $6, enabled = $7, escalate_after_s = $8, pattern = $9,
				entity_type = $10, conditions = $11, match_all = $12, ruleset = $13, message = $14, send_recovery = $15, channel_ids = $16, escalation_policy_id = NULLIF($17, '')::uuid, template_id = CASE WHEN $19 THEN template_id ELSE NULLIF($18, '')::uuid END WHERE id = $1`,
			id, r.Name, r.Kind, r.Threshold, r.ForSeconds, r.Severity, r.Enabled, r.EscalateAfter, r.Pattern, r.EntityType, r.Conditions, r.MatchAll, r.Ruleset, r.Message, r.SendRecovery, r.ChannelIDs, r.EscalationPolicyID, r.TemplateID, r.KeepTemplate)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert_rule.update", r.Name, ip, ruleDetail(r))
	})
}

// DeleteRule removes a rule and its alerts.
func (s *Store) DeleteRule(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM alert_rules WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert_rule.delete", name, ip, nil)
	})
}

// Preview lists what a rule would catch right now, without saving it or raising anything.
func (s *Store) Preview(ctx context.Context, tenantID string, r Rule) ([]string, error) {
	out := []string{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		found, err := findViolations(ctx, tx, rule{kind: r.Kind, threshold: r.Threshold, forSeconds: r.ForSeconds, pattern: r.Pattern, enabled: true,
			entityType: r.EntityType, conditions: r.Conditions, matchAll: r.MatchAll, ruleset: r.Ruleset, message: r.Message}, time.Now())
		if err != nil {
			return err
		}
		for _, v := range found {
			out = append(out, v.message)
		}
		return nil
	})
	return out, err
}

// Channels lists the tenant's channels.
func (s *Store) Channels(ctx context.Context, tenantID string) ([]Channel, error) {
	out := []Channel{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, name, kind, target, min_severity, enabled, escalation_only, last_error, last_sent_at, duty, channel_on_duty(duty, now()), template FROM notification_channels ORDER BY lower(name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Channel
			if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Target, &c.MinSeverity, &c.Enabled, &c.EscalationOnly, &c.LastError, &c.LastSentAt, &c.Duty, &c.OnDutyNow, &c.Template); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// NewChannel is the input for adding a channel.
type NewChannel struct {
	Name        string        `json:"name"`
	Kind        string        `json:"kind"`
	MinSeverity string        `json:"min_severity"`
	Config      ChannelConfig `json:"config"`
	// EscalationOnly channels hear only about alerts nobody has acknowledged in time.
	EscalationOnly bool   `json:"escalation_only"`
	Duty           *Duty  `json:"duty"`
	Template       string `json:"template"`
}

// ChannelUpdate is the input for editing a channel. A nil Config keeps the stored settings.
type ChannelUpdate struct {
	Name           string         `json:"name"`
	MinSeverity    string         `json:"min_severity"`
	Enabled        bool           `json:"enabled"`
	EscalationOnly bool           `json:"escalation_only"`
	Config         *ChannelConfig `json:"config"`
	// Duty replaces the channel's hours; nil means always on duty.
	Duty *Duty `json:"duty"`
	// Template replaces the message template when given; "" goes back to the standard text.
	Template *string `json:"template"`
}

// CreateChannel adds a channel with its settings encrypted.
func (s *Store) CreateChannel(ctx context.Context, user auth.User, ip string, c NewChannel) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || len(c.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if c.MinSeverity == "" {
		c.MinSeverity = "warning"
	}
	if _, ok := severityRank[c.MinSeverity]; !ok {
		return auth.FormError("Choose a minimum severity.")
	}
	if err := c.Config.Validate(c.Kind); err != nil {
		return auth.FormError(capitalize(err.Error()) + ".")
	}
	if err := c.Duty.check(); err != nil {
		return err
	}
	// The template is kept apart from the secrets, so it can be changed on its own.
	if c.Template == "" {
		c.Template = c.Config.Template
	}
	c.Config.Template = ""
	c.Template = strings.TrimSpace(c.Template)
	if c.Template != "" {
		if err := CheckTemplate(c.Template); err != nil {
			return auth.FormError(capitalize(err.Error()) + ".")
		}
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := c.Duty.checkZone(ctx, tx); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		plain, err := json.Marshal(c.Config)
		if err != nil {
			return err
		}
		sealed, err := s.box.Seal(plain, "channel:"+id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO notification_channels (id, tenant_id, name, kind, config, target, min_severity, escalation_only, duty, template) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			id, user.TenantID, c.Name, c.Kind, sealed, c.Config.Target(c.Kind), c.MinSeverity, c.EscalationOnly, c.Duty, c.Template)
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "channel.create", c.Name, ip, map[string]any{"kind": c.Kind, "min_severity": c.MinSeverity})
	})
}

// UpdateChannel edits a channel. Secrets aren't shown, so settings are only replaced if given.
func (s *Store) UpdateChannel(ctx context.Context, user auth.User, ip, id string, u ChannelUpdate) error {
	u.Name = strings.TrimSpace(u.Name)
	if u.Name == "" || len(u.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if _, ok := severityRank[u.MinSeverity]; !ok {
		return auth.FormError("Choose a minimum severity.")
	}
	if err := u.Duty.check(); err != nil {
		return err
	}
	if u.Template != nil {
		text := strings.TrimSpace(*u.Template)
		if text != "" {
			if err := CheckTemplate(text); err != nil {
				return auth.FormError(capitalize(err.Error()) + ".")
			}
		}
		u.Template = &text
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := u.Duty.checkZone(ctx, tx); err != nil {
			return err
		}
		if u.Template != nil {
			if _, err := tx.Exec(ctx, `UPDATE notification_channels SET template = $2 WHERE id = $1`, id, *u.Template); err != nil {
				return err
			}
		}
		var kind string
		err := tx.QueryRow(ctx, `SELECT kind FROM notification_channels WHERE id = $1`, id).Scan(&kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if u.Config != nil {
			if err := u.Config.Validate(kind); err != nil {
				return auth.FormError(capitalize(err.Error()) + ".")
			}
			plain, err := json.Marshal(u.Config)
			if err != nil {
				return err
			}
			sealed, err := s.box.Seal(plain, "channel:"+id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE notification_channels SET config = $2, target = $3, last_error = '' WHERE id = $1`, id, sealed, u.Config.Target(kind)); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE notification_channels SET name = $2, min_severity = $3, enabled = $4, escalation_only = $5, duty = $6 WHERE id = $1`,
			id, u.Name, u.MinSeverity, u.Enabled, u.EscalationOnly, u.Duty)
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "channel.update", u.Name, ip,
			map[string]any{"enabled": u.Enabled, "min_severity": u.MinSeverity, "escalation_only": u.EscalationOnly, "settings_changed": u.Config != nil, "on_call_hours": u.Duty != nil})
	})
}

// DeleteChannel removes a channel and its queued notifications.
func (s *Store) DeleteChannel(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM notification_channels WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "channel.delete", name, ip, nil)
	})
}

// TestChannel sends a test message straight away and returns any delivery error.
func (s *Store) TestChannel(ctx context.Context, tenantID, id string) error {
	var kind string
	var sealed []byte
	var template *string
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, config, template FROM notification_channels WHERE id = $1`, id).Scan(&kind, &sealed, &template)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	cfg, err := openChannelConfig(s.box, sealed, id)
	if err != nil {
		return err
	}
	if template != nil {
		cfg.Template = *template
	}
	sendCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	sendErr := s.sender.Send(sendCtx, kind, cfg, Message{
		Tenant: tenantID, Event: "test", Severity: "warning", Rule: "Test", Device: branding.Name(), Text: "This is a test notification from " + branding.Name() + ".", StartedAt: time.Now(),
	})
	saveErr := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if sendErr != nil {
			_, err := tx.Exec(ctx, `UPDATE notification_channels SET last_error = $2 WHERE id = $1`, id, truncateError(sendErr.Error()))
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE notification_channels SET last_error = '', last_sent_at = now() WHERE id = $1`, id)
		return err
	})
	if sendErr != nil {
		return &DeliveryError{Reason: truncateError(sendErr.Error())}
	}
	return saveErr
}

// DeliveryError reports a failed send with a reason that is safe to show.
type DeliveryError struct{ Reason string }

func (e *DeliveryError) Error() string { return e.Reason }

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

// LogSearch narrows a page of the alert log.
type LogSearch struct {
	DeviceID string
	Query    string
	Severity string
	State    string
	From, To *time.Time
	Limit    int
	Offset   int
}

// SearchLog returns a page of alerts of any state, newest first, and how many match.
func (s *Store) SearchLog(ctx context.Context, tenantID string, f LogSearch) ([]Alert, int, error) {
	out := []Alert{}
	total := 0
	const match = `a.state <> 'pending' AND ($1 = '' OR a.device_id = NULLIF($1, '')::uuid) AND ($2 = '' OR a.message ILIKE $2)
		AND ($3 = '' OR a.severity = $3) AND ($4 = '' OR a.state = $4)
		AND ($5::timestamptz IS NULL OR COALESCE(a.fired_at, a.started_at) >= $5) AND ($6::timestamptz IS NULL OR COALESCE(a.fired_at, a.started_at) <= $6)`
	pattern := ""
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern = "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		args := []any{f.DeviceID, pattern, f.Severity, f.State, f.From, f.To}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM alerts a WHERE `+match, args...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id LEFT JOIN devices d ON d.id = a.device_id
			WHERE `+match+` ORDER BY COALESCE(a.fired_at, a.started_at) DESC, a.id LIMIT $7 OFFSET $8`, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return err
		}
		list, err := scanAlerts(rows)
		if err != nil {
			return err
		}
		if list != nil {
			out = list
		}
		return nil
	})
	return out, total, err
}

var policyID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// knownPolicy checks that a rule's escalation policy is one of this tenant's. The database's own
// reference check doesn't apply row security, so it alone would accept another tenant's.
func knownPolicy(ctx context.Context, tx pgx.Tx, id string) error {
	if id == "" {
		return nil
	}
	known := false
	if policyID.MatchString(id) {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM escalation_policies WHERE id = $1)`, id).Scan(&known); err != nil {
			return err
		}
	}
	if !known {
		return auth.FormError("That escalation policy doesn't exist.")
	}
	return nil
}

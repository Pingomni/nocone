package alert

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

// ErrNotFound means the tenant has no such alert, rule or channel.
var ErrNotFound = errors.New("not found")

// Alert is an alert as shown to users.
type Alert struct {
	ID         string     `json:"id"`
	RuleName   string     `json:"rule_name"`
	DeviceID   string     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	State      string     `json:"state"`
	Severity   string     `json:"severity"`
	Message    string     `json:"message"`
	StartedAt  time.Time  `json:"started_at"`
	FiredAt    *time.Time `json:"fired_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	AckedAt    *time.Time `json:"acked_at"`
	AckedBy    string     `json:"acked_by"`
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
}

// Validate applies the rules for a kind and clears a threshold that doesn't apply.
func (r *Rule) Validate() error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len(r.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	switch r.Kind {
	case "device_down", "port_down":
		r.Threshold = nil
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
	return nil
}

// Channel is a notification channel as shown to users. It never carries secrets.
type Channel struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Target      string     `json:"target"`
	MinSeverity string     `json:"min_severity"`
	Enabled     bool       `json:"enabled"`
	LastError   string     `json:"last_error"`
	LastSentAt  *time.Time `json:"last_sent_at"`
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

const alertColumns = `a.id::text, r.name, a.device_id::text, ` + deviceLabel + `, a.state, a.severity, a.message, a.started_at, a.fired_at, a.resolved_at, a.acked_at, a.acked_by`

func scanAlerts(rows pgx.Rows) ([]Alert, error) {
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.RuleName, &a.DeviceID, &a.DeviceName, &a.State, &a.Severity, &a.Message, &a.StartedAt, &a.FiredAt, &a.ResolvedAt, &a.AckedAt, &a.AckedBy); err != nil {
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
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id JOIN devices d ON d.id = a.device_id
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

// History returns resolved alerts, newest first.
func (s *Store) History(ctx context.Context, tenantID string, limit int) ([]Alert, error) {
	var out []Alert
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+alertColumns+` FROM alerts a JOIN alert_rules r ON r.id = a.rule_id JOIN devices d ON d.id = a.device_id
			WHERE a.state = 'resolved' ORDER BY a.resolved_at DESC LIMIT $1`, limit)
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
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert.ack", message, ip, nil)
	})
}

// Rules lists the tenant's rules.
func (s *Store) Rules(ctx context.Context, tenantID string) ([]Rule, error) {
	out := []Rule{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id::text, r.name, r.kind, r.threshold, r.for_seconds, r.severity, r.enabled,
				(SELECT count(*) FROM alerts a WHERE a.rule_id = r.id AND a.state = 'firing')
			FROM alert_rules r ORDER BY lower(r.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Rule
			if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Threshold, &r.ForSeconds, &r.Severity, &r.Enabled, &r.OpenAlerts); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func ruleDetail(r Rule) map[string]any {
	return map[string]any{"kind": r.Kind, "threshold": r.Threshold, "for_seconds": r.ForSeconds, "severity": r.Severity, "enabled": r.Enabled}
}

// CreateRule adds a rule.
func (s *Store) CreateRule(ctx context.Context, user auth.User, ip string, r Rule) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity, enabled) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			user.TenantID, r.Name, r.Kind, r.Threshold, r.ForSeconds, r.Severity, r.Enabled)
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert_rule.create", r.Name, ip, ruleDetail(r))
	})
}

// UpdateRule changes a rule.
func (s *Store) UpdateRule(ctx context.Context, user auth.User, ip, id string, r Rule) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE alert_rules SET name = $2, kind = $3, threshold = $4, for_seconds = $5, severity = $6, enabled = $7 WHERE id = $1`,
			id, r.Name, r.Kind, r.Threshold, r.ForSeconds, r.Severity, r.Enabled)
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

// Channels lists the tenant's channels.
func (s *Store) Channels(ctx context.Context, tenantID string) ([]Channel, error) {
	out := []Channel{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, name, kind, target, min_severity, enabled, last_error, last_sent_at FROM notification_channels ORDER BY lower(name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Channel
			if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Target, &c.MinSeverity, &c.Enabled, &c.LastError, &c.LastSentAt); err != nil {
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
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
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
			INSERT INTO notification_channels (id, tenant_id, name, kind, config, target, min_severity) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, user.TenantID, c.Name, c.Kind, sealed, c.Config.Target(c.Kind), c.MinSeverity)
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "channel.create", c.Name, ip, map[string]any{"kind": c.Kind, "min_severity": c.MinSeverity})
	})
}

// SetChannelEnabled turns a channel on or off.
func (s *Store) SetChannelEnabled(ctx context.Context, user auth.User, ip, id string, enabled bool) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE notification_channels SET enabled = $2 WHERE id = $1 RETURNING name`, id, enabled).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "channel.update", name, ip, map[string]any{"enabled": enabled})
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
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, config FROM notification_channels WHERE id = $1`, id).Scan(&kind, &sealed)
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
	sendCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	sendErr := s.sender.Send(sendCtx, kind, cfg, Message{
		Event: "test", Severity: "warning", Rule: "Test", Device: "NOCOne", Text: "This is a test notification from NOCOne.", StartedAt: time.Now(),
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

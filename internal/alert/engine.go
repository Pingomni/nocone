// Package alert evaluates alert rules, tracks alert state and delivers notifications.
package alert

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// Engine periodically compares rules with the latest polled state.
type Engine struct {
	pool *pgxpool.Pool
}

// NewEngine creates an Engine.
func NewEngine(pool *pgxpool.Pool) *Engine { return &Engine{pool: pool} }

// Run evaluates rules every 15 seconds until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.Evaluate(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("evaluate alerts", "error", err)
			}
		}
	}
}

type rule struct {
	id, tenantID, name, kind, severity string
	threshold                          *float64
	forSeconds                         int
	enabled                            bool
}

type violation struct {
	key, deviceID, message string
}

// Evaluate runs every rule once. now is passed in so tests can move time forward.
func (e *Engine) Evaluate(ctx context.Context, now time.Time) error {
	if err := seedDefaults(ctx, e.pool); err != nil {
		return fmt.Errorf("seed rules: %w", err)
	}
	var rules []rule
	err := db.AsSystem(ctx, e.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, name, kind, severity, threshold, for_seconds, enabled FROM alert_rules`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r rule
			if err := rows.Scan(&r.id, &r.tenantID, &r.name, &r.kind, &r.severity, &r.threshold, &r.forSeconds, &r.enabled); err != nil {
				return err
			}
			rules = append(rules, r)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("load rules: %w", err)
	}
	for _, r := range rules {
		// One rule failing must not stop the others from being evaluated.
		if err := db.InTenant(ctx, e.pool, r.tenantID, func(tx pgx.Tx) error { return evaluateRule(ctx, tx, r, now) }); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Error("evaluate rule", "rule", r.id, "error", err)
		}
	}
	return nil
}

// seedDefaults gives each new tenant a useful starting set. The flag stops rules a tenant
// deleted on purpose from coming back.
func seedDefaults(ctx context.Context, pool *pgxpool.Pool) error {
	return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE tenants SET alert_rules_seeded = true WHERE NOT alert_rules_seeded RETURNING id::text`)
		if err != nil {
			return err
		}
		var tenants []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			tenants = append(tenants, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range tenants {
			_, err := tx.Exec(ctx, `
				INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity) VALUES
				($1, 'Device down', 'device_down', NULL, 60, 'critical'),
				($1, 'Described port down', 'port_down', NULL, 60, 'serious'),
				($1, 'High port use', 'port_use', 80, 300, 'warning'),
				($1, 'High CPU', 'device_cpu', 90, 300, 'warning')`, id)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

const deviceLabel = `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`

// findViolations returns what breaks a rule right now. Devices in maintenance are skipped. Port and
// CPU rules skip devices that are down: their data is stale, and "Device down" already covers them.
func findViolations(ctx context.Context, tx pgx.Tx, r rule, now time.Time) ([]violation, error) {
	if !r.enabled {
		return nil, nil
	}
	threshold := 0.0
	if r.threshold != nil {
		threshold = *r.threshold
	}
	var query string
	switch r.kind {
	case "device_down":
		query = `SELECT d.id::text, d.id::text, ` + deviceLabel + ` || ' is down'
			FROM devices d WHERE d.status = 'down' AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "device_cpu":
		query = `SELECT d.id::text, d.id::text, ` + deviceLabel + ` || ' CPU is at ' || round(d.cpu_percent::numeric, 0) || '%'
			FROM devices d WHERE d.status = 'up' AND d.cpu_percent > $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "port_down":
		query = `SELECT p.id::text, d.id::text, ` + deviceLabel + ` || ' port ' || p.name || ' (' || p.alias || ') is down'
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND p.admin_up AND NOT p.oper_up AND p.alias <> '' AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "port_use":
		query = `SELECT p.id::text, d.id::text, ` + deviceLabel + ` || ' port ' || p.name || ' is at ' || round((greatest(p.in_bps, p.out_bps) / p.speed_bps * 100)::numeric, 0) || '% of its speed'
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND p.speed_bps > 0 AND greatest(p.in_bps, p.out_bps) / p.speed_bps * 100 > $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	default:
		return nil, fmt.Errorf("unknown rule kind %q", r.kind)
	}
	args := []any{threshold, now}
	if r.kind == "device_down" || r.kind == "port_down" {
		// These queries don't use the threshold, and Postgres can't infer an unused parameter's type.
		query = "WITH unused AS (SELECT $1::double precision) " + query
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []violation
	for rows.Next() {
		var v violation
		if err := rows.Scan(&v.key, &v.deviceID, &v.message); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func evaluateRule(ctx context.Context, tx pgx.Tx, r rule, now time.Time) error {
	violations, err := findViolations(ctx, tx, r, now)
	if err != nil {
		return err
	}
	current := make(map[string]violation, len(violations))
	for _, v := range violations {
		current[v.key] = v
	}

	type open struct {
		id, key, state string
		started        time.Time
		inMaintenance  bool
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id::text, a.entity_key, a.state, a.started_at, COALESCE(d.maintenance_until > $2, false)
		FROM alerts a JOIN devices d ON d.id = a.device_id
		WHERE a.rule_id = $1 AND a.state <> 'resolved'`, r.id, now)
	if err != nil {
		return err
	}
	var existing []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.key, &o.state, &o.started, &o.inMaintenance); err != nil {
			rows.Close()
			return err
		}
		existing = append(existing, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	hold := time.Duration(r.forSeconds) * time.Second
	seen := make(map[string]bool, len(existing))
	for _, o := range existing {
		seen[o.key] = true
		v, stillBad := current[o.key]
		switch {
		case stillBad && o.state == "pending" && now.Sub(o.started) >= hold:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET state = 'firing', fired_at = $2, message = $3 WHERE id = $1`, o.id, now, v.message); err != nil {
				return err
			}
			if err := enqueue(ctx, tx, r, o.id, "firing"); err != nil {
				return err
			}
		case stillBad:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET message = $2 WHERE id = $1`, o.id, v.message); err != nil {
				return err
			}
		case o.inMaintenance:
			// Maintenance hides the problem from the query but doesn't mean it's fixed. Decide once it ends.
		case o.state == "pending":
			// It recovered within the hold time, so nobody needs to hear about it.
			if _, err := tx.Exec(ctx, `DELETE FROM alerts WHERE id = $1`, o.id); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET state = 'resolved', resolved_at = $2 WHERE id = $1`, o.id, now); err != nil {
				return err
			}
			if err := enqueue(ctx, tx, r, o.id, "resolved"); err != nil {
				return err
			}
		}
	}
	for _, v := range violations {
		if seen[v.key] {
			continue
		}
		state := "pending"
		var firedAt *time.Time
		if hold == 0 {
			state = "firing"
			firedAt = &now
		}
		var id string
		err := tx.QueryRow(ctx, `
			INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
			r.tenantID, r.id, v.deviceID, v.key, state, r.severity, v.message, now, firedAt).Scan(&id)
		if err != nil {
			return err
		}
		if state == "firing" {
			if err := enqueue(ctx, tx, r, id, "firing"); err != nil {
				return err
			}
		}
	}
	return nil
}

var severityRank = map[string]int{"warning": 1, "serious": 2, "critical": 3}

func enqueue(ctx context.Context, tx pgx.Tx, r rule, alertID, event string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications (tenant_id, channel_id, alert_id, event)
		SELECT $1, c.id, $2, $3 FROM notification_channels c
		WHERE c.tenant_id = $1 AND c.enabled AND
			(CASE c.min_severity WHEN 'warning' THEN 1 WHEN 'serious' THEN 2 ELSE 3 END) <= $4`,
		r.tenantID, alertID, event, severityRank[r.severity])
	return err
}

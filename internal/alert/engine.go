// Package alert evaluates alert rules, tracks alert state and delivers notifications.
package alert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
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

const evaluatorLock = 7240001

type rule struct {
	id, tenantID, name, kind, severity string
	threshold                          *float64
	forSeconds, escalateAfter          int
	pattern                            string
	enabled                            bool
	entityType, message                string
	conditions                         []Condition
	matchAll, sendRecovery             bool
	ruleset                            Ruleset
	channelIDs                         []string
	// templateID limits a checker to its template's devices.
	templateID string
	// steps and repeatS are the rule's escalation policy, if it has one.
	steps   []EscalationStep
	repeatS int
}

type violation struct {
	key, deviceID, message string
	failed                 []Failed
}

// Evaluate runs every rule once. now is passed in so tests can move time forward.
func (e *Engine) Evaluate(ctx context.Context, now time.Time) error {
	// With several servers, only one evaluates at a time. If it dies, its lock goes with its
	// connection and another takes over on the next cycle.
	_, err := db.WithLock(ctx, e.pool, evaluatorLock, func() error { return e.evaluateLocked(ctx, now) })
	return err
}

// evaluateLocked is Evaluate's work, run while this server holds the lock.
func (e *Engine) evaluateLocked(ctx context.Context, now time.Time) error {
	var err error
	if err := seedDefaults(ctx, e.pool); err != nil {
		return fmt.Errorf("seed rules: %w", err)
	}
	var rules []rule
	err = db.AsSystem(ctx, e.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, name, kind, severity, threshold, for_seconds, escalate_after_s, enabled, pattern, entity_type, message, conditions, match_all, send_recovery, ruleset, channel_ids, COALESCE(template_id::text, ''),
			COALESCE((SELECT p.steps FROM escalation_policies p WHERE p.id = alert_rules.escalation_policy_id), '[]'),
			COALESCE((SELECT p.repeat_s FROM escalation_policies p WHERE p.id = alert_rules.escalation_policy_id), 0)
			FROM alert_rules WHERE `+db.TenantActive)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r rule
			if err := rows.Scan(&r.id, &r.tenantID, &r.name, &r.kind, &r.severity, &r.threshold, &r.forSeconds, &r.escalateAfter, &r.enabled, &r.pattern, &r.entityType, &r.message, &r.conditions, &r.matchAll, &r.sendRecovery, &r.ruleset, &r.channelIDs, &r.templateID, &r.steps, &r.repeatS); err != nil {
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
				($1, 'SNMP not answering', 'snmp_down', NULL, 300, 'warning'),
				($1, 'Described port down', 'port_down', NULL, 60, 'serious'),
				($1, 'High port use', 'port_use', 80, 300, 'warning'),
				($1, 'High CPU', 'device_cpu', 90, 300, 'warning'),
				($1, 'Collector offline', 'collector_offline', NULL, 180, 'critical'),
				($1, 'Hardware or routing problem', 'entity_state', NULL, 120, 'serious'),
				($1, 'Service down', 'service_down', NULL, 60, 'serious'),
				($1, 'Service restarted', 'service_restart', NULL, 0, 'warning'),
				($1, 'Network loop', 'loop_detected', NULL, 0, 'critical'),
				($1, 'DDoS attack', 'ddos', NULL, 0, 'critical'),
				($1, 'Configuration breaks a rule', 'config_rule', NULL, 0, 'serious')`, id)
			if err != nil {
				return err
			}
			// Fires only for readings someone has set limits on, so it's quiet until then.
			_, err = tx.Exec(ctx, `
				INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity, entity_type, conditions, match_all)
				VALUES ($1, 'Reading outside its limits', 'checker', 120, 'serious', 'sensor',
					'[{"metric":"value","op":"gt","value":"@limit_high"},{"metric":"value","op":"lt","value":"@limit_low"}]', false)`, id)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

const deviceLabel = `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`

// behindFailure is true when a device depends, directly or not, on one that is down. Such a
// device is unreachable as a consequence, so only the failed parent should raise an alert.
const behindFailure = `EXISTS (
	WITH RECURSIVE chain AS (
		SELECT parent_id, 1 AS depth FROM devices WHERE id = d.id
		UNION ALL
		SELECT p.parent_id, c.depth + 1 FROM devices p JOIN chain c ON p.id = c.parent_id WHERE c.depth < 32
	)
	SELECT 1 FROM chain c JOIN devices p ON p.id = c.parent_id WHERE p.status = 'down'
)`

// portCovered is true for a port that's down because of a port beneath it, as a sub-interface is when
// its LAG fails: one fault shouldn't send thirty alerts. The port beneath must itself be reported, or
// be turned off on purpose, or this would hide the fault altogether. Sub-interfaces go by name as well
// as by the stack table, because Junos stacks ae10.712 on xe-5/0/6.712 rather than on ae10.
const portCovered = `EXISTS (
	SELECT 1 FROM ports low
	WHERE low.device_id = p.device_id AND low.id <> p.id AND NOT low.oper_up
	  AND (NOT low.admin_up OR (low.alias <> '' AND NOT low.ignored))
	  AND (low.name = split_part(p.name, '.', 1) OR low.name IN (
		SELECT s.attrs->>'child' FROM entities s
		WHERE s.device_id = p.device_id AND s.kind = 'port_stack' AND s.attrs->>'parent' = p.name))
)`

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
	if r.kind == "checker" {
		return checkerViolations(ctx, tx, r, now)
	}
	var query string
	switch r.kind {
	case "device_down":
		query = `SELECT d.id::text, d.id::text, ` + deviceLabel + ` || ' is down'
			FROM devices d WHERE d.status = 'down' AND NOT ` + behindFailure + ` AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "snmp_down":
		query = `SELECT d.id::text, d.id::text, ` + deviceLabel + ` || ' is online but not answering SNMP'
			FROM devices d WHERE d.status = 'snmp_down' AND NOT ` + behindFailure + ` AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "port_anomaly":
		// Traffic far from this port's own usual level. It needs enough history to know what's usual, and a
		// change too small to matter is ignored however rare it is. Once an hour of the week has about
		// two weeks behind it, the port is compared with that hour, so a regular busy period isn't unusual.
		query = `SELECT p.id::text, d.id::text, ` + deviceLabel + ` || ' port ' || p.name || ' traffic is unusual: ' || round((GREATEST(p.in_bps, p.out_bps) / 1000000)::numeric, 1) || ' Mbps, usually about ' || round((COALESCE(h.mean, p.baseline_mean) / 1000000)::numeric, 1)
			FROM ports p JOIN devices d ON d.id = p.device_id
			LEFT JOIN port_baseline_hours h ON h.port_id = p.id AND h.samples >= 24
				AND h.hour_of_week = EXTRACT(DOW FROM $2::timestamptz AT TIME ZONE 'UTC')::int * 24 + EXTRACT(HOUR FROM $2::timestamptz AT TIME ZONE 'UTC')::int
			WHERE d.status = 'up' AND NOT p.ignored AND p.baseline_samples >= 500 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)
			  AND abs(GREATEST(p.in_bps, p.out_bps) - COALESCE(h.mean, p.baseline_mean)) > $1 * sqrt(GREATEST(COALESCE(h.variance, p.baseline_var), 0))
			  AND abs(GREATEST(p.in_bps, p.out_bps) - COALESCE(h.mean, p.baseline_mean)) > GREATEST(1000000, p.speed_bps * 0.05)`
	case "device_cpu":
		query = `SELECT d.id::text, d.id::text, ` + deviceLabel + ` || ' CPU is at ' || round(d.cpu_percent::numeric, 0) || '%'
			FROM devices d WHERE d.status = 'up' AND d.cpu_percent > $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "port_down":
		query = `SELECT p.id::text, d.id::text, ` + deviceLabel + ` || ' port ' || p.name || ' (' || p.alias || ') is down' || COALESCE(', with ' || NULLIF((
				SELECT count(*) FROM ports sub WHERE sub.device_id = p.device_id AND sub.name LIKE p.name || '.%'
				  AND sub.admin_up AND NOT sub.oper_up AND sub.alias <> '' AND NOT sub.ignored), 0) || ' interfaces on it', '')
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND NOT p.ignored AND p.admin_up AND NOT p.oper_up AND p.alias <> '' AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)
			  AND NOT ` + portCovered
	case "entity_state":
		query = `SELECT e.id::text, d.id::text, ` + deviceLabel + ` || ': ' || e.name || ' is ' || lower(COALESCE(NULLIF(e.state_text, ''), e.state))
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE NOT e.ignored AND d.status = 'up' AND e.state = 'critical' AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)
			  AND NOT (e.kind = 'bgp_peer' AND e.attrs->>'admin' = 'stopped') -- An administrator stopped that peer on purpose.
			  AND e.kind <> 'service'` // Services have rules of their own.
	case "service_down":
		query = `SELECT e.id::text, d.id::text, ` + deviceLabel + ` || ' service ' || e.name || ' is ' || lower(COALESCE(NULLIF(e.state_text, ''), 'down'))
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE NOT e.ignored AND d.status <> 'down' AND e.kind = 'service' AND e.state = 'critical' AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "service_restart":
		// Fires on the restart and clears by itself once it's past, so it says "it happened", not "it's broken".
		query = `SELECT e.id::text, d.id::text, ` + deviceLabel + ` || ' service ' || e.name || ' restarted at ' || to_char((e.attrs->>'restarted_at')::timestamptz, 'HH24:MI') || ' UTC'
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE NOT e.ignored AND e.kind = 'service' AND e.attrs->>'restarted_at' IS NOT NULL AND (e.attrs->>'restarted_at')::timestamptz > $2::timestamptz - interval '15 minutes'
			  AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "loop_detected":
		// Problems has already read the signs together and waited for them to last, so this fires at once
		// and clears when the problem does. A loop across several devices belongs to none of them.
		query = `SELECT p.id::text, COALESCE(p.device_id::text, ''), p.title
			FROM problems p LEFT JOIN devices d ON d.id = p.device_id
			WHERE p.state = 'open' AND p.closed_at IS NULL AND p.kind IN ('l2_loop', 'l2_loop_network', 'l3_loop', 'l3_loop_network', 'path_loop')
			  AND (d.id IS NULL OR d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "ddos":
		// The detector has already judged the traffic over a minute, so this fires at once and clears
		// when the attack ends. An attack seen in flows belongs to the router that saw most of it.
		query = `SELECT e.id::text, COALESCE(e.device_id::text, ''), e.summary || COALESCE('. Customer: ' || client_of_address(e.target), '') || COALESCE((
				SELECT '. Blackholed until ' || to_char(m.ends_at AT TIME ZONE 'UTC', 'HH24:MI') || ' UTC' FROM ddos_mitigations m
				WHERE m.tenant_id = e.tenant_id AND m.target = e.target AND m.state = 'active' LIMIT 1), '')
			FROM ddos_events e LEFT JOIN devices d ON d.id = e.device_id
			WHERE e.ended_at IS NULL AND (d.id IS NULL OR d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "config_rule":
		// A finding says only which rule and device, never a line of the configuration, so the alert
		// can go to any channel.
		query = `SELECT f.rule_id::text || ':' || f.device_id::text, d.id::text, ` + deviceLabel + ` || ': the configuration breaks the rule "' || c.name || '"' ||
				CASE c.kind WHEN 'forbid' THEN ' (line ' || f.line || ' must not be there)' ELSE ' (a required line is missing)' END
			FROM config_findings f JOIN config_rules c ON c.id = f.rule_id JOIN devices d ON d.id = f.device_id
			WHERE c.enabled AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	case "syslog_match":
		// The wait is the look-back here: the alert clears once no match has arrived for that long.
		return logViolations(ctx, tx, `
			SELECT d.id::text, d.id::text, `+deviceLabel+` || ' logged: ' || left(max(m.message), 160)
			FROM syslog_messages m JOIN devices d ON d.id = m.device_id
			WHERE m.at > $3 AND m.at <= $2::timestamptz + interval '2 minutes' AND m.message ILIKE $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)
			GROUP BY d.id`, r, now)
	case "trap_match":
		return logViolations(ctx, tx, `
			SELECT d.id::text, d.id::text, `+deviceLabel+` || ' sent trap ' || max(t.trap_oid)
			FROM snmp_traps t JOIN devices d ON d.id = t.device_id
			WHERE t.at > $3 AND t.trap_oid LIKE $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)
			GROUP BY d.id`, r, now)
	case "collector_offline", "check_failed":
		// Neither belongs to a device, so these alerts have no device attached.
		list := `SELECT c.id::text, c.name || ': ' || c.detail FROM service_checks c WHERE c.status = 'failed' AND c.enabled`
		var args []any
		if r.kind == "collector_offline" {
			list = `SELECT c.id::text, 'Collector ' || c.name || ' at site ' || c.site || ' has stopped reporting' FROM collectors c WHERE COALESCE(c.last_seen_at, c.created_at) < $1`
			args = []any{now.Add(-time.Minute)}
		}
		rows, err := tx.Query(ctx, list, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []violation
		for rows.Next() {
			var v violation
			if err := rows.Scan(&v.key, &v.message); err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, rows.Err()
	case "port_use":
		query = `SELECT p.id::text, d.id::text, ` + deviceLabel + ` || ' port ' || p.name || ' is at ' || round((greatest(p.in_bps, p.out_bps) / p.speed_bps * 100)::numeric, 0) || '% of its speed'
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND NOT p.ignored AND p.speed_bps > 0 AND greatest(p.in_bps, p.out_bps) / p.speed_bps * 100 > $1 AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	default:
		return nil, fmt.Errorf("unknown rule kind %q", r.kind)
	}
	args := []any{threshold, now}
	if r.kind == "device_down" || r.kind == "snmp_down" || r.kind == "port_down" || r.kind == "entity_state" || r.kind == "service_down" || r.kind == "service_restart" || r.kind == "loop_detected" || r.kind == "ddos" || r.kind == "config_rule" {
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

func logViolations(ctx context.Context, tx pgx.Tx, query string, r rule, now time.Time) ([]violation, error) {
	pattern := r.pattern
	if r.kind == "trap_match" {
		pattern += "%"
	} else {
		pattern = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(r.pattern) + "%"
	}
	window := now.Add(-time.Duration(max(r.forSeconds, 60)) * time.Second)
	rows, err := tx.Query(ctx, query, pattern, now, window)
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

// coveredPorts lists the ports now reported through the port beneath them.
func coveredPorts(ctx context.Context, tx pgx.Tx, r rule) (map[string]bool, error) {
	covered := map[string]bool{}
	if r.kind != "port_down" {
		return covered, nil
	}
	rows, err := tx.Query(ctx, `SELECT p.id::text FROM ports p WHERE NOT p.oper_up AND `+portCovered)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		covered[id] = true
	}
	return covered, rows.Err()
}

func evaluateRule(ctx context.Context, tx pgx.Tx, r rule, now time.Time) error {
	violations, err := findViolations(ctx, tx, r, now)
	if err != nil {
		return err
	}
	covered, err := coveredPorts(ctx, tx, r)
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
		held           bool
		fired          *time.Time
		lastEscalated  *time.Time
		acked, ignored bool
		step           int
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id::text, a.entity_key, a.state, a.started_at, COALESCE(d.maintenance_until > $2, false) OR `+behindFailure+`,
			a.fired_at, a.last_escalated_at, a.acked_at IS NOT NULL, a.ignored_until_ok OR COALESCE(a.ignored_until > $2, false), a.escalation_step
		FROM alerts a LEFT JOIN devices d ON d.id = a.device_id
		WHERE a.rule_id = $1 AND a.state <> 'resolved'`, r.id, now)
	if err != nil {
		return err
	}
	var existing []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.key, &o.state, &o.started, &o.held, &o.fired, &o.lastEscalated, &o.acked, &o.ignored, &o.step); err != nil {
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
	if r.kind == "syslog_match" || r.kind == "trap_match" {
		hold = 0 // for these, the wait is how far back to look
	}
	seen := make(map[string]bool, len(existing))
	for _, o := range existing {
		seen[o.key] = true
		v, stillBad := current[o.key]
		switch {
		case stillBad && o.state == "pending" && now.Sub(o.started) >= hold:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET state = 'firing', fired_at = $2, message = $3, details = $4 WHERE id = $1`, o.id, now, v.message, failedList(v.failed)); err != nil {
				return err
			}
			if !o.ignored {
				if err := enqueue(ctx, tx, r, o.id, "firing"); err != nil {
					return err
				}
			}
		case stillBad:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET message = $2, details = $3 WHERE id = $1`, o.id, v.message, failedList(v.failed)); err != nil {
				return err
			}
			if o.state == "firing" && !o.ignored && !o.acked && len(r.steps) > 0 {
				// A policy takes the place of the rule's own single repeat.
				if err := escalate(ctx, tx, r, o.id, o.step, o.fired, o.lastEscalated, now); err != nil {
					return err
				}
			} else if o.state == "firing" && !o.ignored && escalationDue(r, o.acked, o.fired, o.lastEscalated, now) {
				if _, err := tx.Exec(ctx, `UPDATE alerts SET last_escalated_at = $2 WHERE id = $1`, o.id, now); err != nil {
					return err
				}
				if err := enqueue(ctx, tx, r, o.id, "escalated"); err != nil {
					return err
				}
			}
		case o.held:
			// Maintenance or a failed parent hides the problem from the query but doesn't mean
			// it's fixed. Decide once that ends.
		case o.state == "pending":
			// It recovered within the hold time, so nobody needs to hear about it.
			if _, err := tx.Exec(ctx, `DELETE FROM alerts WHERE id = $1`, o.id); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(ctx, `UPDATE alerts SET state = 'resolved', resolved_at = $2 WHERE id = $1`, o.id, now); err != nil {
				return err
			}
			// A port now covered by the one beneath it hasn't recovered, so don't say it has.
			if r.sendRecovery && !o.ignored && !covered[o.key] {
				if err := enqueue(ctx, tx, r, o.id, "resolved"); err != nil {
					return err
				}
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
			INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at, details)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id::text`,
			r.tenantID, r.id, nullable(v.deviceID), v.key, state, r.severity, v.message, now, firedAt, failedList(v.failed)).Scan(&id)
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

// escalationDue is true when a firing alert has gone unacknowledged for the rule's limit, and
// keeps being true at that interval until someone acknowledges it.
func escalationDue(r rule, acked bool, fired, lastEscalated *time.Time, now time.Time) bool {
	if r.escalateAfter <= 0 || acked {
		return false
	}
	since := fired
	if lastEscalated != nil {
		since = lastEscalated
	}
	return since != nil && now.Sub(*since) >= time.Duration(r.escalateAfter)*time.Second
}

func failedList(failed []Failed) []Failed {
	if failed == nil {
		return []Failed{}
	}
	return failed
}

func channelList(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

func nullable(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

var severityRank = map[string]int{"warning": 1, "serious": 2, "critical": 3}

func enqueue(ctx context.Context, tx pgx.Tx, r rule, alertID, event string) error {
	// Whatever tells people also asks for the rule's response actions. A silenced alert reaches neither.
	if err := requestActions(ctx, tx, r, alertID, event); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications (tenant_id, channel_id, alert_id, event)
		SELECT $1, c.id, $2, $3 FROM notification_channels c
		WHERE c.tenant_id = $1 AND c.enabled AND
			(CASE c.min_severity WHEN 'warning' THEN 1 WHEN 'serious' THEN 2 ELSE 3 END) <= $4 AND
			(NOT c.escalation_only OR $3 = 'escalated') AND
			(cardinality($5::text[]) = 0 OR c.id::text = ANY($5::text[])) AND
			-- Off duty, a channel still hears that an alert it was told about has cleared.
			(channel_on_duty(c.duty, now()) OR ($3 = 'resolved' AND EXISTS (SELECT 1 FROM notifications n WHERE n.alert_id = $2 AND n.channel_id = c.id)))`,
		r.tenantID, alertID, event, severityRank[r.severity], channelList(r.channelIDs))
	return err
}

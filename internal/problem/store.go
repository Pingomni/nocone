package problem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

const (
	workerLock = 7240003
	// clearAfter is how long a problem must stay away before it counts as resolved.
	clearAfter = 15 * time.Minute
	// reopenWithin makes a problem that returns this soon the same problem, not a new one.
	reopenWithin = time.Hour
	eventHistory = 24 * time.Hour
)

// ErrNotFound means the device or problem doesn't exist, or the user can't see it.
var ErrNotFound = errors.New("not found")

// Problem is one problem as shown to people.
type Problem struct {
	ID          string     `json:"id"`
	DeviceID    *string    `json:"device_id"`
	DeviceName  string     `json:"device_name"`
	Kind        string     `json:"kind"`
	Severity    string     `json:"severity"`
	State       string     `json:"state"`
	Title       string     `json:"title"`
	Cause       string     `json:"cause"`
	Advice      string     `json:"advice"`
	Evidence    []string   `json:"evidence"`
	Occurrences int        `json:"occurrences"`
	OpenedAt    *time.Time `json:"opened_at"`
	LastSeen    time.Time  `json:"last_seen"`
	ResolvedAt  *time.Time `json:"resolved_at"`
	AckedBy     string     `json:"acked_by"`
	AckedAt     *time.Time `json:"acked_at"`
	ClosedBy    string     `json:"closed_by"`
	ClosedAt    *time.Time `json:"closed_at"`
}

// ScanResult says what a scan found.
type ScanResult struct {
	Devices  int `json:"devices"`
	Opened   int `json:"opened"`
	Open     int `json:"open"`
	Watching int `json:"watching"`
	Resolved int `json:"resolved"`
}

// Store reads and updates problems.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Scan looks through one device's data, or every device's when deviceID is empty, and updates what
// is open. A scan of one device leaves other devices and whole-network problems alone.
func (s *Store) Scan(ctx context.Context, tenantID, deviceID string, now time.Time) (ScanResult, error) {
	var result ScanResult
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		// The scheduled scan and someone pressing the button mustn't both open the same problem.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('problems' || $1))`, tenantID); err != nil {
			return err
		}
		snap, err := load(ctx, tx, deviceID, now)
		if err != nil {
			return err
		}
		if deviceID != "" {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, deviceID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrNotFound
			}
		}
		settings, err := LoadSettings(ctx, tx)
		if err != nil {
			return err
		}
		snap.Limits = settings.Limits
		result, err = reconcile(ctx, tx, tenantID, deviceID, settings.apply(Analyse(snap, deviceID == "", now)), now)
		result.Devices = len(snap.Devices)
		return err
	})
	return result, err
}

func load(ctx context.Context, tx pgx.Tx, deviceID string, now time.Time) (Snapshot, error) {
	var snap Snapshot
	// Devices in maintenance are expected to misbehave.
	const scope = `($1 = '' OR d.id = NULLIF($1, '')::uuid) AND (d.maintenance_until IS NULL OR d.maintenance_until <= $2)`
	hour := int(now.UTC().Weekday())*24 + now.UTC().Hour()
	rows, err := tx.Query(ctx, `
		SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.host, d.status, d.status_reason, d.sys_location,
		       COALESCE(d.collector_site, ''), COALESCE(d.parent_id::text, ''), d.cpu_percent, d.ping_loss_avg,
		       COALESCE((SELECT sum(h.mean) FROM ports p JOIN port_baseline_hours h ON h.port_id = p.id AND h.hour_of_week = $3 AND h.samples >= 24 WHERE p.device_id = d.id AND NOT p.ignored), 0),
		       COALESCE((SELECT sum(greatest(p.in_bps, p.out_bps)) FROM ports p JOIN port_baseline_hours h ON h.port_id = p.id AND h.hour_of_week = $3 AND h.samples >= 24 WHERE p.device_id = d.id AND NOT p.ignored), 0)
		FROM devices d WHERE `+scope+` ORDER BY d.id`, deviceID, now, hour)
	if err != nil {
		return snap, fmt.Errorf("read devices: %w", err)
	}
	snap.Devices, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (deviceData, error) {
		var d deviceData
		err := r.Scan(&d.ID, &d.Name, &d.Host, &d.Status, &d.Reason, &d.Location, &d.Site, &d.Parent, &d.CPU, &d.PingLoss, &d.Expected, &d.Current)
		return d, err
	})
	if err != nil {
		return snap, fmt.Errorf("read devices: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT p.device_id::text, p.name, p.alias, p.admin_up, p.oper_up, p.speed_bps, p.in_bps, p.out_bps, COALESCE(p.in_pps, 0), COALESCE(p.out_pps, 0),
		       COALESCE(p.in_errors_rate, 0), COALESCE(p.out_errors_rate, 0), COALESCE(p.in_discards_rate, 0), COALESCE(p.out_discards_rate, 0),
		       COALESCE(p.in_ucast_rate, 0), COALESCE(p.in_mcast_rate, 0), COALESCE(p.in_bcast_rate, 0)
		FROM ports p JOIN devices d ON d.id = p.device_id WHERE NOT p.ignored AND `+scope, deviceID, now)
	if err != nil {
		return snap, fmt.Errorf("read ports: %w", err)
	}
	snap.Ports, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (portData, error) {
		var p portData
		err := r.Scan(&p.DeviceID, &p.Name, &p.Alias, &p.AdminUp, &p.OperUp, &p.Speed, &p.In, &p.Out, &p.InPps, &p.OutPps, &p.InErrors, &p.OutErrors, &p.InDiscard, &p.OutDiscard, &p.InUcast, &p.InMcast, &p.InBcast)
		return p, err
	})
	if err != nil {
		return snap, fmt.Errorf("read ports: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT e.device_id::text, e.message, e.at FROM device_events e JOIN devices d ON d.id = e.device_id
		WHERE e.at > $3 AND (e.message LIKE 'Port %' OR e.message LIKE 'Device %' OR e.message LIKE 'SNMP %') AND `+scope, deviceID, now, now.Add(-eventHistory))
	if err != nil {
		return snap, fmt.Errorf("read events: %w", err)
	}
	snap.Events, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (eventData, error) {
		var e eventData
		err := r.Scan(&e.DeviceID, &e.Message, &e.At)
		return e, err
	})
	if err != nil {
		return snap, fmt.Errorf("read events: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT e.device_id::text, CASE WHEN e.kind = 'sensor' AND e.unit = 'dBm' AND (e.name ILIKE '%receive%' OR e.name ILIKE '%rx%') THEN 'optical' ELSE e.kind END,
		       e.name, COALESCE(e.state, ''), COALESCE(e.state_text, ''), COALESCE(e.attrs->>'port', ''), COALESCE(e.attrs->>'admin', ''), COALESCE(e.attrs->>'remote_as', ''), e.value, e.baseline_value
		FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE NOT e.ignored AND (e.kind = 'bgp_peer' OR (e.kind = 'sensor' AND e.unit = 'dBm') OR (e.kind IN ('status', 'sensor', 'power') AND e.state = 'critical') OR (e.kind IN ('routing', 'bgp_prefixes', 'sessions') AND e.state IN ('warning', 'critical'))) AND `+scope, deviceID, now)
	if err != nil {
		return snap, fmt.Errorf("read entities: %w", err)
	}
	snap.Entities, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (entityData, error) {
		var e entityData
		err := r.Scan(&e.DeviceID, &e.Kind, &e.Name, &e.State, &e.StateText, &e.Port, &e.Admin, &e.RemoteAS, &e.Value, &e.Baseline)
		return e, err
	})
	if err != nil {
		return snap, fmt.Errorf("read entities: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT a.device_id::text, r.name, a.entity_key, (array_agg(a.message ORDER BY a.started_at DESC))[1], count(*)
		FROM alerts a JOIN alert_rules r ON r.id = a.rule_id JOIN devices d ON d.id = a.device_id
		WHERE a.started_at > $3 AND `+scope+` GROUP BY 1, 2, 3 HAVING count(*) >= $4`, deviceID, now, now.Add(-2*time.Hour), alertFlapCount)
	if err != nil {
		return snap, fmt.Errorf("read alerts: %w", err)
	}
	snap.AlertFlaps, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (alertFlap, error) {
		var f alertFlap
		err := r.Scan(&f.DeviceID, &f.Rule, &f.Entity, &f.Message, &f.Count)
		return f, err
	})
	if err != nil {
		return snap, fmt.Errorf("read alerts: %w", err)
	}
	if snap.Loops, err = loadLoops(ctx, tx, scope, deviceID, now); err != nil {
		return snap, err
	}
	// A stolen address belongs to another device than the ARP table showing it, so only a look at the
	// whole network can tell.
	if deviceID == "" {
		if snap.Stolen, snap.ARPFlaps, err = loadARPWatch(ctx, tx, scope, deviceID, now); err != nil {
			return snap, err
		}
	}
	rows, err = tx.Query(ctx, `
		SELECT m.device_id::text, m.message, m.at FROM syslog_messages m JOIN devices d ON d.id = m.device_id
		WHERE m.at > $3 AND m.at <= $2::timestamptz + interval '2 minutes' AND m.message ~* $4 AND `+scope+` ORDER BY m.at DESC LIMIT $5`, deviceID, now, now.Add(-flapLogWindow), logPrefilter, maxLogRows)
	if err != nil {
		return snap, fmt.Errorf("read syslog: %w", err)
	}
	if snap.Logs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (logLine, error) {
		var l logLine
		return l, r.Scan(&l.DeviceID, &l.Message, &l.At)
	}); err != nil {
		return snap, fmt.Errorf("read syslog: %w", err)
	}
	slices.Reverse(snap.Logs) // the newest are read, so a flood can't hide them, then put back in order
	if deviceID != "" {
		return snap, nil
	}
	rows, err = tx.Query(ctx, `
		SELECT t.id::text, t.name, t.host, t.state, t.diagnosis, t.final_loss, COALESCE(x.id::text, ''), COALESCE(x.label, ''), COALESCE(x.status, ''), COALESCE(x.maintenance, false)
		FROM trace_targets t LEFT JOIN LATERAL (
			SELECT d.id, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) AS label, d.status, d.maintenance_until > $1 AS maintenance
			FROM trace_hops h JOIN devices d ON d.id = device_with_address(h.ip) WHERE h.target_id = t.id ORDER BY h.hop DESC LIMIT 1) x ON true
		WHERE t.enabled AND t.state IN ('loss', 'latency', 'unreachable', 'loop') ORDER BY t.name`, now)
	if err != nil {
		return snap, fmt.Errorf("read paths: %w", err)
	}
	snap.Paths, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (pathState, error) {
		var p pathState
		err := r.Scan(&p.ID, &p.Name, &p.Host, &p.State, &p.Diagnosis, &p.Loss, &p.ExitID, &p.ExitName, &p.ExitStatus, &p.ExitMaintenance)
		return p, err
	})
	if err != nil {
		return snap, fmt.Errorf("read paths: %w", err)
	}
	// A plan's point-to-point links are full by design, so only real networks count.
	rows, err = tx.Query(ctx, `
		SELECT n.cidr::text, n.description, used.n, (2 ^ (32 - masklen(n.cidr)))::int - 2, n.threshold
		FROM ipam_subnets n, LATERAL (SELECT count(DISTINCT a.address)::int AS n FROM ipam_addresses a JOIN ipam_subnets o ON o.id = a.subnet_id WHERE a.address <<= n.cidr AND o.vrf_id IS NOT DISTINCT FROM n.vrf_id) used
		WHERE family(n.cidr) = 4 AND masklen(n.cidr) BETWEEN 16 AND 28 AND n.threshold > 0 AND used.n * 100 >= n.threshold * ((2 ^ (32 - masklen(n.cidr)))::int - 2)
		ORDER BY n.cidr`)
	if err != nil {
		return snap, fmt.Errorf("read subnets: %w", err)
	}
	snap.FullSubnets, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (fullSubnet, error) {
		var n fullSubnet
		err := r.Scan(&n.CIDR, &n.Description, &n.Used, &n.Capacity, &n.Warn)
		return n, err
	})
	if err != nil {
		return snap, fmt.Errorf("read subnets: %w", err)
	}
	rows, err = tx.Query(ctx, `
		SELECT e.attrs->>'address', array_agg(DISTINCT (e.attrs->>'mac') || ' on ' || COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host))
		FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE e.kind = 'arp' AND d.status = 'up' AND COALESCE(e.attrs->>'mac', '') <> '' AND COALESCE(e.attrs->>'type', '') <> 'invalid' AND NOT e.ignored
		GROUP BY 1
		-- Two devices must disagree, and one must have actually resolved it. A device's own interfaces are
		-- listed as static, so the same address configured on two routers says nothing by itself, and neither
		-- does one router's internal links.
		HAVING count(DISTINCT e.attrs->>'mac') > 1 AND count(DISTINCT e.device_id) > 1 AND bool_or(e.attrs->>'type' = 'dynamic')
		ORDER BY 1 LIMIT 50`)
	if err != nil {
		return snap, fmt.Errorf("read conflicts: %w", err)
	}
	snap.Conflicts, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (addressConflict, error) {
		var c addressConflict
		err := r.Scan(&c.Address, &c.Seen)
		return c, err
	})
	if err != nil {
		return snap, fmt.Errorf("read conflicts: %w", err)
	}
	return snap, nil
}

func eventSeverity(severity string) string {
	if severity == "warning" || severity == "serious" || severity == "critical" {
		return severity
	}
	return "warning"
}

func logProblem(ctx context.Context, tx pgx.Tx, tenantID, deviceID, severity, message string) error {
	if deviceID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, $3, $4)`, tenantID, deviceID, severity, message)
	return err
}

func reconcile(ctx context.Context, tx pgx.Tx, tenantID, deviceID string, findings []Finding, now time.Time) (ScanResult, error) {
	var result ScanResult
	type live struct {
		id, state, device, title string
		firstSeen, lastSeen      time.Time
	}
	rows, err := tx.Query(ctx, `SELECT key, id::text, state, COALESCE(device_id::text, ''), title, first_seen, last_seen FROM problems
		WHERE state <> 'resolved' AND ($1 = '' OR device_id = NULLIF($1, '')::uuid AND key NOT LIKE 'path:%')`, deviceID)
	// Paths are judged only when the whole network is scanned, so a scan of the device a path
	// leaves through mustn't take its problem for gone.
	if err != nil {
		return result, err
	}
	existing := map[string]live{}
	for rows.Next() {
		var key string
		var l live
		if err := rows.Scan(&key, &l.id, &l.state, &l.device, &l.title, &l.firstSeen, &l.lastSeen); err != nil {
			rows.Close()
			return result, err
		}
		existing[key] = l
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result, err
	}
	for _, f := range findings {
		evidence, err := json.Marshal(trimEvidence(f.Evidence))
		if err != nil {
			return result, err
		}
		l, known := existing[f.Key]
		delete(existing, f.Key)
		if known {
			state := l.state
			if state == "watching" && now.Sub(l.firstSeen) >= f.Hold {
				state = "open"
				result.Opened++
				if err := logProblem(ctx, tx, tenantID, l.device, eventSeverity(f.Severity), "Problem found: "+f.Title); err != nil {
					return result, err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE problems SET state = $2, severity = $3, title = $4, cause = $5, advice = $6, evidence = $7, last_seen = $8,
				opened_at = CASE WHEN $2 = 'open' THEN COALESCE(opened_at, $8) END WHERE id = $1`, l.id, state, f.Severity, f.Title, f.Cause, f.Advice, evidence, now); err != nil {
				return result, err
			}
		} else {
			// Back again soon after clearing: the same problem, still needing attention.
			var reopened string
			var wasClosed bool
			err := tx.QueryRow(ctx, `UPDATE problems p SET state = 'open', resolved_at = NULL, last_seen = $3, occurrences = p.occurrences + 1, severity = $4, title = $5, cause = $6, advice = $7, evidence = $8,
					acked_by = '', acked_at = NULL, closed_by = '', closed_at = NULL
				FROM (SELECT id, closed_at FROM problems WHERE key = $1 AND tenant_id = $2 AND state = 'resolved' AND resolved_at > $9 ORDER BY resolved_at DESC LIMIT 1) old
				WHERE p.id = old.id RETURNING p.id::text, old.closed_at IS NOT NULL`,
				f.Key, tenantID, now, f.Severity, f.Title, f.Cause, f.Advice, evidence, now.Add(-reopenWithin)).Scan(&reopened, &wasClosed)
			switch {
			case err == nil:
				result.Opened++
				message := "Problem returned: "
				if wasClosed {
					message = "Problem closed but still there, opened again: "
				}
				if err := logProblem(ctx, tx, tenantID, f.DeviceID, eventSeverity(f.Severity), message+f.Title); err != nil {
					return result, err
				}
			case errors.Is(err, pgx.ErrNoRows):
				state := "watching"
				var opened *time.Time
				if f.Hold == 0 {
					state, opened = "open", &now
					result.Opened++
					if err := logProblem(ctx, tx, tenantID, f.DeviceID, eventSeverity(f.Severity), "Problem found: "+f.Title); err != nil {
						return result, err
					}
				}
				device := &f.DeviceID
				if f.DeviceID == "" {
					device = nil
				}
				if _, err := tx.Exec(ctx, `INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, cause, advice, evidence, first_seen, last_seen, opened_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11, $12)`, tenantID, device, f.Key, f.Kind, f.Severity, state, f.Title, f.Cause, f.Advice, evidence, now, opened); err != nil {
					return result, err
				}
			default:
				return result, err
			}
		}
	}
	// What wasn't found this time. A brief spike goes without trace; an open problem waits a while.
	for _, l := range existing {
		switch {
		case l.state == "watching":
			if _, err := tx.Exec(ctx, `DELETE FROM problems WHERE id = $1`, l.id); err != nil {
				return result, err
			}
		case now.Sub(l.lastSeen) >= clearAfter:
			if _, err := tx.Exec(ctx, `UPDATE problems SET state = 'resolved', resolved_at = $2 WHERE id = $1`, l.id, now); err != nil {
				return result, err
			}
			result.Resolved++
			if err := logProblem(ctx, tx, tenantID, l.device, "good", "Problem cleared: "+l.title); err != nil {
				return result, err
			}
		}
	}
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'open'), count(*) FILTER (WHERE state = 'watching') FROM problems
		WHERE state <> 'resolved' AND ($1 = '' OR device_id = NULLIF($1, '')::uuid)`, deviceID).Scan(&result.Open, &result.Watching)
	return result, err
}

// List returns problems, worst first when open and newest first when resolved. deviceID may be empty.
// from and to narrow resolved problems to when they cleared or were closed.
func (s *Store) List(ctx context.Context, tenantID, deviceID string, resolved bool, from, to *time.Time) ([]Problem, error) {
	out := []Problem{}
	condition, order := `p.state = 'open'`, `array_position(ARRAY['critical', 'serious', 'warning'], p.severity), p.opened_at DESC`
	if resolved {
		condition, order = `p.state = 'resolved'`, `p.resolved_at DESC`
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id::text, p.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''), p.kind, p.severity, p.state, p.title, p.cause, p.advice, p.evidence,
			       p.occurrences, p.opened_at, p.last_seen, p.resolved_at, p.acked_by, p.acked_at, p.closed_by, p.closed_at
			FROM problems p LEFT JOIN devices d ON d.id = p.device_id
			WHERE `+condition+` AND ($1 = '' OR p.device_id = NULLIF($1, '')::uuid)
				AND ($2::timestamptz IS NULL OR p.resolved_at >= $2) AND ($3::timestamptz IS NULL OR p.resolved_at <= $3) ORDER BY `+order+` LIMIT 200`, deviceID, from, to)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Problem, error) {
			var p Problem
			err := r.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Kind, &p.Severity, &p.State, &p.Title, &p.Cause, &p.Advice, &p.Evidence, &p.Occurrences, &p.OpenedAt, &p.LastSeen, &p.ResolvedAt, &p.AckedBy, &p.AckedAt, &p.ClosedBy, &p.ClosedAt)
			return p, err
		})
		return err
	})
	return out, err
}

// Occurrence is one earlier time the same thing was found.
type Occurrence struct {
	ID         string     `json:"id"`
	OpenedAt   *time.Time `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	// ClosedBy is who closed it by hand; empty when it cleared by itself.
	ClosedBy string `json:"closed_by"`
}

// Detail is one problem with what went before it.
type Detail struct {
	Problem
	// Earlier holds the other times the same thing was found, latest first.
	Earlier []Occurrence `json:"earlier"`
}

// Get returns one problem, open or not, with the earlier times the same thing happened.
func (s *Store) Get(ctx context.Context, tenantID, id string) (Detail, error) {
	out := Detail{Earlier: []Occurrence{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var key string
		p := &out.Problem
		err := tx.QueryRow(ctx, `
			SELECT p.id::text, p.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''), p.kind, p.severity, p.state, p.title, p.cause, p.advice, p.evidence,
			       p.occurrences, p.opened_at, p.last_seen, p.resolved_at, p.acked_by, p.acked_at, p.closed_by, p.closed_at, p.key
			FROM problems p LEFT JOIN devices d ON d.id = p.device_id WHERE p.id = $1`, id).
			Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Kind, &p.Severity, &p.State, &p.Title, &p.Cause, &p.Advice, &p.Evidence, &p.Occurrences, &p.OpenedAt, &p.LastSeen, &p.ResolvedAt, &p.AckedBy, &p.AckedAt, &p.ClosedBy, &p.ClosedAt, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// The key names what the problem is about, so the same key is the same thing happening again.
		rows, err := tx.Query(ctx, `SELECT id::text, opened_at, resolved_at, closed_by FROM problems WHERE key = $1 AND id <> $2 AND state = 'resolved' AND opened_at IS NOT NULL ORDER BY opened_at DESC LIMIT 20`, key, id)
		if err != nil {
			return err
		}
		out.Earlier, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Occurrence, error) {
			var o Occurrence
			err := r.Scan(&o.ID, &o.OpenedAt, &o.ResolvedAt, &o.ClosedBy)
			return o, err
		})
		return err
	})
	return out, err
}

// Acknowledge records that someone is dealing with a problem.
func (s *Store) Acknowledge(ctx context.Context, user auth.User, ip, id string, now time.Time) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var title string
		err := tx.QueryRow(ctx, `UPDATE problems SET acked_by = $2, acked_at = $3 WHERE id = $1 AND state = 'open' AND ($4 OR device_id IS NOT NULL) RETURNING title`, id, user.Username, now, !user.Scoped).Scan(&title)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, db.AckAlertsOfProblem, id, user.Username); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "problem.acknowledge", strings.TrimSpace(title), ip, map[string]any{"id": id})
	})
}

// Close takes a problem off the list by hand. If what caused it is still there, the next scan opens it
// again, so closing can never hide something that's still wrong.
func (s *Store) Close(ctx context.Context, user auth.User, ip, id string, now time.Time) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var title, device string
		err := tx.QueryRow(ctx, `UPDATE problems SET state = 'resolved', resolved_at = $3, closed_by = $2, closed_at = $3
			WHERE id = $1 AND state = 'open' AND ($4 OR device_id IS NOT NULL) RETURNING title, COALESCE(device_id::text, '')`, id, user.Username, now, !user.Scoped).Scan(&title, &device)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := logProblem(ctx, tx, user.TenantID, device, "good", "Problem closed by "+user.Username+": "+title); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "problem.close", strings.TrimSpace(title), ip, map[string]any{"id": id})
	})
}

// Run scans every device of every tenant each minute until ctx is cancelled.
func Run(ctx context.Context, pool *pgxpool.Pool) {
	store := NewStore(pool)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := store.scanAll(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("scan for problems", "error", err)
			}
		}
	}
}

func (s *Store) scanAll(ctx context.Context, now time.Time) error {
	_, err := db.WithLock(ctx, s.pool, workerLock, func() error { return s.scanAllLocked(ctx, now) })
	return err
}

// scanAllLocked is scanAll's work, run while this server holds the lock.
func (s *Store) scanAllLocked(ctx context.Context, now time.Time) error {
	var err error
	var tenants []string
	err = db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id::text FROM tenants t WHERE t.suspended_at IS NULL AND EXISTS (SELECT 1 FROM devices d WHERE d.tenant_id = t.id)`)
		if err != nil {
			return err
		}
		tenants, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	// One tenant failing mustn't stop the others being checked.
	var failed error
	for _, tenant := range tenants {
		if _, err := s.Scan(ctx, tenant, "", now); err != nil {
			failed = errors.Join(failed, fmt.Errorf("tenant %s: %w", tenant, err))
		}
	}
	return failed
}

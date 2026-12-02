package problem

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// loadLoops reads the signs of loops for the devices in scope. scope is the same device filter the
// rest of load uses, with $1 the device and $2 now.
func loadLoops(ctx context.Context, tx pgx.Tx, scope, deviceID string, now time.Time) (LoopData, error) {
	var data LoopData
	rows, err := tx.Query(ctx, `
		SELECT e.device_id::text, e.name, e.value FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE NOT e.ignored AND e.value IS NOT NULL AND e.last_seen > $3
		  AND ((e.kind = 'netstat' AND e.name IN ('IP header errors', 'IP packets in', 'ICMP time exceeded sent')) OR (e.kind = 'stp' AND e.key = 'stp-topology'))
		  AND `+scope, deviceID, now, now.Add(-loopWindow))
	if err != nil {
		return data, fmt.Errorf("read loop counters: %w", err)
	}
	if data.Counters, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (loopCounter, error) {
		var c loopCounter
		return c, r.Scan(&c.DeviceID, &c.Name, &c.Value)
	}); err != nil {
		return data, fmt.Errorf("read loop counters: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT e.device_id::text, e.attrs->>'moved_from', e.attrs->>'port', count(*)::int
		FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE e.kind = 'fdb' AND e.attrs ? 'moved_at' AND COALESCE(e.attrs->>'moved_from', '') <> '' AND COALESCE(e.attrs->>'port', '') <> '' AND (e.attrs->>'moved_at')::timestamptz > $3 AND `+scope+`
		GROUP BY 1, 2, 3 ORDER BY 4 DESC`, deviceID, now, now.Add(-macMoveWindow))
	if err != nil {
		return data, fmt.Errorf("read MAC moves: %w", err)
	}
	if data.MACMoves, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (macMove, error) {
		var m macMove
		return m, r.Scan(&m.DeviceID, &m.From, &m.To, &m.MACs)
	}); err != nil {
		return data, fmt.Errorf("read MAC moves: %w", err)
	}

	// A neighbour whose chassis is one of the device's own MAC addresses is the device itself.
	rows, err = tx.Query(ctx, `
		SELECT e.device_id::text, COALESCE(e.attrs->>'local_port', ''), COALESCE(NULLIF(e.attrs->>'remote_port_description', ''), e.attrs->>'remote_port', '')
		FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE e.kind = 'neighbour' AND NOT e.ignored AND COALESCE(e.attrs->>'remote_chassis', '') <> ''
		  AND EXISTS (SELECT 1 FROM ports p WHERE p.device_id = e.device_id AND p.mac <> '' AND lower(p.mac) = lower(e.attrs->>'remote_chassis'))
		  AND `+scope, deviceID, now)
	if err != nil {
		return data, fmt.Errorf("read neighbours: %w", err)
	}
	if data.SelfLinks, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (selfLink, error) {
		var l selfLink
		return l, r.Scan(&l.DeviceID, &l.LocalPort, &l.RemotePort)
	}); err != nil {
		return data, fmt.Errorf("read neighbours: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT m.device_id::text,
		       count(*) FILTER (WHERE m.message ~* $4)::int, count(*) FILTER (WHERE m.message ~* $5)::int, count(*) FILTER (WHERE m.message ~* $6)::int,
		       COALESCE((array_agg(left(m.message, 200) ORDER BY m.at DESC) FILTER (WHERE m.message ~* $4))[1:3], '{}')
		FROM syslog_messages m JOIN devices d ON d.id = m.device_id
		WHERE m.at > $3 AND m.at <= $2::timestamptz + interval '2 minutes' AND (m.message ~* $4 OR m.message ~* $5 OR m.message ~* $6) AND `+scope+`
		GROUP BY 1`, deviceID, now, now.Add(-loopWindow), loopLogPattern, guardLogPattern, topologyLogPattern)
	if err != nil {
		return data, fmt.Errorf("read loop messages: %w", err)
	}
	if data.Logs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (loopLog, error) {
		var l loopLog
		return l, r.Scan(&l.DeviceID, &l.Loop, &l.Guard, &l.Topology, &l.Examples)
	}); err != nil {
		return data, fmt.Errorf("read loop messages: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT t.device_id::text, count(*)::int FROM snmp_traps t JOIN devices d ON d.id = t.device_id
		WHERE t.at > $3 AND t.trap_oid = ANY($4) AND `+scope+` GROUP BY 1`, deviceID, now, now.Add(-loopWindow), stpTrapOIDs)
	if err != nil {
		return data, fmt.Errorf("read STP traps: %w", err)
	}
	if data.STPTraps, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (deviceCount, error) {
		var c deviceCount
		return c, r.Scan(&c.DeviceID, &c.Count)
	}); err != nil {
		return data, fmt.Errorf("read STP traps: %w", err)
	}
	return data, nil
}

package device

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// LinkOutage is one spell of a described port being down, from its "Described port down" alert.
type LinkOutage struct {
	PortID     string
	DeviceID   string
	DeviceName string
	PortName   string
	Alias      string
	Start      time.Time
	End        time.Time // now, for one still going on
}

// LinkOutages lists the spells of described ports being down that overlap from to to. A port that's
// since gone keeps the name its alert gave it.
func (s *Store) LinkOutages(ctx context.Context, tenantID string, from, to time.Time) ([]LinkOutage, error) {
	out := []LinkOutage{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT a.entity_key, d.id::text, `+deviceNameSQL+`, COALESCE(p.name, ''), COALESCE(p.alias, ''), a.message, a.started_at, COALESCE(a.resolved_at, now())
			FROM alerts a
			JOIN alert_rules r ON r.id = a.rule_id AND r.kind = 'port_down'
			JOIN devices d ON d.id = a.device_id
			LEFT JOIN ports p ON p.id::text = a.entity_key
			WHERE a.state <> 'pending' AND a.started_at < $2 AND COALESCE(a.resolved_at, now()) > $1
			ORDER BY a.started_at`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o LinkOutage
			var message string
			if err := rows.Scan(&o.PortID, &o.DeviceID, &o.DeviceName, &o.PortName, &o.Alias, &message, &o.Start, &o.End); err != nil {
				return err
			}
			if o.PortName == "" {
				o.PortName = message
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, err
}

const deviceNameSQL = `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`

// DescribedPortCount is how many ports have a description, and so raise "Described port down".
func (s *Store) DescribedPortCount(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM ports WHERE alias <> '' AND NOT ignored`).Scan(&n)
	})
	return n, err
}

package device

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// SubscriberPort is one subscriber's session, as the interface a concentrator makes for it.
type SubscriberPort struct {
	PortID string     `json:"port_id"`
	Name   string     `json:"name"`
	InBps  float64    `json:"in_bps"`
	OutBps float64    `json:"out_bps"`
	Since  *time.Time `json:"since"`
}

// Concentrator is a device that terminates subscriber sessions or hands out DHCP leases.
type Concentrator struct {
	DeviceID        string           `json:"device_id"`
	DeviceName      string           `json:"device_name"`
	Status          string           `json:"status"`
	SessionsID      string           `json:"sessions_id"`
	Sessions        *float64         `json:"sessions"`
	Usual           *float64         `json:"usual"`
	State           string           `json:"state"`
	StateText       string           `json:"state_text"`
	LeasesID        string           `json:"leases_id"`
	Leases          *float64         `json:"leases"`
	StartedLastHour int              `json:"started_last_hour"`
	EndedLastHour   int              `json:"ended_last_hour"`
	InBps           float64          `json:"in_bps"`
	OutBps          float64          `json:"out_bps"`
	Busiest         []SubscriberPort `json:"busiest"`
}

// Subscribers lists each concentrator with its sessions now and lately, and its busiest subscribers.
func (s *Store) Subscribers(ctx context.Context, tenantID string, now time.Time) ([]Concentrator, error) {
	out := []Concentrator{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.status,
			       COALESCE(se.id::text, ''), se.value, se.attrs->>'usual', COALESCE(se.state, ''), COALESCE(se.state_text, ''),
			       COALESCE(le.id::text, ''), le.value,
			       (SELECT count(*) FROM device_events v WHERE v.device_id = d.id AND v.at > $1 AND v.message LIKE 'Port % session started')::int,
			       (SELECT count(*) FROM device_events v WHERE v.device_id = d.id AND v.at > $1 AND v.message LIKE 'Port % session ended')::int,
			       COALESCE((SELECT sum(p.in_bps) FROM ports p WHERE p.device_id = d.id AND p.if_type = 23), 0),
			       COALESCE((SELECT sum(p.out_bps) FROM ports p WHERE p.device_id = d.id AND p.if_type = 23), 0)
			FROM devices d
			LEFT JOIN entities se ON se.device_id = d.id AND se.kind = 'sessions' AND se.key = 'ppp-sessions'
			LEFT JOIN entities le ON le.device_id = d.id AND le.kind = 'sessions' AND le.name = 'DHCP leases'
			WHERE se.id IS NOT NULL OR le.id IS NOT NULL
			ORDER BY se.value DESC NULLS LAST, 2`, now.Add(-time.Hour))
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Concentrator, error) {
			var c Concentrator
			var usual *string
			err := r.Scan(&c.DeviceID, &c.DeviceName, &c.Status, &c.SessionsID, &c.Sessions, &usual, &c.State, &c.StateText, &c.LeasesID, &c.Leases,
				&c.StartedLastHour, &c.EndedLastHour, &c.InBps, &c.OutBps)
			if usual != nil {
				if v, perr := strconv.ParseFloat(*usual, 64); perr == nil {
					c.Usual = &v
				}
			}
			return c, err
		})
		if err != nil {
			return err
		}
		for i := range list {
			rows, err := tx.Query(ctx, `
				SELECT id::text, name, in_bps, out_bps, last_change_at FROM ports
				WHERE device_id = $1 AND if_type = 23 AND oper_up ORDER BY in_bps + out_bps DESC, name LIMIT 10`, list[i].DeviceID)
			if err != nil {
				return err
			}
			if list[i].Busiest, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (SubscriberPort, error) {
				var p SubscriberPort
				return p, r.Scan(&p.PortID, &p.Name, &p.InBps, &p.OutBps, &p.Since)
			}); err != nil {
				return err
			}
			if list[i].Busiest == nil {
				list[i].Busiest = []SubscriberPort{}
			}
		}
		out = list
		return nil
	})
	return out, err
}

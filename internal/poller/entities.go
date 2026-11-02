package poller

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/profile"
)

// maxEntitySeries is a guard against one device flooding the metric store, as a huge table of
// fast-changing rows could. Beyond it, values still show in the UI but aren't kept as history.
const maxEntitySeries = 2000

// inventoryKinds report additions and removals, because hardware changing is worth knowing.
var inventoryKinds = map[string]bool{"inventory": true}

func (p *Poller) dueSpecs(deviceID string, specs []profile.Spec, now time.Time) []profile.Spec {
	p.mu.Lock()
	defer p.mu.Unlock()
	runs := p.lastRun[deviceID]
	if runs == nil {
		runs = map[string]time.Time{}
		p.lastRun[deviceID] = runs
	}
	var due []profile.Spec
	for _, s := range specs {
		if last, ok := runs[s.ID]; !ok || now.Sub(last) >= s.IntervalDuration() {
			runs[s.ID] = now
			due = append(due, s)
		}
	}
	return due
}

// collectEntities runs the profile specs that are due. A failed table doesn't stop the others
// and leaves its old rows in place, because one bad table shouldn't erase what's known.
func (p *Poller) collectEntities(ctx context.Context, client profile.Walker, job Job, data DeviceData) {
	if p.lib == nil {
		return
	}
	chosen := p.lib.Identify(data.SysObjectID, data.SysDescr)
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET sys_object_id_seen = $2, profile_id = $3, vendor = $4, device_type = $5 WHERE id = $1`,
			job.ID, data.SysObjectID, chosen.ID, chosen.Vendor, chosen.Type)
		return err
	})
	if err != nil {
		slog.Error("record device profile", "device", job.ID, "error", err)
	}
	now := time.Now()
	portNames := make(map[int]string, len(data.Ports))
	for _, port := range data.Ports {
		portNames[port.Index] = port.Name
	}
	var samples []metrics.Sample
	for _, spec := range p.dueSpecs(job.ID, p.lib.Effective(chosen), now) {
		if ctx.Err() != nil {
			return
		}
		rows, err := profile.Run(client, spec, portNames)
		if err != nil {
			slog.Debug("collect spec", "device", job.ID, "spec", spec.ID, "error", err)
			continue
		}
		ids, err := p.storeEntities(ctx, job, spec, rows)
		if err != nil {
			slog.Error("store entities", "device", job.ID, "spec", spec.ID, "error", err)
			continue
		}
		for _, row := range rows {
			if row.Value == nil || len(samples) >= maxEntitySeries {
				continue
			}
			samples = append(samples, metrics.Sample{
				Name:   "nocone_entity_value",
				Labels: map[string]string{"tenant": job.TenantID, "device": job.ID, "entity": ids[row.Key]},
				Value:  *row.Value, At: now,
			})
		}
	}
	if err := p.writer.Write(ctx, samples); err != nil {
		slog.Error("write entity metrics", "device", job.ID, "error", err)
	}
}

func (p *Poller) storeEntities(ctx context.Context, job Job, spec profile.Spec, rows []profile.Entity) (map[string]string, error) {
	ids := make(map[string]string, len(rows))
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		type known struct{ name, state string }
		existing := map[string]known{}
		prefix := spec.ID + ":"
		list, err := tx.Query(ctx, `SELECT key, name, state FROM entities WHERE device_id = $1 AND (key = $2 OR key LIKE $3)`, job.ID, spec.ID, prefix+"%")
		if err != nil {
			return err
		}
		for list.Next() {
			var key string
			var k known
			if err := list.Scan(&key, &k.name, &k.state); err != nil {
				list.Close()
				return err
			}
			existing[key] = k
		}
		list.Close()
		if err := list.Err(); err != nil {
			return err
		}

		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, row.Key)
			attrs, err := json.Marshal(row.Attrs)
			if err != nil {
				return err
			}
			var id string
			err = tx.QueryRow(ctx, `
				INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, state, state_text, attrs)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
				ON CONFLICT (device_id, kind, key) DO UPDATE SET name = $5, value = $6, unit = $7, state = $8, state_text = $9, attrs = $10, last_seen = now()
				RETURNING id::text`,
				job.TenantID, job.ID, row.Kind, row.Key, cleanText(row.Name), row.Value, row.Unit, row.State, cleanText(row.StateText), attrs).Scan(&id)
			if err != nil {
				return fmt.Errorf("upsert %s: %w", row.Key, err)
			}
			ids[row.Key] = id
			old, seen := existing[row.Key]
			switch {
			case !seen && inventoryKinds[row.Kind] && len(existing) > 0:
				if err := addEvent(ctx, tx, job, "warning", "New hardware found: "+cleanText(row.Name)); err != nil {
					return err
				}
			case seen && old.state != row.State && row.State != "":
				if err := addEvent(ctx, tx, job, severityFor(row.State), cleanText(row.Name)+" is now "+strings.ToLower(cleanText(row.StateText))); err != nil {
					return err
				}
			}
		}
		for key, old := range existing {
			found := false
			for _, k := range keys {
				if k == key {
					found = true
					break
				}
			}
			if found {
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND key = $2`, job.ID, key); err != nil {
				return err
			}
			if inventoryKinds[spec.Kind] {
				if err := addEvent(ctx, tx, job, "warning", "Hardware removed: "+old.name); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return ids, err
}

func severityFor(state string) string {
	switch state {
	case "critical":
		return "critical"
	case "warning":
		return "warning"
	}
	return "good"
}

// cleanText removes NUL bytes, which PostgreSQL text can't hold and some agents send.
func cleanText(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

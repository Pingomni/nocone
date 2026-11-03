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

// storeSpecs saves what a poll's profile specs collected. One table failing to save leaves the others.
func (p *Poller) storeSpecs(ctx context.Context, job Job, result Result) {
	if result.ProfileID == "" {
		return
	}
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET sys_object_id_seen = $2, profile_id = $3, vendor = $4, device_type = $5 WHERE id = $1`,
			job.ID, result.Data.SysObjectID, result.ProfileID, result.Vendor, result.Type)
		return err
	})
	if err != nil {
		slog.Error("record device profile", "device", job.ID, "error", err)
	}
	var samples []metrics.Sample
	for _, spec := range result.Specs {
		if ctx.Err() != nil {
			return
		}
		ids, err := p.storeEntities(ctx, job, profile.Spec{ID: spec.SpecID, Kind: spec.Kind}, spec.Rows, result.At)
		if err != nil {
			slog.Error("store entities", "device", job.ID, "spec", spec.SpecID, "error", err)
			continue
		}
		if spec.Kind == "fdb" {
			samples = append(samples, p.fdbCounts(ctx, job, spec.Rows, result.At)...)
		}
		for _, row := range spec.Rows {
			if row.Value == nil || len(samples) >= maxEntitySeries {
				continue
			}
			samples = append(samples, metrics.Sample{
				Name:   "nocone_entity_value",
				Labels: map[string]string{"tenant": job.TenantID, "device": job.ID, "entity": ids[row.Key]},
				Value:  *row.Value, At: result.At,
			})
		}
	}
	if err := p.writer.Write(ctx, samples); err != nil {
		slog.Error("write entity metrics", "device", job.ID, "error", err)
	}
}

// counterRate turns two readings of a running total into a change per second. It gives nothing for
// a first reading, or when a counter went backwards, because it wrapped or the device restarted.
func counterRate(oldRaw *float64, oldAt *time.Time, raw float64, at time.Time) *float64 {
	if oldRaw == nil || oldAt == nil || raw < *oldRaw {
		return nil
	}
	elapsed := at.Sub(*oldAt).Seconds()
	if elapsed <= 0 {
		return nil
	}
	rate := (raw - *oldRaw) / elapsed
	return &rate
}

func (p *Poller) storeEntities(ctx context.Context, job Job, spec profile.Spec, rows []profile.Entity, at time.Time) (map[string]string, error) {
	ids := make(map[string]string, len(rows))
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		type known struct {
			name, state string
			mac         string
			counter     *float64
			counterAt   *time.Time
		}
		existing := map[string]known{}
		prefix := spec.ID + ":"
		list, err := tx.Query(ctx, `SELECT key, name, state, counter_raw, counter_at, COALESCE(attrs->>'mac', '') FROM entities WHERE device_id = $1 AND (key = $2 OR key LIKE $3)`, job.ID, spec.ID, prefix+"%")
		if err != nil {
			return err
		}
		for list.Next() {
			var key string
			var k known
			if err := list.Scan(&key, &k.name, &k.state, &k.counter, &k.counterAt, &k.mac); err != nil {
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
		for i := range rows {
			row := &rows[i]
			keys = append(keys, row.Key)
			var counterRaw *float64
			var counterAt *time.Time
			if row.Counter && row.Value != nil {
				raw := *row.Value
				counterRaw, counterAt = &raw, &at
				before := existing[row.Key]
				row.Value = counterRate(before.counter, before.counterAt, raw, at)
			}
			attrs, err := json.Marshal(row.Attrs)
			if err != nil {
				return err
			}
			var id string
			err = tx.QueryRow(ctx, `
				INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, state, state_text, attrs, counter_raw, counter_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
				ON CONFLICT (device_id, kind, key) DO UPDATE SET name = $5, value = $6, unit = $7, state = $8, state_text = $9, attrs = $10, counter_raw = $11, counter_at = $12, last_seen = now()
				RETURNING id::text`,
				job.TenantID, job.ID, row.Kind, row.Key, cleanText(row.Name), row.Value, row.Unit, row.State, cleanText(row.StateText), attrs, counterRaw, counterAt).Scan(&id)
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
			case seen && row.Kind == "arp" && old.mac != "" && row.Attrs["mac"] != "" && old.mac != row.Attrs["mac"]:
				// An address moving between two hardware addresses can mean a failover, or a conflict.
				message := fmt.Sprintf("MAC changed: %s: %s to %s", cleanText(row.Name), old.mac, row.Attrs["mac"])
				if err := addEvent(ctx, tx, job, "warning", message); err != nil {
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

// fdbCounts turns MAC address rows into how many each port has learned, for a graph over time.
func (p *Poller) fdbCounts(ctx context.Context, job Job, rows []profile.Entity, at time.Time) []metrics.Sample {
	counts := map[string]int{}
	for _, row := range rows {
		if name := row.Attrs["port"]; name != "" {
			counts[name]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	ids := map[string]string{}
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		list, err := tx.Query(ctx, `SELECT id::text, name FROM ports WHERE device_id = $1`, job.ID)
		if err != nil {
			return err
		}
		defer list.Close()
		for list.Next() {
			var id, name string
			if err := list.Scan(&id, &name); err != nil {
				return err
			}
			ids[name] = id
		}
		return list.Err()
	})
	if err != nil {
		slog.Error("read ports for MAC counts", "device", job.ID, "error", err)
		return nil
	}
	out := make([]metrics.Sample, 0, len(counts))
	for name, count := range counts {
		if id := ids[name]; id != "" {
			out = append(out, metrics.Sample{Name: "nocone_port_fdb_entries", Labels: map[string]string{"tenant": job.TenantID, "device": job.ID, "port": id}, Value: float64(count), At: at})
		}
	}
	return out
}

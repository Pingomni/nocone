package poller

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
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
			baseline    *float64
			custom      device.SensorLimits
			auto        bool
			ignored     bool
			event       string
			attrs       map[string]string
			lastSeen    time.Time
		}
		existing := map[string]known{}
		prefix := spec.ID + ":"
		list, err := tx.Query(ctx, `SELECT key, name, state, counter_raw, counter_at, COALESCE(attrs->>'mac', ''), baseline_value, limit_low, limit_warn_low, limit_warn_high, limit_high, limits_auto, ignored, event, attrs, last_seen FROM entities WHERE device_id = $1 AND (key = $2 OR key LIKE $3)`, job.ID, spec.ID, prefix+"%")
		if err != nil {
			return err
		}
		for list.Next() {
			var key string
			var k known
			if err := list.Scan(&key, &k.name, &k.state, &k.counter, &k.counterAt, &k.mac, &k.baseline, &k.custom.Low, &k.custom.WarnLow, &k.custom.WarnHigh, &k.custom.High, &k.auto, &k.ignored, &k.event, &k.attrs, &k.lastSeen); err != nil {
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
		var restarted, routeEvents []string
		for i := range rows {
			row := &rows[i]
			if row.Kind == "service" {
				old, seen := existing[row.Key]
				if !keepService(*row, seen) {
					continue
				}
				if seen && serviceRestarted(old.attrs, row.Attrs, row.State) {
					row.Attrs["restarted_at"] = at.UTC().Format(time.RFC3339)
					restarted = append(restarted, cleanText(row.Name))
				} else if was := old.attrs["restarted_at"]; was != "" {
					row.Attrs["restarted_at"] = was // the restart alert waits a while before clearing
				}
			}
			if row.Kind == "fdb" {
				noteMACMove(existing[row.Key].attrs, row.Attrs, at)
			}
			if message := noteRoutes(existing[row.Key].attrs, row, at); message != "" {
				routeEvents = append(routeEvents, message)
			}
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
				INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, state, state_text, attrs, counter_raw, counter_at, baseline_value)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $6)
				ON CONFLICT (device_id, kind, key) DO UPDATE SET baseline_value = COALESCE(NULLIF(entities.baseline_value, 0), $6), name = $5, value = $6, unit = $7, state = $8, state_text = $9, attrs = $10, counter_raw = $11, counter_at = $12, last_seen = now()
				RETURNING id::text`,
				job.TenantID, job.ID, row.Kind, row.Key, cleanText(row.Name), row.Value, row.Unit, row.State, cleanText(row.StateText), attrs, counterRaw, counterAt).Scan(&id)
			if err != nil {
				return fmt.Errorf("upsert %s: %w", row.Key, err)
			}
			ids[row.Key] = id
			old, seen := existing[row.Key]
			if row.Kind == "sensor" {
				if err := recordSensorEvent(ctx, tx, job, id, *row, old.baseline, old.custom, !seen || old.auto, old.ignored, old.event, at); err != nil {
					return err
				}
			}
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
			case seen && old.state != row.State && row.State != "" && !routeCount(*row):
				if err := addEvent(ctx, tx, job, severityFor(row.State), cleanText(row.Name)+" is now "+strings.ToLower(cleanText(row.StateText))); err != nil {
					return err
				}
			}
		}
		for _, message := range routeEvents {
			if err := addEvent(ctx, tx, job, "warning", message); err != nil {
				return err
			}
		}
		for _, name := range restarted {
			if err := addEvent(ctx, tx, job, "warning", "Service "+name+" restarted"); err != nil {
				return err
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
			// The networks of a tunnel that went down stay, to say what is cut off.
			if old.attrs["role"] == profile.VPNNetworkRole && at.Sub(old.lastSeen) < vpnPeerForget {
				continue
			}
			// A VPN peer that is no longer listed has gone down, which is what is being watched for.
			if old.attrs["role"] == profile.VPNPeerRole {
				since, err := time.Parse(time.RFC3339, old.attrs["down_since"])
				if err != nil || at.Sub(since) < vpnPeerForget {
					attrs := map[string]string{}
					for k, v := range old.attrs {
						if k != "up_for_s" && k != "tunnels" {
							attrs[k] = v
						}
					}
					if err != nil {
						attrs["down_since"] = at.UTC().Format(time.RFC3339)
					}
					if _, err := tx.Exec(ctx, `UPDATE entities SET state = 'critical', state_text = 'Down', value = NULL, counter_raw = NULL, counter_at = NULL, attrs = $3, last_seen = now() WHERE device_id = $1 AND key = $2`, job.ID, key, attrs); err != nil {
						return err
					}
					if old.state != "critical" && !old.ignored {
						if err := addEvent(ctx, tx, job, "serious", cleanText(old.name)+" is now down"); err != nil {
							return err
						}
					}
					continue
				}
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

// vpnPeerForget is how long a VPN peer that stays down is still listed, before it is taken as removed.
const vpnPeerForget = 14 * 24 * time.Hour

const (
	// routeChangeShare and routeChangeMin are how far a route or prefix count must move from its
	// usual level to count as a change worth telling: a quarter, and at least ten.
	routeChangeShare = 0.25
	routeChangeMin   = 10.0
	// routeChangeShown is how long a change keeps its count marked, and stops it being logged twice.
	routeChangeShown = 30 * time.Minute
	// routeSettle is how much of the gap to the new count the usual level closes each reading, so that
	// a lasting change becomes the new usual within about half an hour of readings.
	routeSettle = 0.1
)

// routeCount is a count watched for sudden changes: routes, a BGP peer's prefixes, a concentrator's
// subscriber sessions, or DHCP leases.
func routeCount(row profile.Entity) bool {
	return row.Kind == "bgp_prefixes" || (row.Kind == "routing" && row.Attrs["role"] == "count") ||
		(row.Kind == "sessions" && (row.Attrs["role"] == "subscribers" || row.Name == "DHCP leases"))
}

// noteRoutes keeps a route or prefix count's usual level, and marks a reading far from it. A default
// route that goes missing is only a fault if the device had one. It returns an event to log, or "".
func noteRoutes(old map[string]string, row *profile.Entity, at time.Time) string {
	if row.Kind == "routing" && row.Attrs["role"] == "default" {
		if row.State == "ok" || old["had_default"] == "yes" {
			row.Attrs["had_default"] = "yes"
		}
		if row.State == "critical" && row.Attrs["had_default"] != "yes" {
			row.State, row.StateText = "", "None"
		}
		return ""
	}
	if !routeCount(*row) || row.Value == nil {
		return ""
	}
	value := *row.Value
	usual, err := strconv.ParseFloat(old["usual"], 64)
	if err != nil {
		usual = value
	}
	changedAt, _ := time.Parse(time.RFC3339, old["changed_at"])
	recent := !changedAt.IsZero() && at.Sub(changedAt) < routeChangeShown
	message := ""
	if gap := math.Abs(value - usual); gap >= routeChangeMin && gap >= usual*routeChangeShare && !recent {
		changedAt, recent = at, true
		row.Attrs["was"] = strconv.FormatFloat(math.Round(usual), 'f', 0, 64)
		what := row.Name
		if row.Kind == "bgp_prefixes" {
			what = "BGP prefixes from " + row.Name
		}
		verb := "rose"
		if value < usual {
			verb = "fell"
		}
		message = fmt.Sprintf("%s %s from about %.0f to %.0f", what, verb, usual, value)
	} else if recent {
		row.Attrs["was"] = old["was"]
	}
	if recent {
		row.Attrs["changed_at"] = changedAt.UTC().Format(time.RFC3339)
		was, _ := strconv.ParseFloat(row.Attrs["was"], 64)
		direction := "Up"
		if value < was {
			direction = "Down"
		}
		row.State, row.StateText = "warning", fmt.Sprintf("%s from about %.0f", direction, was)
		// A peer with no prefixes at all is a session that's down, which its own alert covers.
		if value <= was*0.5 && !(row.Kind == "bgp_prefixes" && value == 0) {
			row.State = "critical"
		}
	}
	row.Attrs["usual"] = strconv.FormatFloat(usual+routeSettle*(value-usual), 'f', 2, 64)
	return message
}

// macMoveMemory is how long a MAC address moving between ports is remembered. A switching loop makes
// many addresses jump between the ports the loop runs through.
const macMoveMemory = time.Hour

// noteMACMove marks a MAC address table row whose address is now learned on a different port than at
// the last reading, and keeps a recent mark from before.
func noteMACMove(old, now map[string]string, at time.Time) {
	if now == nil {
		return
	}
	if old["port"] != "" && now["port"] != "" && old["port"] != now["port"] {
		now["moved_at"], now["moved_from"] = at.UTC().Format(time.RFC3339), old["port"]
		return
	}
	if was, err := time.Parse(time.RFC3339, old["moved_at"]); err == nil && at.Sub(was) < macMoveMemory {
		now["moved_at"], now["moved_from"] = old["moved_at"], old["moved_from"]
	}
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

// recordSensorEvent notes when a reading moves between ok, warning and alert, and logs why.
func recordSensorEvent(ctx context.Context, tx pgx.Tx, job Job, id string, row profile.Entity, baseline *float64, custom device.SensorLimits, auto, ignored bool, was string, at time.Time) error {
	if baseline == nil || *baseline == 0 {
		baseline = row.Value
	}
	class := device.SensorClass(row.Unit)
	limits := device.EffectiveLimits(class, baseline, auto, custom)
	now := device.ReadingEvent(row.Value, limits, row.State, ignored)
	if now == was {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE entities SET event = $2, event_changed_at = $3 WHERE id = $1`, id, now, at); err != nil {
		return err
	}
	if was == "" || now == "ignore" || was == "ignore" || row.Value == nil {
		return nil // first seen, or someone chose this
	}
	reading := strconv.FormatFloat(math.Round(*row.Value*100)/100, 'f', -1, 64) + " " + row.Unit
	name := cleanText(row.Name)
	switch now {
	case "ok":
		return addEvent(ctx, tx, job, "good", name+" is back within its limits: "+reading)
	case "warning":
		return addEvent(ctx, tx, job, "warning", name+" is outside its warning limits: "+reading)
	}
	return addEvent(ctx, tx, job, "serious", name+" is outside its limits: "+reading)
}

// keepService drops a stopped service that was never seen running, unless it's on the watch list:
// a host has plenty of services that are meant to be off, and only one that stops is news.
func keepService(row profile.Entity, seen bool) bool {
	return row.Attrs["stopped"] != "1" || seen || row.Attrs["watched"] == "1"
}

// serviceRestarted is true when a running service started again since the last look: it has a new
// start time, or systemd counted another automatic restart.
func serviceRestarted(old, now map[string]string, state string) bool {
	if state != "ok" || old["since"] == "" || now["since"] == "" || old["stopped"] == "1" {
		return false
	}
	if old["since"] != now["since"] {
		return true
	}
	before, err1 := strconv.Atoi(old["restarts"])
	after, err2 := strconv.Atoi(now["restarts"])
	return err1 == nil && err2 == nil && after > before
}

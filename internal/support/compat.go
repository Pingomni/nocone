package support

import (
	"context"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/snmp"
)

// Compatibility says how well NOCOne reads the devices of an installation: for every model, what
// is collected from it and what isn't. It holds counts and kinds only, nothing that names a device.
type Compatibility struct {
	Summary CompatibilitySummary `json:"summary"`
	Models  []ModelSupport       `json:"models"`
}

// CompatibilitySummary is the installation in a few numbers.
type CompatibilitySummary struct {
	Devices int `json:"devices"`
	// PingOnly devices are monitored without SNMP by choice, so nothing can be said about their model.
	PingOnly int `json:"ping_only"`
	// NeverAnswered devices have SNMP set up and have not answered once.
	NeverAnswered int `json:"never_answered"`
	Models        int `json:"models"`
	// The levels count models, and the devices_ numbers count the devices of those models.
	Full               int `json:"full"`
	Partial            int `json:"partial"`
	Unsupported        int `json:"unsupported"`
	DevicesFull        int `json:"devices_full"`
	DevicesPartial     int `json:"devices_partial"`
	DevicesUnsupported int `json:"devices_unsupported"`
}

// Reading is how much of one kind of thing a model's devices give.
type Reading struct {
	Devices int `json:"devices"`
	Items   int `json:"items"`
}

// ModelSupport is what NOCOne reads from one device model.
type ModelSupport struct {
	SysObjectID  string   `json:"sys_object_id"`
	Description  string   `json:"description"`
	Profile      string   `json:"profile"`
	Vendor       string   `json:"vendor"`
	Type         string   `json:"type"`
	Devices      int      `json:"devices"`
	DevicesUp    int      `json:"devices_up"`
	SNMPVersions []string `json:"snmp_versions"`
	// Level is "full" when a profile knows the model and ports, CPU and memory are read,
	// "partial" when a profile knows it and one of those is missing, and "unsupported" when no
	// profile knows it and only standard data is collected.
	Level string `json:"level"`
	// Missing lists the basics that none of the model's devices give.
	Missing []string `json:"missing"`
	// PortsAverage is how many ports one device of the model has.
	PortsAverage int `json:"ports_average"`
	// Basics is how many of the model's devices give each basic.
	Basics map[string]int `json:"basics"`
	// Readings is everything collected, by kind.
	Readings map[string]Reading `json:"readings"`
	// SensorTypes is how many sensors of each type there are across the model's devices.
	SensorTypes map[string]int `json:"sensor_types"`
	// SwitchedOff is the kinds someone chose not to collect, with how many devices. They are
	// missing by choice.
	SwitchedOff map[string]int `json:"switched_off,omitempty"`
	// OS and Versions are the software the model's devices run, read from their descriptions,
	// with how many devices run each version.
	OS       string         `json:"os"`
	Versions map[string]int `json:"versions"`
	// WhyMissing says, for each missing basic, whether NOCOne never asks this model for it, asked
	// and got nothing, or asked and failed.
	WhyMissing map[string]string `json:"why_missing"`
	// Tables is every table the profile asked the model's devices for in the last week, by the
	// profile's name for it, with what came back.
	Tables map[string]Table `json:"tables"`
	// AskedButEmpty is the kinds that were asked for and that no device gave anything of, and
	// Failing is the kinds where reading a table failed on some device.
	AskedButEmpty []string `json:"asked_but_empty"`
	Failing       []string `json:"failing"`
	// UntypedSensors is the sensors whose profile doesn't say what they measure.
	UntypedSensors []UntypedSensors `json:"untyped_sensors"`
	Polling        ModelPolling     `json:"polling"`
	// SlowPartsMs is the parts of a poll that took five seconds or more on some device, with the
	// longest time seen.
	SlowPartsMs map[string]int `json:"slow_parts_ms,omitempty"`
}

// Table is what asking a model's devices for one table gave.
type Table struct {
	Kind string `json:"kind"`
	// Asked is how many devices were asked. Each is in exactly one of the next three.
	Asked    int `json:"asked"`
	WithData int `json:"with_data"`
	Empty    int `json:"empty"`
	Failed   int `json:"failed"`
	Rows     int `json:"rows"`
	// Failures is why it failed where it did: timeout, refused, too_big or error.
	Failures []string `json:"failures,omitempty"`
}

// UntypedSensors is a group of sensors without a type.
type UntypedSensors struct {
	Table string `json:"table"`
	Unit  string `json:"unit"`
	Items int    `json:"items"`
}

// ModelPolling is how polling a model's devices goes.
type ModelPolling struct {
	// AverageMs and SlowestMs are over each device's latest poll.
	AverageMs int `json:"average_ms"`
	SlowestMs int `json:"slowest_ms"`
	// Late is how many devices are more than three polls behind.
	Late int `json:"late"`
	// OutageEvents24h is how often a device stopped answering, to ping or to SNMP, in the last day.
	OutageEvents24h int `json:"outage_events_24h"`
	// WithoutBulk is how many devices only answer one value at a time, and SmallerRequests how
	// many needed smaller bulk requests than the usual one. Both make polling slow.
	WithoutBulk     int `json:"devices_without_bulk"`
	SmallerRequests int `json:"devices_with_smaller_requests"`
}

// The basics every model is checked for, with the kind of reading that shows each. Ports and CPU
// are stored with the device itself and are counted separately.
var basics = []struct{ name, kind string }{
	{"ports", ""}, {"cpu", "processor"}, {"memory", "memory"}, {"storage", "storage"},
	{"sensors", "sensor"}, {"inventory", "inventory"}, {"neighbours", "neighbour"},
}

const slowPartMs = 5000

// answered is the SQL condition for a device whose model is known.
const answered = `d.sys_object_id_seen <> '' AND d.snmp_version <> 'none'`

// Compat works out the compatibility of every model in the installation, the worst supported first.
func Compat(ctx context.Context, pool *pgxpool.Pool) (Compatibility, error) {
	out := Compatibility{Models: []ModelSupport{}}
	type key struct{ oid, profile, vendor string }
	byKey := map[key]*ModelSupport{}
	var order []key
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		s := &out.Summary
		err := tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE snmp_version = 'none'),
			       count(*) FILTER (WHERE snmp_version <> 'none' AND sys_object_id_seen = '')
			FROM devices`).Scan(&s.Devices, &s.PingOnly, &s.NeverAnswered)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, min(d.device_type), min(d.sys_descr), count(*),
			       count(*) FILTER (WHERE d.status = 'up'), array_agg(DISTINCT d.snmp_version),
			       NOT bool_or(`+unsupported+`), count(*) FILTER (WHERE p.n > 0), COALESCE(round(avg(p.n)), 0)::int,
			       count(*) FILTER (WHERE d.cpu_percent IS NOT NULL
			           OR EXISTS (SELECT 1 FROM entities e WHERE e.device_id = d.id AND e.kind = 'processor'))
			       , COALESCE(avg(d.last_poll_ms), 0)::int, COALESCE(max(d.last_poll_ms), 0),
			       count(*) FILTER (WHERE d.last_polled_at < now() - make_interval(secs => 3 * d.poll_interval_s + 60)),
			       count(*) FILTER (WHERE (d.snmp_tuning->>'no_bulk')::boolean),
			       count(*) FILTER (WHERE NOT COALESCE((d.snmp_tuning->>'no_bulk')::boolean, false)
			           AND (d.snmp_tuning->>'max_repetitions')::int < `+strconv.Itoa(snmp.DefaultMaxRepetitions)+`)
			FROM devices d CROSS JOIN LATERAL (SELECT count(*) AS n FROM ports p WHERE p.device_id = d.id) p
			WHERE `+answered+`
			GROUP BY d.sys_object_id_seen, d.profile_id, d.vendor
			ORDER BY 6 DESC, 1, 2, 3 LIMIT 2000`)
		if err != nil {
			return err
		}
		var k key
		var m ModelSupport
		var known bool
		var withPorts, withCPU int
		_, err = pgx.ForEachRow(rows, []any{&k.oid, &k.profile, &k.vendor, &m.Type, &m.Description, &m.Devices, &m.DevicesUp, &m.SNMPVersions, &known, &withPorts, &m.PortsAverage, &withCPU,
			&m.Polling.AverageMs, &m.Polling.SlowestMs, &m.Polling.Late, &m.Polling.WithoutBulk, &m.Polling.SmallerRequests}, func() error {
			model := m
			model.SysObjectID, model.Profile, model.Vendor = k.oid, k.profile, k.vendor
			model.Description = faults.Mask(model.Description)
			model.Basics = map[string]int{"ports": withPorts, "cpu": withCPU}
			model.Readings, model.SensorTypes = map[string]Reading{}, map[string]int{}
			model.Versions, model.Tables, model.WhyMissing = map[string]int{}, map[string]Table{}, map[string]string{}
			model.AskedButEmpty, model.Failing, model.UntypedSensors = []string{}, []string{}, []UntypedSensors{}
			if !known {
				model.Level = "unsupported"
			}
			byKey[k] = &model
			order = append(order, k)
			return nil
		})
		if err != nil {
			return err
		}

		// One pass each over what the devices give. A model outside the first 2000 is skipped.
		var name string
		var devices, n int
		each := func(sql string, dest []any, fn func(*ModelSupport)) error {
			rows, err := tx.Query(ctx, sql)
			if err != nil {
				return err
			}
			_, err = pgx.ForEachRow(rows, append([]any{&k.oid, &k.profile, &k.vendor, &name}, dest...), func() error {
				if model := byKey[k]; model != nil {
					fn(model)
				}
				return nil
			})
			return err
		}
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, e.kind, count(DISTINCT e.device_id), count(*)
			FROM entities e JOIN devices d ON d.id = e.device_id WHERE `+answered+` GROUP BY 1, 2, 3, 4`,
			[]any{&devices, &n}, func(model *ModelSupport) { model.Readings[name] = Reading{Devices: devices, Items: n} })
		if err != nil {
			return err
		}
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, COALESCE(NULLIF(e.attrs->>'type', ''), 'other'), count(*)
			FROM entities e JOIN devices d ON d.id = e.device_id WHERE e.kind = 'sensor' AND `+answered+` GROUP BY 1, 2, 3, 4`,
			[]any{&n}, func(model *ModelSupport) { model.SensorTypes[name] = n })
		if err != nil {
			return err
		}
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, k, count(*)
			FROM devices d, unnest(d.disabled_kinds) k WHERE `+answered+` GROUP BY 1, 2, 3, 4`,
			[]any{&n}, func(model *ModelSupport) {
				if model.SwitchedOff == nil {
					model.SwitchedOff = map[string]int{}
				}
				model.SwitchedOff[name] = n
			})
		if err != nil {
			return err
		}
		var kind, unit string
		var asked, withData, failed int
		var failures []string
		// A table last asked for more than a week ago belongs to a profile the device has left.
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, t.key, COALESCE(min(t.value->>'k'), ''), count(*),
			       count(*) FILTER (WHERE COALESCE(t.value->>'e', '') = '' AND (t.value->>'n')::int > 0),
			       count(*) FILTER (WHERE COALESCE(t.value->>'e', '') <> ''),
			       COALESCE(sum((t.value->>'n')::int), 0)::int,
			       COALESCE(array_agg(DISTINCT t.value->>'e') FILTER (WHERE COALESCE(t.value->>'e', '') <> ''), '{}')
			FROM devices d, jsonb_each(d.poll_parts) t
			WHERE `+answered+` AND (t.value->>'t')::bigint > extract(epoch FROM now() - interval '7 days')
			GROUP BY 1, 2, 3, 4`,
			[]any{&kind, &asked, &withData, &failed, &n, &failures}, func(model *ModelSupport) {
				model.Tables[name] = Table{Kind: kind, Asked: asked, WithData: withData, Empty: asked - withData - failed, Failed: failed, Rows: n, Failures: failures}
			})
		if err != nil {
			return err
		}
		// A reading's key starts with the name of the table it came from.
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, split_part(e.key, ':', 1), e.unit, count(*)
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE e.kind = 'sensor' AND COALESCE(e.attrs->>'type', '') = '' AND `+answered+`
			GROUP BY 1, 2, 3, 4, 5 ORDER BY 1, 2, 3, 6 DESC, 4, 5`,
			[]any{&unit, &n}, func(model *ModelSupport) {
				model.UntypedSensors = append(model.UntypedSensors, UntypedSensors{Table: name, Unit: unit, Items: n})
			})
		if err != nil {
			return err
		}
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, d.sys_descr, count(*)
			FROM devices d WHERE `+answered+` GROUP BY 1, 2, 3, 4`,
			[]any{&n}, func(model *ModelSupport) {
				os, version := device.Software(name)
				if model.OS == "" {
					model.OS = os
				}
				if version == "" {
					version = "unknown"
				}
				model.Versions[version] += n
			})
		if err != nil {
			return err
		}
		err = each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, '', count(*)
			FROM device_events ev JOIN devices d ON d.id = ev.device_id
			WHERE `+answered+` AND ev.category = 'availability' AND ev.severity <> 'good' AND ev.message <> 'Device restarted'
			  AND ev.at > now() - interval '1 day'
			GROUP BY 1, 2, 3`,
			[]any{&n}, func(model *ModelSupport) { model.Polling.OutageEvents24h = n })
		if err != nil {
			return err
		}
		// A reading someone added by hand is named after it, and isn't about the model.
		return each(`
			SELECT d.sys_object_id_seen, d.profile_id, d.vendor, t.key, max(t.value::numeric)::int
			FROM devices d, jsonb_each_text(d.poll_timings) t
			WHERE `+answered+` AND t.key NOT LIKE 'custom-%' AND t.value ~ '^[0-9]+$'
			GROUP BY 1, 2, 3, 4 HAVING max(t.value::numeric) >= `+strconv.Itoa(slowPartMs),
			[]any{&n}, func(model *ModelSupport) {
				if model.SlowPartsMs == nil {
					model.SlowPartsMs = map[string]int{}
				}
				model.SlowPartsMs[name] = n
			})
	})
	if err != nil {
		return out, err
	}
	for _, k := range order {
		model := byKey[k]
		model.Missing = []string{}
		// What asking for each kind gave, over all the tables that hold it.
		type outcome struct{ asked, rows, failed int }
		kinds := map[string]outcome{}
		for _, table := range model.Tables {
			o := kinds[table.Kind]
			kinds[table.Kind] = outcome{o.asked + table.Asked, o.rows + table.Rows, o.failed + table.Failed}
		}
		for kind, o := range kinds {
			if o.failed > 0 {
				model.Failing = append(model.Failing, kind)
			} else if o.rows == 0 {
				model.AskedButEmpty = append(model.AskedButEmpty, kind)
			}
		}
		slices.Sort(model.Failing)
		slices.Sort(model.AskedButEmpty)
		for _, b := range basics {
			if b.name != "ports" && b.name != "cpu" {
				model.Basics[b.name] = model.Readings[b.kind].Devices
			}
			if model.Basics[b.name] > 0 {
				continue
			}
			model.Missing = append(model.Missing, b.name)
			o, asked := kinds[b.kind]
			switch {
			case b.name == "ports":
				model.WhyMissing[b.name] = "asked, nothing came back" // every device is asked for its ports
			case len(model.Tables) == 0:
				model.WhyMissing[b.name] = "not known yet: no poll since this was recorded"
			case !asked:
				model.WhyMissing[b.name] = "not asked: the profile has no table for it"
			case o.failed > 0 && o.rows == 0:
				model.WhyMissing[b.name] = "asked, reading failed"
			default:
				model.WhyMissing[b.name] = "asked, nothing came back"
			}
		}
		s := &out.Summary
		s.Models++
		switch {
		case model.Level == "unsupported":
			s.Unsupported++
			s.DevicesUnsupported += model.Devices
		case model.Basics["ports"] > 0 && model.Basics["cpu"] > 0 && model.Basics["memory"] > 0:
			model.Level = "full"
			s.Full++
			s.DevicesFull += model.Devices
		default:
			model.Level = "partial"
			s.Partial++
			s.DevicesPartial += model.Devices
		}
		out.Models = append(out.Models, *model)
	}
	rank := map[string]int{"unsupported": 0, "partial": 1, "full": 2}
	slices.SortStableFunc(out.Models, func(a, b ModelSupport) int { return rank[a.Level] - rank[b.Level] })
	return out, nil
}

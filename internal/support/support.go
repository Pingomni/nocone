// Package support gathers what the people who maintain NOCOne need to fix a problem at an
// installation they can't see: a support file with the version, recorded errors and device models,
// and recordings of devices whose model isn't supported yet. Nothing here sends anything anywhere.
// It makes files, and the installation's own people decide whether to pass them on.
package support

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/buildinfo"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/faults"
)

// Model is one kind of device in the installation, without anything that names a device.
type Model struct {
	SysObjectID string `json:"sys_object_id"`
	Description string `json:"description"`
	Profile     string `json:"profile"`
	Vendor      string `json:"vendor"`
	Devices     int    `json:"devices"`
	// Readings is how many sensors, inventory items and the like these devices give, on average.
	Readings int `json:"readings"`
	// Supported is false when no profile knows the model, so only standard data is collected.
	Supported bool `json:"supported"`
}

// unsupported is the SQL condition for a device whose model no profile recognises. A device that
// never answered has no sys_object_id, and nothing can be said about its model yet.
const unsupported = `d.snmp_version <> 'none' AND d.sys_object_id_seen <> '' AND d.profile_id IN ('', 'generic')`

// Models lists every model in the installation, the unsupported ones first.
func Models(ctx context.Context, pool *pgxpool.Pool) ([]Model, error) {
	var out []Model
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.sys_object_id_seen, min(d.sys_descr), d.profile_id, d.vendor, count(*),
			       COALESCE(round(avg((SELECT count(*) FROM entities e WHERE e.device_id = d.id))), 0)::int,
			       NOT bool_or(`+unsupported+`)
			FROM devices d WHERE d.sys_object_id_seen <> '' AND d.snmp_version <> 'none'
			GROUP BY d.sys_object_id_seen, d.profile_id, d.vendor
			ORDER BY 7, 5 DESC, 1 LIMIT 2000`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Model, error) {
			var m Model
			err := row.Scan(&m.SysObjectID, &m.Description, &m.Profile, &m.Vendor, &m.Devices, &m.Readings, &m.Supported)
			m.Description = faults.Mask(m.Description)
			return m, err
		})
		return err
	})
	return out, err
}

// Device is one of a tenant's devices whose model isn't supported, with its recording if one was made.
type Device struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Host        string   `json:"host"`
	SysObjectID string   `json:"sys_object_id"`
	Description string   `json:"description"`
	Readings    int      `json:"readings"`
	Remote      bool     `json:"remote"`
	Capture     *Capture `json:"capture"`
}

// Unsupported lists the tenant's devices that no profile recognises.
func Unsupported(ctx context.Context, pool *pgxpool.Pool, tenantID string) ([]Device, error) {
	out := []Device{}
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.id, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.host, d.sys_object_id_seen, d.sys_descr,
			       (SELECT count(*) FROM entities e WHERE e.device_id = d.id), d.collector_site <> '',
			       c.status, c.error, c.note, c.value_count, c.requested_by, c.started_at, c.finished_at
			FROM devices d LEFT JOIN device_captures c ON c.device_id = d.id
			WHERE `+unsupported+` ORDER BY d.sys_object_id_seen, 2 LIMIT 1000`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Device
			var status, errText, note, by *string
			var values *int
			var started, finished *time.Time
			if err := rows.Scan(&d.ID, &d.Name, &d.Host, &d.SysObjectID, &d.Description, &d.Readings, &d.Remote, &status, &errText, &note, &values, &by, &started, &finished); err != nil {
				return err
			}
			if status != nil {
				d.Capture = settle(Capture{Status: *status, Error: *errText, Note: *note, Values: *values, RequestedBy: *by, StartedAt: *started, FinishedAt: finished})
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// IsUnsupported says whether one device's model is unrecognised.
func IsUnsupported(ctx context.Context, pool *pgxpool.Pool, tenantID, deviceID string) (bool, error) {
	var yes bool
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT `+unsupported+` FROM devices d WHERE d.id = $1`, deviceID).Scan(&yes)
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	})
	return yes, err
}

// Options are the parts of a support file that only the running server knows.
type Options struct {
	// Settings is which features are on, with no secrets. Nil leaves it out.
	Settings any
	// Recent is the latest warnings and errors in order. The command line has none.
	Recent []faults.Line
	// StartedAt is when this server process started.
	StartedAt time.Time
	// Checks are problems the running server found about itself: its certificate, listeners,
	// stores and disk.
	Checks []Problem
}

const readme = `NOCOne support file
===================

This file was made at your installation. Nothing was sent anywhere: you decide who gets it.
It is an ordinary zip of text files, so you can read every part before you pass it on.

What is inside
  about.json     The NOCOne version, the database version, and how much is monitored (counts only).
  errors.json    Errors, warnings and crashes NOCOne recorded about itself, each with a count.
  reports.json   Problems that people reported from inside the app, in their own words.
  devices.json   The device models in use: SNMP object ID, the model's description, which profile
                 matched, and how many there are. Models marked "supported": false need a profile.
  compatibility.json
                 How well NOCOne reads each of those models: how many devices give ports, CPU,
                 memory, storage, sensors, inventory and neighbours, everything else collected
                 by kind, what is missing and why (never asked for, asked and nothing came back,
                 or reading failed), every table that was asked for with what it gave, sensors
                 whose type isn't known, the software versions in use, and how polling goes:
                 times, outages in the last day and devices that only answer small requests.
                 "full" means a profile knows the model and ports, CPU and memory are read;
                 "partial" means one of those is missing; "unsupported" means no profile knows it.
  problems.json  What looks wrong, worst first: devices down or not polled, polls near their time
                 limit, tables that fail, readings that stopped updating, models no profile knows,
                 and the server's own certificate, listeners, stores and disk. Devices are named by
                 their ID, the same ID errors.json uses.
  device-report.json
                 Each device by its ID: model, profile, SNMP version, status, how long its polls
                 take against their limit and which parts are slowest, what the poller had to fall
                 back to, whether a CPU load is shown, its ports (up, down, stale) and what kinds
                 they are (reported type, connector, and the shape of the name such as
                 "EthernetN/N"; names people chose are left out), each port in order for devices with up
                 to 128 (type, state, speed, and which ports share a MAC address, never the
                 address), its readings by kind, every table
                 asked for with the rows it gave, came back empty or failed, outages in the last
                 day, the errors that name it and its open alerts by severity.
  environment.json
                 The machine and database: operating system, load, memory, free space on the
                 disks that hold NOCOne's data, the server process (memory, database connections
                 and whether anything waited for one), database size and its largest tables.
  usage.json     How the installation is used, in counts: how many of each feature exist, users
                 by role (no names), alert rules and open alerts by kind and severity,
                 notification channels by kind and whether sending fails, what happened to
                 devices in the last day by kind, with names and numbers taken out of the
                 messages, open problems, service checks, traps received, and the latest
                 database changes.
  settings.json  Which features are switched on.
  log.json       The latest warnings and errors in the order they happened.

What is not inside
  No passwords, SNMP communities, API tokens or keys.
  No device names, no device addresses, no interface descriptions and no names of readings.
  Devices appear only by their ID, which means nothing outside this installation.
  No traffic data, no graphs, no configuration backups and no user list.

IP addresses and e-mail addresses found in error messages are replaced. Error messages can still
hold other words from your network, and reports hold whatever their author wrote, so please look
through errors.json and reports.json before you send the file.
`

// Bundle writes the support file, a zip, to w.
func Bundle(ctx context.Context, pool *pgxpool.Pool, w io.Writer, opts Options) error {
	about, err := describe(ctx, pool, opts.StartedAt)
	if err != nil {
		return fmt.Errorf("describe the installation: %w", err)
	}
	open, err := faults.List(ctx, pool, false, 500)
	if err != nil {
		return fmt.Errorf("read recorded errors: %w", err)
	}
	fixed, err := faults.List(ctx, pool, true, 100)
	if err != nil {
		return fmt.Errorf("read recorded errors: %w", err)
	}
	all := append(open, fixed...)
	for i := range all {
		all[i].Title, all[i].Detail = faults.Mask(all[i].Title), faults.Mask(all[i].Detail)
	}
	reports, err := faults.Reports(ctx, pool, false, 200)
	if err != nil {
		return fmt.Errorf("read problem reports: %w", err)
	}
	for i := range reports {
		reports[i].Organization = "" // which customer said it is the installation's own business
	}
	models, err := Models(ctx, pool)
	if err != nil {
		return fmt.Errorf("read device models: %w", err)
	}
	compat, err := Compat(ctx, pool)
	if err != nil {
		return fmt.Errorf("work out device compatibility: %w", err)
	}
	devices, err := Devices(ctx, pool)
	if err != nil {
		return fmt.Errorf("report on devices: %w", err)
	}
	problems := Problems(devices, models, opts.Checks)
	environment := Environ(ctx, pool, opts.StartedAt)
	usage := Use(ctx, pool)
	// An empty list, not null: someone reading the file should see that nothing was logged.
	recent := append([]faults.Line{}, opts.Recent...)
	for i := range recent {
		recent[i].Message, recent[i].Fields = faults.Mask(recent[i].Message), faults.Mask(recent[i].Fields)
	}
	archive := zip.NewWriter(w)
	text, err := archive.Create("README.txt")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(text, readme); err != nil {
		return err
	}
	files := []struct {
		name string
		data any
	}{{"about.json", about}, {"problems.json", problems}, {"errors.json", all}, {"reports.json", reports}, {"devices.json", models}, {"compatibility.json", compat}, {"device-report.json", devices}, {"environment.json", environment}, {"usage.json", usage}, {"settings.json", opts.Settings}, {"log.json", recent}}
	for _, file := range files {
		if file.data == nil {
			continue
		}
		out, err := archive.Create(file.name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(file.data); err != nil {
			return err
		}
	}
	return archive.Close()
}

type about struct {
	Version     string         `json:"version"`
	GeneratedAt time.Time      `json:"generated_at"`
	StartedAt   *time.Time     `json:"server_started_at,omitempty"`
	Go          string         `json:"go"`
	Platform    string         `json:"platform"`
	CPUs        int            `json:"cpus"`
	Database    string         `json:"database"`
	Schema      int64          `json:"schema"`
	Counts      map[string]int `json:"counts"`
	Devices     map[string]int `json:"devices_by_status"`
	Polling     polling        `json:"polling"`
}

type polling struct {
	AverageMs int `json:"average_ms"`
	SlowestMs int `json:"slowest_ms"`
	// Late is how many devices are more than three polls behind, which means polling can't keep up
	// or has stopped.
	Late int `json:"late"`
}

func describe(ctx context.Context, pool *pgxpool.Pool, started time.Time) (about, error) {
	a := about{Version: buildinfo.Version, GeneratedAt: time.Now().UTC(), Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		CPUs: runtime.NumCPU(), Counts: map[string]int{}, Devices: map[string]int{}}
	if !started.IsZero() {
		a.StartedAt = &started
	}
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT current_setting('server_version'), (SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied)`).Scan(&a.Database, &a.Schema); err != nil {
			return err
		}
		for _, table := range []string{"tenants", "users", "devices", "ports", "entities", "alert_rules", "collectors"} {
			var n int
			// The names are the fixed list above, never input.
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return fmt.Errorf("count %s: %w", table, err)
			}
			a.Counts[table] = n
		}
		var firing int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE state <> 'resolved'`).Scan(&firing); err != nil {
			return err
		}
		a.Counts["open_alerts"] = firing
		rows, err := tx.Query(ctx, `SELECT status, count(*) FROM devices GROUP BY status`)
		if err != nil {
			return err
		}
		var status string
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&status, &n}, func() error { a.Devices[status] = n; return nil }); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			SELECT COALESCE(avg(last_poll_ms), 0)::int, COALESCE(max(last_poll_ms), 0),
			       count(*) FILTER (WHERE last_polled_at < now() - make_interval(secs => 3 * poll_interval_s + 60))
			FROM devices WHERE collector_site = ''`).Scan(&a.Polling.AverageMs, &a.Polling.SlowestMs, &a.Polling.Late)
	})
	return a, err
}

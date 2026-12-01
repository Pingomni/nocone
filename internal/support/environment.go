package support

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/faults"
)

// Environment is the machine and database NOCOne runs on: sizes and loads, nothing that names it.
type Environment struct {
	OS       string    `json:"os"`
	Kernel   string    `json:"kernel"`
	CPUs     int       `json:"cpus"`
	Load     []float64 `json:"load_1_5_15,omitempty"`
	MemoryMB struct {
		Total     int `json:"total"`
		Available int `json:"available"`
	} `json:"memory_mb"`
	// Disks are the filesystems NOCOne's data lives on, by what they hold.
	Disks    []Disk   `json:"disks"`
	Process  Process  `json:"process"`
	Database Database `json:"database"`
}

// Disk is the space on one filesystem.
type Disk struct {
	Holds       string  `json:"holds"`
	TotalGB     float64 `json:"total_gb"`
	FreeGB      float64 `json:"free_gb"`
	UsedPercent int     `json:"used_percent"`
}

// Process is the NOCOne server process.
type Process struct {
	UptimeS    int     `json:"uptime_s"`
	Goroutines int     `json:"goroutines"`
	HeapMB     int     `json:"heap_mb"`
	FromOSMB   int     `json:"memory_from_os_mb"`
	GCPauseMs  float64 `json:"last_gc_pause_ms"`
	// Pool is the server's own database connections.
	Pool struct {
		Max   int32 `json:"max"`
		InUse int32 `json:"in_use"`
		Idle  int32 `json:"idle"`
		// WaitedFor is how many times something had to wait for a free connection.
		WaitedFor int64 `json:"waited_for"`
		WaitMs    int64 `json:"total_wait_ms"`
	} `json:"database_pool"`
}

// Database is the PostgreSQL database.
type Database struct {
	SizeMB         int            `json:"size_mb"`
	MaxConnections int            `json:"max_connections"`
	Connections    map[string]int `json:"connections_by_state"`
	// LongestQueryS is how long the oldest running statement has run.
	LongestQueryS int `json:"longest_running_query_s"`
	// Tables are the largest tables, with roughly how many rows each holds.
	Tables []TableSize `json:"largest_tables"`
}

// TableSize is one table's size.
type TableSize struct {
	Table  string `json:"table"`
	SizeMB int    `json:"size_mb"`
	Rows   int64  `json:"rows_about"`
	// DeadPercent is the share of rows waiting to be cleaned up.
	DeadPercent int `json:"dead_percent"`
}

// dataDirs is where NOCOne keeps data on a standard installation.
var dataDirs = []struct{ holds, path string }{
	{"system", "/"}, {"metrics", "/var/lib/nocone-vm"}, {"logs", "/var/lib/nocone-logs"},
	{"nocone", "/var/lib/nocone"}, {"database", "/var/lib/postgresql"}, {"backups", "/var/backups/nocone"},
}

// Environ describes the machine, this process and the database.
func Environ(ctx context.Context, pool *pgxpool.Pool, started time.Time) Environment {
	var e Environment
	e.CPUs = runtime.NumCPU()
	e.OS = osName()
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		e.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		for _, f := range strings.Fields(string(b)) {
			if v, err := strconv.ParseFloat(f, 64); err == nil && len(e.Load) < 3 {
				e.Load = append(e.Load, v)
			}
		}
	}
	mem := meminfo()
	e.MemoryMB.Total, e.MemoryMB.Available = mem["MemTotal"]/1024, mem["MemAvailable"]/1024

	// Several of these are often one filesystem, which is then listed once with all it holds.
	seen := map[uint64]int{}
	e.Disks = []Disk{}
	for _, d := range dataDirs {
		var st syscall.Statfs_t
		if syscall.Statfs(d.path, &st) != nil || st.Blocks == 0 {
			continue
		}
		id := uint64(st.Blocks)<<20 ^ uint64(st.Bfree) ^ uint64(st.Files)<<8
		if i, ok := seen[id]; ok {
			e.Disks[i].Holds += ", " + d.holds
			continue
		}
		total := float64(st.Blocks) * float64(st.Bsize)
		free := float64(st.Bavail) * float64(st.Bsize)
		seen[id] = len(e.Disks)
		e.Disks = append(e.Disks, Disk{Holds: d.holds, TotalGB: round1(total / 1e9), FreeGB: round1(free / 1e9), UsedPercent: int(100 - free*100/total)})
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	e.Process.Goroutines = runtime.NumGoroutine()
	e.Process.HeapMB, e.Process.FromOSMB = int(ms.HeapAlloc>>20), int(ms.Sys>>20)
	if ms.NumGC > 0 {
		e.Process.GCPauseMs = float64(ms.PauseNs[(ms.NumGC+255)%256]) / 1e6
	}
	if !started.IsZero() {
		e.Process.UptimeS = int(time.Since(started).Seconds())
	}
	stat := pool.Stat()
	e.Process.Pool.Max, e.Process.Pool.InUse, e.Process.Pool.Idle = stat.MaxConns(), stat.AcquiredConns(), stat.IdleConns()
	e.Process.Pool.WaitedFor, e.Process.Pool.WaitMs = stat.EmptyAcquireCount(), stat.AcquireDuration().Milliseconds()

	e.Database.Connections = map[string]int{}
	e.Database.Tables = []TableSize{}
	// What the database won't say is left empty: the rest of the file is still worth having.
	_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_ = tx.QueryRow(ctx, `SELECT (pg_database_size(current_database()) >> 20)::int, current_setting('max_connections')::int,
			COALESCE((SELECT extract(epoch FROM max(now() - query_start))::int FROM pg_stat_activity WHERE state = 'active' AND pid <> pg_backend_pid() AND datname = current_database()), 0)`).
			Scan(&e.Database.SizeMB, &e.Database.MaxConnections, &e.Database.LongestQueryS)
		rows, err := tx.Query(ctx, `SELECT COALESCE(state, 'background'), count(*) FROM pg_stat_activity WHERE datname = current_database() GROUP BY 1`)
		if err == nil {
			var state string
			var n int
			_, _ = pgx.ForEachRow(rows, []any{&state, &n}, func() error { e.Database.Connections[state] = n; return nil })
		}
		rows, err = tx.Query(ctx, `
			SELECT c.relname, (pg_total_relation_size(c.oid) >> 20)::int, GREATEST(c.reltuples, 0)::bigint,
			       CASE WHEN COALESCE(s.n_live_tup, 0) + COALESCE(s.n_dead_tup, 0) = 0 THEN 0 ELSE (s.n_dead_tup * 100 / (s.n_live_tup + s.n_dead_tup))::int END
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
			WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') ORDER BY pg_total_relation_size(c.oid) DESC LIMIT 20`)
		if err == nil {
			var t TableSize
			_, _ = pgx.ForEachRow(rows, []any{&t.Table, &t.SizeMB, &t.Rows, &t.DeadPercent}, func() error { e.Database.Tables = append(e.Database.Tables, t); return nil })
		}
		return nil
	})
	return e
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }

func osName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		if v, ok := strings.CutPrefix(s.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return runtime.GOOS
}

// meminfo reads /proc/meminfo, in kB.
func meminfo() map[string]int {
	out := map[string]int{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return out
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		name, rest, ok := strings.Cut(s.Text(), ":")
		if !ok {
			continue
		}
		if fields := strings.Fields(rest); len(fields) > 0 {
			out[name], _ = strconv.Atoi(fields[0])
		}
	}
	return out
}

// Usage is how the installation is used: how much of each feature, and how alerting and events go.
// Counts only: no names, addresses, messages people wrote or who did what.
type Usage struct {
	// Counts is how many of each thing exist.
	Counts map[string]int `json:"counts"`
	Users  struct {
		Total      int            `json:"total"`
		ByRole     map[string]int `json:"by_role"`
		TwoFactor  int            `json:"with_two_factor"`
		Disabled   int            `json:"disabled"`
		ActiveWeek int            `json:"signed_in_last_7_days"`
	} `json:"users"`
	AlertRules []Grouped `json:"alert_rules"`
	OpenAlerts []Grouped `json:"open_alerts"`
	// Channels is the notification channels by kind, and how many last failed.
	Channels      []Grouped      `json:"notification_channels"`
	Notifications map[string]int `json:"notifications_7_days"`
	// Events is what happened to devices in the last day, by category and severity.
	Events []Grouped `json:"device_events_24h"`
	// EventKinds is the commonest event messages of the last day, with names and numbers taken out.
	EventKinds []Grouped      `json:"commonest_events_24h"`
	Problems   []Grouped      `json:"open_problems"`
	Checks     []Grouped      `json:"service_checks"`
	Received   map[string]int `json:"received_24h"`
	// Migrations is the latest database changes applied, and when.
	Migrations []string `json:"latest_migrations"`
}

// Grouped is a count of things that share some properties.
type Grouped struct {
	Of    map[string]string `json:"of"`
	Count int               `json:"count"`
	// Extra is a second count where one helps, such as how many are switched off.
	Extra map[string]int `json:"also,omitempty"`
}

// countable is the tables counted whole. The names are fixed, never input.
var countable = []string{"device_groups", "maintenance_windows", "port_rules", "custom_oids", "device_custom_oids", "templates", "dashboards",
	"custom_reports", "report_schedules", "discovery_schedules", "discovery_jobs", "ipam_subnets", "ipam_addresses", "ipam_vlans", "service_checks",
	"trace_targets", "gnmi_targets", "metric_sources", "device_configs", "config_rules", "config_findings", "bills", "api_tokens", "roles",
	"escalation_policies", "response_actions", "syslog_filters", "audit_forwarders", "push_subscriptions", "deleted_ports", "device_captures", "bgp_peers"}

// Use gathers how the installation is used.
func Use(ctx context.Context, pool *pgxpool.Pool) Usage {
	u := Usage{Counts: map[string]int{}, Notifications: map[string]int{}, Received: map[string]int{}}
	u.Users.ByRole = map[string]int{}
	// Each part stands alone, in its own transaction: one that fails leaves the others.
	part := func(run func(tx pgx.Tx) error) { _ = db.AsSystem(ctx, pool, run) }
	for _, table := range countable {
		part(func(tx pgx.Tx) error {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return err
			}
			u.Counts[table] = n
			return nil
		})
	}
	groups := func(sql string, labels []string, extra []string) []Grouped {
		out := []Grouped{}
		part(func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, sql)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				vals, err := rows.Values()
				if err != nil {
					return err
				}
				g := Grouped{Of: map[string]string{}}
				for i, l := range labels {
					g.Of[l] = faults.Mask(fmt.Sprint(vals[i]))
				}
				g.Count = toInt(vals[len(labels)])
				for i, x := range extra {
					if g.Extra == nil {
						g.Extra = map[string]int{}
					}
					g.Extra[x] = toInt(vals[len(labels)+1+i])
				}
				out = append(out, g)
			}
			return rows.Err()
		})
		return out
	}
	part(func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE totp_secret IS NOT NULL),
			count(*) FILTER (WHERE disabled_at IS NOT NULL), count(*) FILTER (WHERE last_login_at > now() - interval '7 days') FROM users`).
			Scan(&u.Users.Total, &u.Users.TwoFactor, &u.Users.Disabled, &u.Users.ActiveWeek); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT role, count(*) FROM users GROUP BY 1`)
		if err != nil {
			return err
		}
		var role string
		var n int
		_, err = pgx.ForEachRow(rows, []any{&role, &n}, func() error { u.Users.ByRole[role] = n; return nil })
		return err
	})
	u.AlertRules = groups(`SELECT r.kind, r.severity, count(*), count(*) FILTER (WHERE NOT r.enabled),
		(SELECT count(*) FROM alerts a WHERE a.state = 'firing' AND a.rule_id = ANY(array_agg(r.id)))
		FROM alert_rules r GROUP BY 1, 2 ORDER BY 3 DESC`, []string{"kind", "severity"}, []string{"switched_off", "firing_now"})
	u.OpenAlerts = groups(`SELECT COALESCE(r.kind, 'deleted rule'), a.severity, a.state, count(*),
		count(*) FILTER (WHERE a.started_at < now() - interval '1 day'), count(*) FILTER (WHERE a.acked_at IS NOT NULL)
		FROM alerts a LEFT JOIN alert_rules r ON r.id = a.rule_id WHERE a.state <> 'resolved' GROUP BY 1, 2, 3 ORDER BY 4 DESC`,
		[]string{"rule_kind", "severity", "state"}, []string{"older_than_a_day", "acknowledged"})
	u.Channels = groups(`SELECT kind, count(*), count(*) FILTER (WHERE NOT enabled), count(*) FILTER (WHERE COALESCE(last_error, '') <> ''),
		count(*) FILTER (WHERE last_sent_at > now() - interval '7 days') FROM notification_channels GROUP BY 1 ORDER BY 2 DESC`,
		[]string{"kind"}, []string{"switched_off", "last_send_failed", "sent_in_7_days"})
	part(func(tx pgx.Tx) error {
		var sent, failed, waiting, attempts int
		err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE sent_at IS NOT NULL), count(*) FILTER (WHERE failed_at IS NOT NULL),
			count(*) FILTER (WHERE sent_at IS NULL AND failed_at IS NULL), COALESCE(max(attempts), 0)
			FROM notifications WHERE created_at > now() - interval '7 days'`).Scan(&sent, &failed, &waiting, &attempts)
		if err == nil {
			u.Notifications = map[string]int{"sent": sent, "failed": failed, "waiting": waiting, "most_attempts": attempts}
		}
		return err
	})
	u.Events = groups(`SELECT category, severity, count(*) FROM device_events WHERE at > now() - interval '1 day' GROUP BY 1, 2 ORDER BY 3 DESC`, []string{"category", "severity"}, nil)
	u.EventKinds = eventKinds(ctx, pool)
	u.Problems = groups(`SELECT kind, severity, count(*), COALESCE(sum(occurrences), 0)::int FROM problems WHERE state NOT IN ('resolved', 'closed') GROUP BY 1, 2 ORDER BY 3 DESC`,
		[]string{"kind", "severity"}, []string{"occurrences"})
	u.Checks = groups(`SELECT kind, status, count(*) FROM service_checks GROUP BY 1, 2 ORDER BY 3 DESC`, []string{"kind", "status"}, nil)
	part(func(tx pgx.Tx) error {
		var traps, senders, kinds int
		err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM snmp_traps WHERE at > now() - interval '1 day'),
			(SELECT count(DISTINCT device_id) FROM snmp_traps WHERE at > now() - interval '1 day'),
			(SELECT count(DISTINCT trap_oid) FROM snmp_traps WHERE at > now() - interval '1 day')`).Scan(&traps, &senders, &kinds)
		if err == nil {
			u.Received = map[string]int{"traps": traps, "devices_sending_traps": senders, "kinds_of_trap": kinds}
		}
		return err
	})
	u.Migrations = []string{}
	part(func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT version_id::text || ' at ' || to_char(tstamp, 'YYYY-MM-DD HH24:MI') FROM goose_db_version WHERE is_applied ORDER BY id DESC LIMIT 8`)
		if err != nil {
			return err
		}
		u.Migrations, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return u
}

func toInt(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int32:
		return int(n)
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

var (
	quoted   = regexp.MustCompile("\"[^\"]*\"|'[^']*'")
	portName = regexp.MustCompile(`(?i)\b(port|interface|neighbou?r|peer|sensor|service|process|disk|volume|user|from|on|to|via) \S+`)
	numbers  = regexp.MustCompile(`[0-9]+([.:/][0-9a-fA-F]+)*`)
)

// eventKinds is the commonest device events of the last day by the shape of their message. Device
// names, quoted text, the word after "port" and its like, and every number are taken out, so
// nothing of the network's naming is left and events of one kind fall together.
func eventKinds(ctx context.Context, pool *pgxpool.Pool) []Grouped {
	type key struct{ category, shape string }
	counts := map[key]int{}
	_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT n FROM devices d, unnest(ARRAY[d.display_name, d.sys_name, d.host]) n WHERE length(n) >= 3`)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
		rows, err = tx.Query(ctx, `SELECT category, message, count(*) FROM device_events WHERE at > now() - interval '1 day' GROUP BY 1, 2 ORDER BY 3 DESC LIMIT 5000`)
		if err != nil {
			return err
		}
		var category, message string
		var n int
		_, err = pgx.ForEachRow(rows, []any{&category, &message, &n}, func() error {
			lower := strings.ToLower(message)
			for _, name := range names {
				for {
					i := strings.Index(lower, strings.ToLower(name))
					if i < 0 {
						break
					}
					message = message[:i] + "<device>" + message[i+len(name):]
					lower = strings.ToLower(message)
				}
			}
			shape := quoted.ReplaceAllString(message, "<text>")
			shape = portName.ReplaceAllString(shape, "$1 <name>")
			shape = numbers.ReplaceAllString(faults.Mask(shape), "N")
			if len(shape) > 90 {
				shape = shape[:90]
			}
			counts[key{category, shape}] += n
			return nil
		})
		return err
	})
	out := make([]Grouped, 0, len(counts))
	for k, n := range counts {
		out = append(out, Grouped{Of: map[string]string{"category": k.category, "message_shape": k.shape}, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Of["message_shape"] < out[j].Of["message_shape"]
	})
	if len(out) > 25 {
		out = out[:25]
	}
	return out
}

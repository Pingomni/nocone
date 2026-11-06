package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// The summary report is for someone who wants to know how the network did, not to dig into it: a
// few numbers, what was least available, what went wrong, and what is filling up. As a table it has
// three columns, Section, What and Value, so it reads the same in the app, a CSV file and a message.
const (
	summaryWorst    = 5
	summaryProblems = 10
	summaryPorts    = 5
	summaryAhead    = 30   // days ahead for the capacity forecast
	summaryFullUse  = 70.0 // forecast use of a port worth mentioning, in percent
)

func percent(v float64) string {
	switch {
	case v >= 99.995:
		return "100%"
	case v >= 99:
		return fmt.Sprintf("%.2f%%", v)
	}
	return fmt.Sprintf("%.1f%%", v)
}

func minutes(m float64) string {
	switch {
	case m < 1:
		return "under a minute"
	case m < 120:
		return fmt.Sprintf("%.0f min", m)
	case m < 2880:
		return fmt.Sprintf("%.1f h", m/60)
	}
	return fmt.Sprintf("%.1f days", m/1440)
}

func (s *Server) summaryReport(ctx context.Context, user auth.User, days int) (reportTable, error) {
	table := reportTable{columns: []string{"Section", "What", "Value"}}
	add := func(section, what, value string) { table.rows = append(table.rows, []string{section, what, value}) }
	from := time.Now().Add(-time.Duration(days) * 24 * time.Hour)

	availability, err := s.availabilityReport(ctx, user, days)
	if err != nil {
		return table, err
	}
	var problems, alerts, changes map[string]int
	type problemRow struct{ title, severity, device string }
	var recent []problemRow
	answering, total := 0, 0
	err = db.InTenant(ctx, s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'up') FROM devices`).Scan(&total, &answering); err != nil {
			return err
		}
		bySeverity := func(query string) (map[string]int, error) {
			rows, err := tx.Query(ctx, query, from)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := map[string]int{}
			for rows.Next() {
				var severity string
				var n int
				if err := rows.Scan(&severity, &n); err != nil {
					return nil, err
				}
				out[severity] = n
			}
			return out, rows.Err()
		}
		if problems, err = bySeverity(`SELECT severity, count(*)::int FROM problems WHERE first_seen > $1 AND state <> 'watching' GROUP BY 1`); err != nil {
			return err
		}
		if alerts, err = bySeverity(`SELECT severity, count(*)::int FROM alerts WHERE fired_at > $1 GROUP BY 1`); err != nil {
			return err
		}
		if changes, err = bySeverity(`SELECT 'all', count(*)::int FROM device_events WHERE at > $1 AND category = 'config' GROUP BY 1`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT p.title, p.severity, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, '')
			FROM problems p LEFT JOIN devices d ON d.id = p.device_id
			WHERE p.first_seen > $1 AND p.state <> 'watching'
			ORDER BY CASE p.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 ELSE 2 END, p.first_seen DESC LIMIT $2`, from, summaryProblems)
		if err != nil {
			return err
		}
		recent, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (problemRow, error) {
			var p problemRow
			return p, r.Scan(&p.title, &p.severity, &p.device)
		})
		return err
	})
	if err != nil {
		return table, err
	}
	severities := func(m map[string]int) (int, string) {
		n, parts := 0, []string{}
		for _, sev := range []string{"critical", "serious", "warning"} {
			n += m[sev]
			if m[sev] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", m[sev], sev))
			}
		}
		return n, strings.Join(parts, ", ")
	}

	period := fmt.Sprintf("Last %d days", days)
	add(period, "Devices monitored", strconv.Itoa(total))
	add(period, "Answering now", fmt.Sprintf("%d of %d", answering, total))
	sum, known := 0.0, 0
	type worst struct {
		name     string
		value    float64
		downtime float64
	}
	var below []worst
	for _, row := range availability.rows {
		v, err := strconv.ParseFloat(row[2], 64)
		if err != nil {
			continue
		}
		sum += v
		known++
		down, _ := strconv.ParseFloat(row[3], 64)
		if v < 99.995 && len(below) < summaryWorst { // rows come worst first
			below = append(below, worst{row[0], v, down})
		}
	}
	if known > 0 {
		add(period, "Average availability", percent(sum/float64(known)))
	}
	if n, detail := severities(problems); n > 0 {
		add(period, "Problems found", fmt.Sprintf("%d (%s)", n, detail))
	} else {
		add(period, "Problems found", "None")
	}
	if n, detail := severities(alerts); n > 0 {
		add(period, "Alerts raised", fmt.Sprintf("%d (%s)", n, detail))
	} else {
		add(period, "Alerts raised", "None")
	}
	add(period, "Configuration changes", strconv.Itoa(changes["all"]))

	for _, w := range below {
		add("Least available", w.name, fmt.Sprintf("%s, about %s down", percent(w.value), minutes(w.downtime)))
	}
	if known > 0 && len(below) == 0 {
		add("Least available", "Every device", "100%")
	}
	for _, p := range recent {
		where := p.device
		if where == "" {
			where = "Network"
		}
		add("Problems", p.title, strings.ToUpper(p.severity[:1])+p.severity[1:]+", "+where)
	}

	// A forecast is a nice extra, so the summary goes without it if metrics can't give one.
	capacity, _ := s.capacityReport(ctx, user, summaryAhead)
	shown := 0
	for _, row := range capacity.rows {
		forecast, err := strconv.ParseFloat(row[4], 64)
		if err != nil || forecast < summaryFullUse || shown >= summaryPorts {
			continue
		}
		shown++
		name := row[0] + " " + row[1]
		if row[2] != "" {
			name += " (" + row[2] + ")"
		}
		add("Filling up", name, fmt.Sprintf("%s%% used now, about %.0f%% in %d days", row[3], min(forecast, 999), summaryAhead))
	}
	return table, nil
}

// summaryText is the summary as a message, for Telegram or the body of an email.
func summaryText(table reportTable, title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", title)
	section := ""
	for _, row := range table.rows {
		if row[0] != section {
			section = row[0]
			fmt.Fprintf(&b, "\n%s\n", section)
		}
		fmt.Fprintf(&b, "• %s: %s\n", row[1], row[2])
	}
	return b.String()
}

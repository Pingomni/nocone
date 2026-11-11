package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// Custom reports are put together from a menu of columns, each worked out from the metrics already
// collected: one row per device or per port, for all devices, a group, or a chosen few. They are
// saved for the whole tenant, can be run for any period, and are sent on a schedule like the others.
// Someone limited to some devices sees only those, whoever saved the report.

const maxCustomReports = 100

// reportColumn is one column of the menu.
type reportColumn struct {
	ID       string `json:"id"`
	Level    string `json:"level"`
	Label    string `json:"label"`
	Help     string `json:"help"`
	decimals int
	// value works the column out for every row at once, keyed by device or port ID.
	value func(q *reportQueries) (map[string]float64, error)
}

// reportQueries runs metric queries for one report, each once.
type reportQueries struct {
	ctx      context.Context
	s        *Server
	selector string
	days     int
	ports    map[string]device.Port
	cache    map[string]map[string]float64
}

func (q *reportQueries) run(query, label string) (map[string]float64, error) {
	key := label + "|" + query
	if v, ok := q.cache[key]; ok {
		return v, nil
	}
	v, err := q.s.metrics.QueryVector(q.ctx, query, label)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errMetrics, err)
	}
	q.cache[key] = v
	return v, nil
}

// over fills a query's {selector} and [range] in.
func (q *reportQueries) over(template, label string) (map[string]float64, error) {
	query := strings.NewReplacer("{sel}", "{"+q.selector+"}", "[range]", fmt.Sprintf("[%dd]", q.days), "[range:5m]", fmt.Sprintf("[%dd:5m]", q.days)).Replace(template)
	return q.run(query, label)
}

func scale(m map[string]float64, f float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = v * f
	}
	return out
}

func both(a, b map[string]float64, f func(x, y float64) float64) map[string]float64 {
	out := map[string]float64{}
	for k, v := range a {
		out[k] = f(v, b[k])
	}
	for k, v := range b {
		if _, ok := out[k]; !ok {
			out[k] = f(0, v)
		}
	}
	return out
}

func deviceQuery(template string, factor float64) func(q *reportQueries) (map[string]float64, error) {
	return func(q *reportQueries) (map[string]float64, error) {
		v, err := q.over(template, "device")
		return scale(v, factor), err
	}
}

func portQuery(template string, factor float64) func(q *reportQueries) (map[string]float64, error) {
	return func(q *reportQueries) (map[string]float64, error) {
		v, err := q.over(template, "port")
		return scale(v, factor), err
	}
}

func portPair(in, out func(q *reportQueries) (map[string]float64, error), f func(x, y float64) float64) func(q *reportQueries) (map[string]float64, error) {
	return func(q *reportQueries) (map[string]float64, error) {
		a, err := in(q)
		if err != nil {
			return nil, err
		}
		b, err := out(q)
		if err != nil {
			return nil, err
		}
		return both(a, b, f), nil
	}
}

func sum(x, y float64) float64 { return x + y }

var (
	inPeak  = portQuery(`max_over_time(rate(nocone_port_in_octets_total{sel}[5m])[range:5m])`, 8/1e6)
	outPeak = portQuery(`max_over_time(rate(nocone_port_out_octets_total{sel}[5m])[range:5m])`, 8/1e6)
	in95    = portQuery(`quantile_over_time(0.95, rate(nocone_port_in_octets_total{sel}[5m])[range:5m])`, 8/1e6)
	out95   = portQuery(`quantile_over_time(0.95, rate(nocone_port_out_octets_total{sel}[5m])[range:5m])`, 8/1e6)
)

var reportColumns = []reportColumn{
	{ID: "availability", Level: "device", Label: "Availability %", Help: "Share of polls the device answered", decimals: 3,
		value: deviceQuery(`avg_over_time(nocone_device_up{sel}[range])`, 100)},
	{ID: "downtime", Level: "device", Label: "Downtime (min)", Help: "Estimated from poll results", decimals: 0,
		value: func(q *reportQueries) (map[string]float64, error) {
			up, err := q.over(`avg_over_time(nocone_device_up{sel}[range])`, "device")
			out := map[string]float64{}
			for k, v := range up {
				out[k] = (1 - v) * float64(q.days) * 1440
			}
			return out, err
		}},
	{ID: "latency_avg", Level: "device", Label: "Latency avg (ms)", Help: "Ping round trip", decimals: 1,
		value: deviceQuery(`avg_over_time(nocone_device_latency_ms{sel}[range])`, 1)},
	{ID: "latency_p95", Level: "device", Label: "Latency 95th (ms)", Help: "Ping round trip, 95th percentile", decimals: 1,
		value: deviceQuery(`quantile_over_time(0.95, nocone_device_latency_ms{sel}[range])`, 1)},
	{ID: "loss_avg", Level: "device", Label: "Packet loss avg %", Help: "Ping loss", decimals: 2,
		value: deviceQuery(`avg_over_time(nocone_device_ping_loss_percent{sel}[range])`, 1)},
	{ID: "cpu_avg", Level: "device", Label: "CPU avg %", decimals: 1,
		value: deviceQuery(`avg_over_time(nocone_device_cpu_percent{sel}[range])`, 1)},
	{ID: "cpu_max", Level: "device", Label: "CPU max %", decimals: 1,
		value: deviceQuery(`max_over_time(nocone_device_cpu_percent{sel}[range])`, 1)},
	{ID: "device_received", Level: "device", Label: "Received (GB)", Help: "All ports added up", decimals: 2,
		value: deviceQuery(`sum by (device) (increase(nocone_port_in_octets_total{sel}[range]))`, 1/1e9)},
	{ID: "device_sent", Level: "device", Label: "Sent (GB)", Help: "All ports added up", decimals: 2,
		value: deviceQuery(`sum by (device) (increase(nocone_port_out_octets_total{sel}[range]))`, 1/1e9)},
	{ID: "device_errors", Level: "device", Label: "Port errors", Help: "In and out, all ports", decimals: 0,
		value: func(q *reportQueries) (map[string]float64, error) {
			a, err := q.over(`sum by (device) (increase(nocone_port_in_errors_total{sel}[range]))`, "device")
			if err != nil {
				return nil, err
			}
			b, err := q.over(`sum by (device) (increase(nocone_port_out_errors_total{sel}[range]))`, "device")
			return both(a, b, sum), err
		}},

	{ID: "in_avg", Level: "port", Label: "In avg (Mbps)", decimals: 1},
	{ID: "out_avg", Level: "port", Label: "Out avg (Mbps)", decimals: 1},
	{ID: "in_peak", Level: "port", Label: "In peak (Mbps)", Help: "Highest 5-minute rate", decimals: 1, value: inPeak},
	{ID: "out_peak", Level: "port", Label: "Out peak (Mbps)", Help: "Highest 5-minute rate", decimals: 1, value: outPeak},
	{ID: "in_p95", Level: "port", Label: "In 95th (Mbps)", decimals: 1, value: in95},
	{ID: "out_p95", Level: "port", Label: "Out 95th (Mbps)", decimals: 1, value: out95},
	{ID: "billable_p95", Level: "port", Label: "Billable 95th (Mbps)", Help: "The higher of in and out", decimals: 1, value: portPair(in95, out95, math.Max)},
	{ID: "peak_use", Level: "port", Label: "Peak use %", Help: "Highest 5-minute rate against the port's speed", decimals: 1},
	{ID: "received", Level: "port", Label: "Received (GB)", decimals: 2, value: portQuery(`increase(nocone_port_in_octets_total{sel}[range])`, 1/1e9)},
	{ID: "sent", Level: "port", Label: "Sent (GB)", decimals: 2, value: portQuery(`increase(nocone_port_out_octets_total{sel}[range])`, 1/1e9)},
	{ID: "errors", Level: "port", Label: "Errors", Help: "In and out", decimals: 0,
		value: portPair(portQuery(`increase(nocone_port_in_errors_total{sel}[range])`, 1), portQuery(`increase(nocone_port_out_errors_total{sel}[range])`, 1), sum)},
	{ID: "discards", Level: "port", Label: "Discards", Help: "In and out", decimals: 0,
		value: portPair(portQuery(`increase(nocone_port_in_discards_total{sel}[range])`, 1), portQuery(`increase(nocone_port_out_discards_total{sel}[range])`, 1), sum)},
}

func init() {
	// Columns worked out from others are filled in here, where the others are known.
	perSecond := func(bytes func(q *reportQueries) (map[string]float64, error)) func(q *reportQueries) (map[string]float64, error) {
		return func(q *reportQueries) (map[string]float64, error) {
			v, err := bytes(q)
			return scale(v, 8/1e6/(float64(q.days)*86400)), err
		}
	}
	received := portQuery(`increase(nocone_port_in_octets_total{sel}[range])`, 1)
	sent := portQuery(`increase(nocone_port_out_octets_total{sel}[range])`, 1)
	for i := range reportColumns {
		c := &reportColumns[i]
		switch c.ID {
		case "in_avg":
			c.value = perSecond(received)
		case "out_avg":
			c.value = perSecond(sent)
		case "peak_use":
			c.value = func(q *reportQueries) (map[string]float64, error) {
				peak, err := portPair(inPeak, outPeak, math.Max)(q)
				if err != nil {
					return nil, err
				}
				out := map[string]float64{}
				for id, mbps := range peak {
					if p, ok := q.ports[id]; ok && p.SpeedBps > 0 {
						out[id] = mbps * 1e6 / float64(p.SpeedBps) * 100
					}
				}
				return out, nil
			}
		}
	}
}

func columnByID(id string) (reportColumn, bool) {
	for _, c := range reportColumns {
		if c.ID == id {
			return c, true
		}
	}
	return reportColumn{}, false
}

// CustomReport is a saved report.
type CustomReport struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Level     string   `json:"level"`
	Columns   []string `json:"columns"`
	GroupID   string   `json:"group_id"`
	DeviceIDs []string `json:"device_ids"`
	PortMatch string   `json:"port_match"`
	SortBy    string   `json:"sort_by"`
	SortDesc  bool     `json:"sort_desc"`
	Limit     int      `json:"limit"`
	Days      int      `json:"days"`
	CreatedBy string   `json:"created_by"`
}

var reportUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (c *CustomReport) validate() error {
	c.Name, c.PortMatch = strings.TrimSpace(c.Name), strings.TrimSpace(c.PortMatch)
	if c.Name == "" || len(c.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if c.Level != "device" && c.Level != "port" {
		return auth.FormError("Choose a row for each device or for each port.")
	}
	c.Columns = slices.Compact(c.Columns)
	if len(c.Columns) == 0 || len(c.Columns) > 20 {
		return auth.FormError("Choose between 1 and 20 columns.")
	}
	for _, id := range c.Columns {
		if col, ok := columnByID(id); !ok || col.Level != c.Level {
			return auth.FormError("A column doesn't fit this report: " + truncateName(id) + ".")
		}
	}
	if c.SortBy != "" && c.SortBy != "name" && !slices.Contains(c.Columns, c.SortBy) {
		return auth.FormError("Sort by one of the report's columns.")
	}
	if c.GroupID != "" && !reportUUID.MatchString(c.GroupID) {
		return auth.FormError("That device group doesn't exist.")
	}
	c.DeviceIDs = slices.Compact(slices.Sorted(slices.Values(c.DeviceIDs)))
	if c.DeviceIDs == nil {
		c.DeviceIDs = []string{} // stored as an empty list, never as nothing
	}
	if len(c.DeviceIDs) > 500 {
		return auth.FormError("Choose at most 500 devices, or a device group.")
	}
	for _, id := range c.DeviceIDs {
		if !reportUUID.MatchString(id) {
			return auth.FormError("A device doesn't exist.")
		}
	}
	if len(c.PortMatch) > 100 {
		return auth.FormError("The port filter is too long.")
	}
	if c.Limit == 0 {
		c.Limit = 500
	}
	if c.Limit < 1 || c.Limit > 5000 {
		return auth.FormError("Show between 1 and 5000 rows.")
	}
	if c.Days == 0 {
		c.Days = 30
	}
	if c.Days < 1 || c.Days > 400 {
		return auth.FormError("The period must be between 1 and 400 days.")
	}
	return nil
}

func truncateName(s string) string {
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

// groupMembers returns the devices of a group, through the user's own view of the database.
func (s *Server) groupMembers(ctx context.Context, tenantID, groupID string) (map[string]bool, error) {
	out := map[string]bool{}
	err := db.InTenant(ctx, s.dbPool(), tenantID, func(tx pgx.Tx) error {
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_groups WHERE id = $1)`, groupID).Scan(&known); err != nil {
			return err
		}
		if !known {
			return auth.FormError("That device group doesn't exist.")
		}
		rows, err := tx.Query(ctx, `SELECT device_id::text FROM device_group_members WHERE group_id = $1`, groupID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out[id] = true
		}
		return rows.Err()
	})
	return out, err
}

// runCustomReport builds a custom report for a user over a number of days.
func (s *Server) runCustomReport(ctx context.Context, user auth.User, r CustomReport, days int) (reportTable, error) {
	devices, selector, err := s.reportScope(ctx, user)
	if err != nil {
		return reportTable{}, err
	}
	// Which of the devices the user may see the report covers.
	keep := map[string]bool{}
	for _, d := range devices {
		keep[d.ID] = true
	}
	if r.GroupID != "" {
		members, err := s.groupMembers(ctx, user.TenantID, r.GroupID)
		if err != nil {
			return reportTable{}, err
		}
		for id := range keep {
			if !members[id] {
				delete(keep, id)
			}
		}
	}
	if len(r.DeviceIDs) > 0 {
		chosen := map[string]bool{}
		for _, id := range r.DeviceIDs {
			chosen[id] = true
		}
		for id := range keep {
			if !chosen[id] {
				delete(keep, id)
			}
		}
	}
	columns := []string{}
	if r.Level == "device" {
		columns = append(columns, "Device", "Address")
	} else {
		columns = append(columns, "Device", "Port", "Description", "Speed (Mbps)")
	}
	if len(keep) == 0 {
		for _, id := range r.Columns {
			col, _ := columnByID(id)
			columns = append(columns, col.Label)
		}
		return reportTable{columns: columns, rows: [][]string{}}, nil
	}
	// Narrowing the metric query to the chosen devices keeps it small; with every visible device
	// the tenant's own selector already says it.
	if len(keep) < len(devices) {
		ids := make([]string, 0, len(keep))
		for id := range keep {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		selector = fmt.Sprintf(`tenant="%s",device=~"%s"`, user.TenantID, strings.Join(ids, "|"))
	}
	q := &reportQueries{ctx: ctx, s: s, selector: selector, days: days, cache: map[string]map[string]float64{}}
	type row struct {
		id    string
		fixed []string
	}
	var rows []row
	if r.Level == "device" {
		for _, d := range devices {
			if keep[d.ID] {
				rows = append(rows, row{d.ID, []string{deviceLabel(d), d.Host}})
			}
		}
	} else {
		if q.ports, err = s.portsByID(ctx, user.TenantID); err != nil {
			return reportTable{}, err
		}
		match := strings.ToLower(r.PortMatch)
		for id, p := range q.ports {
			if !keep[p.DeviceID] {
				continue
			}
			if match != "" && !strings.Contains(strings.ToLower(p.Name), match) && !strings.Contains(strings.ToLower(p.Alias), match) {
				continue
			}
			speed := ""
			if p.SpeedBps > 0 {
				speed = strconv.FormatFloat(float64(p.SpeedBps)/1e6, 'f', -1, 64)
			}
			rows = append(rows, row{id, []string{p.DeviceName, p.Name, p.Alias, speed}})
		}
	}
	values := make([]map[string]float64, len(r.Columns))
	decimals := make([]int, len(r.Columns))
	for i, id := range r.Columns {
		col, _ := columnByID(id)
		columns = append(columns, col.Label)
		decimals[i] = col.decimals
		if values[i], err = col.value(q); err != nil {
			return reportTable{}, err
		}
	}
	// Sort on the chosen column, rows with no figure last, then by name.
	sortAt := -1
	for i, id := range r.Columns {
		if id == r.SortBy {
			sortAt = i
		}
	}
	sort.SliceStable(rows, func(a, b int) bool {
		if sortAt >= 0 {
			va, okA := values[sortAt][rows[a].id]
			vb, okB := values[sortAt][rows[b].id]
			if okA != okB {
				return okA
			}
			if okA && va != vb {
				return (va > vb) == r.SortDesc
			}
		}
		return strings.Join(rows[a].fixed, " ") < strings.Join(rows[b].fixed, " ")
	})
	if r.SortBy == "name" && r.SortDesc {
		slices.Reverse(rows)
	}
	if len(rows) > r.Limit {
		rows = rows[:r.Limit]
	}
	out := make([][]string, 0, len(rows))
	for _, item := range rows {
		cells := append([]string{}, item.fixed...)
		for i := range r.Columns {
			v, ok := values[i][item.id]
			if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
				cells = append(cells, "")
				continue
			}
			cells = append(cells, strconv.FormatFloat(v, 'f', decimals[i], 64))
		}
		out = append(out, cells)
	}
	return reportTable{columns: columns, rows: out}, nil
}

func (s *Server) customReportRoutes(r chi.Router) {
	r.Get("/reports/custom", s.handleListCustomReports)
	r.Post("/reports/custom/run", s.handleRunUnsavedReport)
	r.With(validParam("reportID")).Get("/reports/custom/{reportID}", s.handleRunCustomReport)
	manage := r.With(requirePermission(auth.PermReportsManage))
	manage.Post("/reports/custom", s.handleSaveCustomReport)
	manage.With(validParam("reportID")).Put("/reports/custom/{reportID}", s.handleSaveCustomReport)
	manage.With(validParam("reportID")).Delete("/reports/custom/{reportID}", s.handleDeleteCustomReport)
}

func (s *Server) loadCustomReport(ctx context.Context, tenantID, id string) (CustomReport, error) {
	var c CustomReport
	err := db.InTenant(ctx, s.dbPool(), tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id::text, name, level, columns, COALESCE(group_id::text, ''), device_ids::text[], port_match, sort_by, sort_desc, row_limit, days, created_by
			FROM custom_reports WHERE id = $1`, id).
			Scan(&c.ID, &c.Name, &c.Level, &c.Columns, &c.GroupID, &c.DeviceIDs, &c.PortMatch, &c.SortBy, &c.SortDesc, &c.Limit, &c.Days, &c.CreatedBy)
	})
	return c, err
}

func (s *Server) handleListCustomReports(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Reports []CustomReport `json:"reports"`
		Columns []reportColumn `json:"columns"`
	}{Reports: []CustomReport{}, Columns: reportColumns}
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT id::text, name, level, columns, COALESCE(group_id::text, ''), device_ids::text[], port_match, sort_by, sort_desc, row_limit, days, created_by
			FROM custom_reports ORDER BY lower(name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c CustomReport
			if err := rows.Scan(&c.ID, &c.Name, &c.Level, &c.Columns, &c.GroupID, &c.DeviceIDs, &c.PortMatch, &c.SortBy, &c.SortDesc, &c.Limit, &c.Days, &c.CreatedBy); err != nil {
				return err
			}
			out.Reports = append(out.Reports, c)
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, "list custom reports", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) writeReport(w http.ResponseWriter, r *http.Request, name string, table reportTable, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, errMetrics):
		slog.Error("report", "report", name, "error", err)
		writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
		return
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
		return
	case err != nil:
		s.fail(w, "build report", err)
		return
	}
	if r.URL.Query().Get("format") != "csv" {
		writeJSON(w, http.StatusOK, map[string]any{"columns": table.columns, "rows": table.rows})
		return
	}
	file := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
			return c
		}
		return '-'
	}, name)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, file, time.Now().UTC().Format("2006-01-02")))
	if err := writeCSV(w, table); err != nil {
		slog.Debug("write report", "error", err)
	}
}

// customDays is the period asked for, or the report's own.
func customDays(r *http.Request, own int) int {
	if days, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && days >= 1 && days <= 400 {
		return days
	}
	return own
}

func (s *Server) handleRunCustomReport(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	c, err := s.loadCustomReport(r.Context(), user.TenantID, chi.URLParam(r, "reportID"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err != nil {
		s.fail(w, "read custom report", err)
		return
	}
	table, err := s.runCustomReport(r.Context(), user, c, customDays(r, c.Days))
	s.writeReport(w, r, c.Name, table, err)
}

// handleRunUnsavedReport runs a report as it is being put together, before it is saved.
func (s *Server) handleRunUnsavedReport(w http.ResponseWriter, r *http.Request) {
	var c CustomReport
	if !decodeJSON(w, r, &c) {
		return
	}
	if c.Name == "" {
		c.Name = "Report"
	}
	if err := c.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	table, err := s.runCustomReport(r.Context(), userFrom(r.Context()), c, customDays(r, c.Days))
	s.writeReport(w, r, c.Name, table, err)
}

func (s *Server) handleSaveCustomReport(w http.ResponseWriter, r *http.Request) {
	var c CustomReport
	if !decodeJSON(w, r, &c) {
		return
	}
	if err := c.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "reportID")
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		if c.GroupID != "" {
			var known bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM device_groups WHERE id = $1)`, c.GroupID).Scan(&known); err != nil {
				return err
			}
			if !known {
				return auth.FormError("That device group doesn't exist.")
			}
		}
		verb := "custom_report.update"
		if id == "" {
			verb = "custom_report.create"
			var count int
			if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM custom_reports`).Scan(&count); err != nil {
				return err
			}
			if count >= maxCustomReports {
				return auth.FormError(fmt.Sprintf("You can have at most %d saved reports.", maxCustomReports))
			}
			if err := tx.QueryRow(r.Context(), `
				INSERT INTO custom_reports (tenant_id, name, level, columns, group_id, device_ids, port_match, sort_by, sort_desc, row_limit, days, created_by)
				VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid, $6::uuid[], $7, $8, $9, $10, $11, $12) RETURNING id::text`,
				user.TenantID, c.Name, c.Level, c.Columns, c.GroupID, c.DeviceIDs, c.PortMatch, c.SortBy, c.SortDesc, c.Limit, c.Days, user.Username).Scan(&id); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(r.Context(), `
				UPDATE custom_reports SET name = $2, level = $3, columns = $4, group_id = NULLIF($5, '')::uuid, device_ids = $6::uuid[], port_match = $7,
					sort_by = $8, sort_desc = $9, row_limit = $10, days = $11 WHERE id = $1`,
				id, c.Name, c.Level, c.Columns, c.GroupID, c.DeviceIDs, c.PortMatch, c.SortBy, c.SortDesc, c.Limit, c.Days)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, verb, c.Name, clientOf(r).IP,
			map[string]any{"level": c.Level, "columns": c.Columns, "group": c.GroupID, "devices": len(c.DeviceIDs)})
	})
	var form auth.FormError
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.As(err, &pg) && pg.Code == "23505":
		writeError(w, http.StatusBadRequest, "Another report already has that name.")
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "Not found.")
	case err != nil:
		s.fail(w, "save custom report", err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handleDeleteCustomReport(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(r.Context(), `DELETE FROM custom_reports WHERE id = $1 RETURNING name`, chi.URLParam(r, "reportID")).Scan(&name); err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "custom_report.delete", name, clientOf(r).IP, nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err != nil {
		s.fail(w, "delete custom report", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

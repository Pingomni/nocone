package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
)

// reportScope is what a user may see: everything in the tenant, or their device groups.
func (s *Server) reportScope(ctx context.Context, user auth.User) ([]device.Device, string, error) {
	devices, err := s.devices.List(ctx, user.TenantID)
	if err != nil {
		return nil, "", err
	}
	selector := fmt.Sprintf(`tenant="%s"`, user.TenantID)
	if user.Scoped {
		ids := make([]string, len(devices))
		for i, d := range devices {
			ids[i] = d.ID
		}
		selector += fmt.Sprintf(`,device=~"%s"`, strings.Join(ids, "|"))
	}
	return devices, selector, nil
}

func reportDays(r *http.Request) int {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > 400 {
		return 30
	}
	return days
}

func deviceLabel(d device.Device) string {
	for _, name := range []string{d.DisplayName, d.SysName} {
		if name != "" {
			return name
		}
	}
	return d.Host
}

// reportTable is a report's content.
type reportTable struct {
	columns []string
	rows    [][]string
}

// errMetrics means the metric store couldn't answer, as opposed to a problem in the database.
var errMetrics = errors.New("metrics are unavailable")

// writeCSV writes a report. Cells that a spreadsheet would run as a formula are prefixed, because
// device names and descriptions come from the network.
func writeCSV(w io.Writer, table reportTable) error {
	out := csv.NewWriter(w)
	if err := out.Write(table.columns); err != nil {
		return err
	}
	for _, row := range table.rows {
		safe := make([]string, len(row))
		for i, cell := range row {
			if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
				if _, err := strconv.ParseFloat(cell, 64); err != nil {
					cell = "'" + cell
				}
			}
			safe[i] = cell
		}
		if err := out.Write(safe); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// buildReport makes one of the named reports.
func (s *Server) buildReport(ctx context.Context, user auth.User, name string, days int) (reportTable, error) {
	switch name {
	case "availability":
		return s.availabilityReport(ctx, user, days)
	case "capacity":
		return s.capacityReport(ctx, user, days)
	case "billing":
		return s.billingReport(ctx, user, days)
	case "summary":
		return s.summaryReport(ctx, user, days)
	}
	return reportTable{}, fmt.Errorf("unknown report %q", name)
}

func (s *Server) handleReport(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		table, err := s.buildReport(r.Context(), userFrom(r.Context()), name, reportDays(r))
		if errors.Is(err, errMetrics) {
			slog.Error("report", "report", name, "error", err)
			writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
			return
		}
		if err != nil {
			s.fail(w, "build report", err)
			return
		}
		if r.URL.Query().Get("format") != "csv" {
			writeJSON(w, http.StatusOK, map[string]any{"columns": table.columns, "rows": table.rows})
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="nocone-%s-%s.csv"`, name, time.Now().UTC().Format("2006-01-02")))
		if err := writeCSV(w, table); err != nil {
			slog.Debug("write report", "error", err)
		}
	}
}

func (s *Server) availabilityReport(ctx context.Context, user auth.User, days int) (reportTable, error) {
	devices, selector, err := s.reportScope(ctx, user)
	if err != nil {
		return reportTable{}, err
	}
	values, err := s.metrics.QueryVector(ctx, fmt.Sprintf(`avg_over_time(nocone_device_up{%s}[%dd])`, selector, days), "device")
	if err != nil {
		return reportTable{}, fmt.Errorf("%w: %v", errMetrics, err)
	}
	rows := make([][]string, 0, len(devices))
	sort.Slice(devices, func(a, b int) bool { return values[devices[a].ID] < values[devices[b].ID] })
	for _, d := range devices {
		value, known := values[d.ID]
		availability, downtime := "No data", ""
		if known {
			availability = fmt.Sprintf("%.3f", value*100)
			downtime = fmt.Sprintf("%.0f", (1-value)*float64(days)*24*60)
		}
		rows = append(rows, []string{deviceLabel(d), d.Host, availability, downtime})
	}
	return reportTable{[]string{"Device", "Address", "Availability %", "Estimated downtime (min)"}, rows}, nil
}

// portsByID lists ports over the visible devices, keyed by ID.
func (s *Server) portsByID(ctx context.Context, tenantID string) (map[string]device.Port, error) {
	ports, err := s.devices.AllPorts(ctx, tenantID, device.PortFilter{Limit: 100000})
	if err != nil {
		return nil, err
	}
	out := make(map[string]device.Port, len(ports))
	for _, p := range ports {
		out[p.ID] = p
	}
	return out, nil
}

func (s *Server) capacityReport(ctx context.Context, user auth.User, days int) (reportTable, error) {
	_, selector, err := s.reportScope(ctx, user)
	if err != nil {
		return reportTable{}, err
	}
	ports, err := s.portsByID(ctx, user.TenantID)
	if err != nil {
		return reportTable{}, err
	}
	// A straight line through hourly peaks, projected ahead. A simple estimate, so it's labelled as one.
	query := func(metric string) string {
		return fmt.Sprintf(`predict_linear(max_over_time(rate(%s{%s}[5m])[1h:5m])[14d:1h], %d) * 8`, metric, selector, days*86400)
	}
	in, err := s.metrics.QueryVector(ctx, query("nocone_port_in_octets_total"), "port")
	if err != nil {
		return reportTable{}, fmt.Errorf("%w: %v", errMetrics, err)
	}
	out, err := s.metrics.QueryVector(ctx, query("nocone_port_out_octets_total"), "port")
	if err != nil {
		return reportTable{}, fmt.Errorf("%w: %v", errMetrics, err)
	}
	type row struct {
		port      device.Port
		predicted float64
	}
	var list []row
	for id, p := range ports {
		predicted := max(in[id], out[id])
		if p.SpeedBps > 0 && predicted > 0 {
			list = append(list, row{p, predicted / float64(p.SpeedBps) * 100})
		}
	}
	sort.Slice(list, func(a, b int) bool { return list[a].predicted > list[b].predicted })
	rows := make([][]string, 0, min(len(list), 200))
	for _, item := range list[:min(len(list), 200)] {
		now := max(item.port.InBps, item.port.OutBps) / float64(item.port.SpeedBps) * 100
		rows = append(rows, []string{item.port.DeviceName, item.port.Name, item.port.Alias, fmt.Sprintf("%.1f", now), fmt.Sprintf("%.1f", item.predicted)})
	}
	return reportTable{[]string{"Device", "Port", "Description", "Use now %", fmt.Sprintf("Forecast use in %d days %%", days)}, rows}, nil
}

func (s *Server) billingReport(ctx context.Context, user auth.User, days int) (reportTable, error) {
	_, selector, err := s.reportScope(ctx, user)
	if err != nil {
		return reportTable{}, err
	}
	ports, err := s.portsByID(ctx, user.TenantID)
	if err != nil {
		return reportTable{}, err
	}
	percentile := func(metric string) string {
		return fmt.Sprintf(`quantile_over_time(0.95, rate(%s{%s}[5m])[%dd:5m]) * 8`, metric, selector, days)
	}
	total := func(metric string) string {
		return fmt.Sprintf(`increase(%s{%s}[%dd])`, metric, selector, days)
	}
	results := make([]map[string]float64, 4)
	for i, q := range []string{percentile("nocone_port_in_octets_total"), percentile("nocone_port_out_octets_total"), total("nocone_port_in_octets_total"), total("nocone_port_out_octets_total")} {
		if results[i], err = s.metrics.QueryVector(ctx, q, "port"); err != nil {
			return reportTable{}, fmt.Errorf("%w: %v", errMetrics, err)
		}
	}
	rows := [][]string{}
	for id, p := range ports {
		if results[2][id] == 0 && results[3][id] == 0 {
			continue
		}
		rows = append(rows, []string{p.DeviceName, p.Name, p.Alias,
			fmt.Sprintf("%.1f", results[0][id]/1e6), fmt.Sprintf("%.1f", results[1][id]/1e6),
			fmt.Sprintf("%.1f", max(results[0][id], results[1][id])/1e6),
			fmt.Sprintf("%.2f", results[2][id]/1e9), fmt.Sprintf("%.2f", results[3][id]/1e9)})
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a][0]+rows[a][1] < rows[b][0]+rows[b][1] })
	return reportTable{[]string{"Device", "Port", "Description", "95th in (Mbps)", "95th out (Mbps)", "Billable 95th (Mbps)", "Received (GB)", "Sent (GB)"}, rows}, nil
}

// handleAuditExport streams the audit log as JSON lines, oldest first, for shipping to a SIEM.
// Passing the last ID seen as ?after picks up where the previous export stopped.
func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil {
		after = 0
	}
	entries, err := s.auth.ExportAudit(r.Context(), userFrom(r.Context()).TenantID, after, 10000)
	if err != nil {
		accountError(w, "export audit log", err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return
		}
	}
}

package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/device"
)

func (s *Server) reportScope(w http.ResponseWriter, r *http.Request) ([]device.Device, string, bool) {
	user := userFrom(r.Context())
	devices, err := s.devices.List(r.Context(), user.TenantID)
	if err != nil {
		s.fail(w, "list devices", err)
		return nil, "", false
	}
	selector := fmt.Sprintf(`tenant="%s"`, user.TenantID)
	if user.Scoped {
		ids := make([]string, len(devices))
		for i, d := range devices {
			ids[i] = d.ID
		}
		selector += fmt.Sprintf(`,device=~"%s"`, strings.Join(ids, "|"))
	}
	return devices, selector, true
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

// writeReport sends rows as JSON, or as CSV with ?format=csv. CSV cells that a spreadsheet would run as a
// formula are prefixed, because device names and descriptions come from the network.
func writeReport(w http.ResponseWriter, r *http.Request, name string, columns []string, rows [][]string) {
	if r.URL.Query().Get("format") != "csv" {
		writeJSON(w, http.StatusOK, map[string]any{"columns": columns, "rows": rows})
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="nocone-%s-%s.csv"`, name, time.Now().UTC().Format("2006-01-02")))
	out := csv.NewWriter(w)
	if err := out.Write(columns); err != nil {
		return
	}
	for _, row := range rows {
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
			return
		}
	}
	out.Flush()
}

func (s *Server) handleAvailabilityReport(w http.ResponseWriter, r *http.Request) {
	devices, selector, ok := s.reportScope(w, r)
	if !ok {
		return
	}
	days := reportDays(r)
	values, err := s.metrics.QueryVector(r.Context(), fmt.Sprintf(`avg_over_time(nocone_device_up{%s}[%dd])`, selector, days), "device")
	if err != nil {
		slog.Error("availability report", "error", err)
		writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
		return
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
	writeReport(w, r, "availability", []string{"Device", "Address", "Availability %", "Estimated downtime (min)"}, rows)
}

// portRows lists ports over the visible devices, keyed by ID.
func (s *Server) portsByID(r *http.Request) (map[string]device.Port, error) {
	ports, err := s.devices.AllPorts(r.Context(), userFrom(r.Context()).TenantID, device.PortFilter{Limit: 100000})
	if err != nil {
		return nil, err
	}
	out := make(map[string]device.Port, len(ports))
	for _, p := range ports {
		out[p.ID] = p
	}
	return out, nil
}

func (s *Server) handleCapacityReport(w http.ResponseWriter, r *http.Request) {
	_, selector, ok := s.reportScope(w, r)
	if !ok {
		return
	}
	ports, err := s.portsByID(r)
	if err != nil {
		s.fail(w, "list ports", err)
		return
	}
	days := reportDays(r)
	// A straight line through hourly peaks, projected ahead. A simple estimate, so it's labelled as one.
	query := func(metric string) string {
		return fmt.Sprintf(`predict_linear(max_over_time(rate(%s{%s}[5m])[1h:5m])[14d:1h], %d) * 8`, metric, selector, days*86400)
	}
	in, err := s.metrics.QueryVector(r.Context(), query("nocone_port_in_octets_total"), "port")
	if err != nil {
		slog.Error("capacity report", "error", err)
		writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
		return
	}
	out, err := s.metrics.QueryVector(r.Context(), query("nocone_port_out_octets_total"), "port")
	if err != nil {
		slog.Error("capacity report", "error", err)
		writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
		return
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
	writeReport(w, r, "capacity", []string{"Device", "Port", "Description", "Use now %", fmt.Sprintf("Forecast use in %d days %%", days)}, rows)
}

func (s *Server) handleBillingReport(w http.ResponseWriter, r *http.Request) {
	_, selector, ok := s.reportScope(w, r)
	if !ok {
		return
	}
	ports, err := s.portsByID(r)
	if err != nil {
		s.fail(w, "list ports", err)
		return
	}
	days := reportDays(r)
	percentile := func(metric string) string {
		return fmt.Sprintf(`quantile_over_time(0.95, rate(%s{%s}[5m])[%dd:5m]) * 8`, metric, selector, days)
	}
	total := func(metric string) string {
		return fmt.Sprintf(`increase(%s{%s}[%dd])`, metric, selector, days)
	}
	results := make([]map[string]float64, 4)
	for i, q := range []string{percentile("nocone_port_in_octets_total"), percentile("nocone_port_out_octets_total"), total("nocone_port_in_octets_total"), total("nocone_port_out_octets_total")} {
		if results[i], err = s.metrics.QueryVector(r.Context(), q, "port"); err != nil {
			slog.Error("billing report", "error", err)
			writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
			return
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
	writeReport(w, r, "billing", []string{"Device", "Port", "Description", "95th in (Mbps)", "95th out (Mbps)", "Billable 95th (Mbps)", "Received (GB)", "Sent (GB)"}, rows)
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

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// The monthly report is a document for one calendar month with a page for each device: how much it
// was up and when it wasn't, how it answered, how hard it worked, what its ports carried, what its
// sensors read, and what went wrong or changed. It is made as one self-contained page that prints
// well, so it can be read in a browser, saved as a PDF from there, or sent as a file.

const (
	// monthlyMaxDevices keeps one document to a size a browser and a mailbox can take.
	monthlyMaxDevices  = 300
	monthlyMaxPorts    = 15
	monthlyMaxReadings = 40
	monthlyMaxRows     = 25
)

type monthlyOutage struct {
	Start, End time.Time
	// Open means the device was still down when the month, or the report, ended.
	Open bool
}

type monthlyPort struct {
	Name, Alias       string
	SpeedBps          int64
	Up                bool
	InBytes, OutBytes float64
	InPeak, OutPeak   float64 // bits per second
	In95, Out95       float64
	Errors, Discards  float64
}

// Total is what the port carried both ways, for ordering.
func (p monthlyPort) Total() float64 { return p.InBytes + p.OutBytes }

// PeakUse is the highest rate against the port's speed, in percent, or nil without a speed.
func (p monthlyPort) PeakUse() *float64 {
	if p.SpeedBps <= 0 {
		return nil
	}
	v := math.Max(p.InPeak, p.OutPeak) / float64(p.SpeedBps) * 100
	return &v
}

type monthlyReading struct {
	Group, Name, Unit string
	Min, Avg, Max     *float64
	Now               *float64
	State             string
}

type monthlyIncident struct {
	Severity, Text string
	Start          time.Time
	End            *time.Time
}

type monthlyEvent struct {
	At             time.Time
	Severity, Text string
}

type monthlyDevice struct {
	Device device.Device
	Name   string
	// Since is when the device was added, when that was during the month: the figures cover the
	// time from then on.
	Since *time.Time

	Availability *float64 // percent
	Downtime     time.Duration
	Outages      []monthlyOutage
	Restarts     int
	// DayUp is the share of each day the device answered, 0 to 1, nil where nothing was recorded.
	DayUp []*float64

	LatencyAvg, LatencyP95, LatencyMax, Loss *float64
	CPUAvg, CPUMax                           *float64
	DayCPU                                   []*float64 // each day's highest
	InBytes, OutBytes                        *float64
	DayBytes                                 []*float64

	Ports                []monthlyPort
	PortsTotal, PortsUp  int
	PortsHidden          int
	Readings             []monthlyReading
	readingIDs           []string // the entity behind each reading, until they are ordered
	ReadingsHidden       int
	Faults               []monthlyReading
	Tunnels, TunnelsDown int
	TunnelsDownNames     []string

	Alerts, Problems             []monthlyIncident
	AlertsHidden, ProblemsHidden int
	AlertCount, ProblemCount     int
	Changes                      []monthlyEvent
	ChangesHidden                int
	EventCounts                  map[string]int
}

type monthlyReport struct {
	Brand string
	// Logo is the installation's own logo as a data address, since the page stands alone. Empty
	// shows the product's mark.
	Logo       template.URL
	Month      time.Time
	Start, End time.Time // End is the month's end, or now for the month in progress
	Partial    bool
	Zone       *time.Location
	Made       time.Time
	Days       []time.Time
	Devices    []*monthlyDevice
	// Later are the devices added after the month ended, which it has nothing to say about.
	Later []monthlyLater
	// NoMetrics means graph history couldn't be read, so the figures that come from it are missing.
	NoMetrics bool
}

type monthlyLater struct {
	Name, Host string
	Added      time.Time
}

// monthlyScope is what a report covers.
type monthlyScope struct {
	DeviceID string
	GroupID  string
}

var errTooManyDevices = auth.FormError(fmt.Sprintf("A monthly report holds up to %d devices. Choose a device group or a single device.", monthlyMaxDevices))

// parseMonth reads "2026-11" in a time zone. An empty month means the last one that ended.
func parseMonth(text string, zone *time.Location, now time.Time) (time.Time, error) {
	now = now.In(zone)
	if text == "" {
		return time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, zone), nil
	}
	month, err := time.ParseInLocation("2006-01", text, zone)
	if err != nil || month.Year() < 2000 || month.After(now) {
		return time.Time{}, auth.FormError("Choose a month that has started, as 2026-11.")
	}
	return month, nil
}

func (s *Server) buildMonthly(ctx context.Context, user auth.User, scope monthlyScope, month time.Time, now time.Time) (*monthlyReport, error) {
	zone := month.Location()
	rep := &monthlyReport{Brand: branding.Name(), Month: month, Start: month, End: month.AddDate(0, 1, 0), Zone: zone, Made: now.In(zone)}
	if rep.End.After(now) {
		rep.End, rep.Partial = now, true
	}
	if branding.Current().HasLogo {
		// A report without its logo is still the report, so a failed read is only logged.
		if data, kind, err := branding.Logo(ctx, s.dbPool()); err != nil {
			slog.Warn("read logo for report", "error", err)
		} else if len(data) > 0 && kind != "" {
			rep.Logo = template.URL("data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data))
		}
	}
	for d := month; d.Before(month.AddDate(0, 1, 0)); d = d.AddDate(0, 0, 1) {
		rep.Days = append(rep.Days, d)
	}

	devices, selector, err := s.reportScope(ctx, user)
	if err != nil {
		return nil, err
	}
	whole := true
	if scope.DeviceID != "" || scope.GroupID != "" {
		whole = false
		keep := map[string]bool{scope.DeviceID: true}
		if scope.GroupID != "" {
			if keep, err = s.groupMembers(ctx, user.TenantID, scope.GroupID); err != nil {
				return nil, err
			}
		}
		chosen := devices[:0:0]
		for _, d := range devices {
			if keep[d.ID] {
				chosen = append(chosen, d)
			}
		}
		devices = chosen
	}
	if len(devices) == 0 {
		return nil, auth.FormError("There are no devices to report on.")
	}
	if len(devices) > monthlyMaxDevices {
		return nil, errTooManyDevices
	}
	sort.SliceStable(devices, func(i, j int) bool {
		return strings.ToLower(deviceLabel(devices[i])) < strings.ToLower(deviceLabel(devices[j]))
	})
	byID := map[string]*monthlyDevice{}
	ids := make([]string, 0, len(devices))
	for _, d := range devices {
		if !d.CreatedAt.Before(rep.End) {
			rep.Later = append(rep.Later, monthlyLater{Name: deviceLabel(d), Host: d.Host, Added: d.CreatedAt})
			continue
		}
		md := &monthlyDevice{Device: d, Name: deviceLabel(d), EventCounts: map[string]int{},
			DayUp: make([]*float64, len(rep.Days)), DayCPU: make([]*float64, len(rep.Days)), DayBytes: make([]*float64, len(rep.Days))}
		if d.CreatedAt.After(rep.Start) {
			added := d.CreatedAt
			md.Since = &added
		}
		rep.Devices = append(rep.Devices, md)
		byID[d.ID] = md
		ids = append(ids, d.ID)
	}
	if len(rep.Devices) == 0 {
		if len(rep.Later) == 1 {
			return nil, auth.FormError(fmt.Sprintf("%s was added on %s, so there is nothing to report for %s.", rep.Later[0].Name, rep.Later[0].Added.In(zone).Format("2 January 2006"), month.Format("January 2006")))
		}
		return nil, auth.FormError(fmt.Sprintf("These devices were added after %s, so there is nothing to report for it.", month.Format("January 2006")))
	}
	if !whole {
		selector = fmt.Sprintf(`tenant="%s",device=~"%s"`, user.TenantID, strings.Join(ids, "|"))
	}

	if err := s.monthlyRecords(ctx, user.TenantID, rep, byID); err != nil {
		return nil, err
	}
	if s.metrics == nil || !rep.End.After(rep.Start) {
		rep.NoMetrics = s.metrics == nil
	} else if err := s.monthlyMetrics(ctx, user.TenantID, selector, rep, byID); err != nil {
		// The records are still worth having when graph history can't be read.
		slog.Warn("monthly report without graph history", "error", err)
		rep.NoMetrics = true
	}
	for _, md := range rep.Devices {
		md.finish(rep)
	}
	return rep, nil
}

// monthlyRecords fills in what the database holds: readings as they stand, alerts, problems, events.
func (s *Server) monthlyRecords(ctx context.Context, tenantID string, rep *monthlyReport, byID map[string]*monthlyDevice) error {
	type downEvent struct {
		at   time.Time
		down bool
	}
	downs := map[string][]downEvent{}
	err := db.InTenant(ctx, s.dbPool(), tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT device_id::text, severity, message, COALESCE(fired_at, started_at), resolved_at FROM alerts
			WHERE fired_at IS NOT NULL AND fired_at < $2 AND (resolved_at IS NULL OR resolved_at >= $1) ORDER BY fired_at`, rep.Start, rep.End)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var in monthlyIncident
			if err := rows.Scan(&id, &in.Severity, &in.Text, &in.Start, &in.End); err != nil {
				rows.Close()
				return err
			}
			if md := byID[id]; md != nil {
				md.AlertCount++
				if len(md.Alerts) < monthlyMaxRows {
					md.Alerts = append(md.Alerts, in)
				}
			}
		}
		if rows.Close(); rows.Err() != nil {
			return rows.Err()
		}

		rows, err = tx.Query(ctx, `
			SELECT device_id::text, severity, title, COALESCE(opened_at, first_seen), resolved_at FROM problems
			WHERE device_id IS NOT NULL AND state <> 'watching' AND first_seen < $2 AND (resolved_at IS NULL OR resolved_at >= $1) ORDER BY first_seen`, rep.Start, rep.End)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var in monthlyIncident
			if err := rows.Scan(&id, &in.Severity, &in.Text, &in.Start, &in.End); err != nil {
				rows.Close()
				return err
			}
			if md := byID[id]; md != nil {
				md.ProblemCount++
				if len(md.Problems) < monthlyMaxRows {
					md.Problems = append(md.Problems, in)
				}
			}
		}
		if rows.Close(); rows.Err() != nil {
			return rows.Err()
		}

		rows, err = tx.Query(ctx, `SELECT device_id::text, COALESCE(category, 'other'), count(*)::int FROM device_events WHERE at >= $1 AND at < $2 GROUP BY 1, 2`, rep.Start, rep.End)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, category string
			var n int
			if err := rows.Scan(&id, &category, &n); err != nil {
				rows.Close()
				return err
			}
			if md := byID[id]; md != nil {
				md.EventCounts[category] = n
			}
		}
		if rows.Close(); rows.Err() != nil {
			return rows.Err()
		}

		// Going down and coming back, restarts, and what was changed. Port events are only counted,
		// because a flapping port can make thousands.
		rows, err = tx.Query(ctx, `
			SELECT device_id::text, severity, message, at FROM device_events
			WHERE at >= $1 AND at < $2 AND category IN ('availability', 'config', 'hardware', 'system') ORDER BY at LIMIT 100000`, rep.Start, rep.End)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var e monthlyEvent
			if err := rows.Scan(&id, &e.Severity, &e.Text, &e.At); err != nil {
				rows.Close()
				return err
			}
			md := byID[id]
			if md == nil {
				continue
			}
			switch e.Text {
			case "Device stopped responding":
				downs[id] = append(downs[id], downEvent{e.At, true})
				continue
			case "Device is back up":
				downs[id] = append(downs[id], downEvent{e.At, false})
				continue
			case "Device restarted":
				md.Restarts++
			}
			if strings.HasPrefix(e.Text, "SNMP ") {
				continue
			}
			if len(md.Changes) < monthlyMaxRows {
				md.Changes = append(md.Changes, e)
			} else {
				md.ChangesHidden++
			}
		}
		if rows.Close(); rows.Err() != nil {
			return rows.Err()
		}

		rows, err = tx.Query(ctx, `
			SELECT id::text, device_id::text, kind, name, value, unit, state, state_text, COALESCE(attrs->>'role', '') FROM entities
			WHERE kind IN ('sensor', 'status', 'processor', 'memory', 'storage', 'power', 'printer_supply', 'vpn_tunnel') AND NOT ignored
			ORDER BY kind, name LIMIT 200000`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entityID, id, kind, role, text string
			var r monthlyReading
			if err := rows.Scan(&entityID, &id, &kind, &r.Name, &r.Now, &r.Unit, &r.State, &text, &role); err != nil {
				return err
			}
			md := byID[id]
			if md == nil {
				continue
			}
			switch {
			case kind == "vpn_tunnel":
				if role != "peer" {
					continue
				}
				md.Tunnels++
				if r.State == "critical" {
					md.TunnelsDown++
					if len(md.TunnelsDownNames) < 10 {
						md.TunnelsDownNames = append(md.TunnelsDownNames, r.Name)
					}
				}
			case kind == "status":
				if r.State == "warning" || r.State == "critical" {
					md.Faults = append(md.Faults, monthlyReading{Name: r.Name, State: r.State, Unit: text})
				}
			case r.Now != nil:
				r.Group = readingGroup(kind, r.Unit)
				md.Readings = append(md.Readings, r)
				md.readingIDs = append(md.readingIDs, entityID)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}

	// A device that comes back first thing in the month was down when it began only if going down
	// was the last thing recorded before: coming back is also recorded when SNMP alone returns.
	wasDown := map[string]bool{}
	err = db.InTenant(ctx, s.dbPool(), tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT DISTINCT ON (device_id) device_id::text, message FROM device_events
			WHERE at < $1 AND message IN ('Device stopped responding', 'Device is back up') ORDER BY device_id, at DESC`, rep.Start)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, message string
			if err := rows.Scan(&id, &message); err != nil {
				return err
			}
			wasDown[id] = message == "Device stopped responding"
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for id, events := range downs {
		md := byID[id]
		var open *time.Time
		for i, e := range events {
			switch {
			case e.down && open == nil:
				at := e.at
				open = &at
			case !e.down && open != nil:
				md.Outages = append(md.Outages, monthlyOutage{Start: *open, End: e.at})
				open = nil
			case !e.down && i == 0 && wasDown[id]:
				// It was already down when the month began.
				md.Outages = append(md.Outages, monthlyOutage{Start: rep.Start, End: e.at})
			}
		}
		if open != nil {
			md.Outages = append(md.Outages, monthlyOutage{Start: *open, End: rep.End, Open: true})
		}
	}
	return nil
}

// readingGroup files a reading under the heading it is shown with.
func readingGroup(kind, unit string) string {
	switch kind {
	case "processor":
		return "Processor"
	case "memory":
		return "Memory"
	case "storage":
		return "Storage"
	case "printer_supply":
		return "Supplies"
	}
	switch device.SensorClass(unit) {
	case "temperature":
		return "Temperature"
	case "fanspeed":
		return "Fans"
	case "voltage", "current", "power", "frequency":
		return "Power"
	case "dbm":
		return "Optical levels"
	case "humidity":
		return "Humidity"
	}
	return "Other readings"
}

var readingOrder = map[string]int{"Processor": 0, "Memory": 1, "Storage": 2, "Temperature": 3, "Fans": 4, "Power": 5, "Humidity": 6, "Supplies": 7, "Optical levels": 8, "Other readings": 9}

// monthlyMetrics fills in what graph history holds.
func (s *Server) monthlyMetrics(ctx context.Context, tenantID, selector string, rep *monthlyReport, byID map[string]*monthlyDevice) error {
	span := fmt.Sprintf("%ds", int64(rep.End.Sub(rep.Start).Seconds()))
	fill := strings.NewReplacer("{sel}", "{"+selector+"}", "[range]", "["+span+"]", "[range:5m]", "["+span+":5m]")
	at := func(template, label string) (map[string]float64, error) {
		return s.metrics.QueryVectorAt(ctx, fill.Replace(template), label, rep.End)
	}
	ptr := func(v float64) *float64 { return &v }

	perDevice := []struct {
		query string
		set   func(md *monthlyDevice, v float64)
	}{
		{`avg_over_time(nocone_device_reachable{sel}[range]) or avg_over_time(nocone_device_up{sel}[range])`, func(md *monthlyDevice, v float64) { md.Availability = ptr(v * 100) }},
		{`avg_over_time(nocone_device_latency_ms{sel}[range])`, func(md *monthlyDevice, v float64) { md.LatencyAvg = ptr(v) }},
		{`quantile_over_time(0.95, nocone_device_latency_ms{sel}[range])`, func(md *monthlyDevice, v float64) { md.LatencyP95 = ptr(v) }},
		{`max_over_time(nocone_device_latency_ms{sel}[range])`, func(md *monthlyDevice, v float64) { md.LatencyMax = ptr(v) }},
		{`avg_over_time(nocone_device_ping_loss_percent{sel}[range])`, func(md *monthlyDevice, v float64) { md.Loss = ptr(v) }},
		{`avg_over_time(nocone_device_cpu_percent{sel}[range])`, func(md *monthlyDevice, v float64) { md.CPUAvg = ptr(v) }},
		{`max_over_time(nocone_device_cpu_percent{sel}[range])`, func(md *monthlyDevice, v float64) { md.CPUMax = ptr(v) }},
		{`sum by (device) (increase(nocone_port_in_octets_total{sel}[range]))`, func(md *monthlyDevice, v float64) { md.InBytes = ptr(v) }},
		{`sum by (device) (increase(nocone_port_out_octets_total{sel}[range]))`, func(md *monthlyDevice, v float64) { md.OutBytes = ptr(v) }},
	}
	for _, q := range perDevice {
		values, err := at(q.query, "device")
		if err != nil {
			return err
		}
		for id, v := range values {
			if md := byID[id]; md != nil && !math.IsNaN(v) {
				q.set(md, v)
			}
		}
	}

	// Ports.
	ports, err := s.portsByID(ctx, tenantID)
	if err != nil {
		return err
	}
	stats := map[string]*monthlyPort{}
	for id, p := range ports {
		md := byID[p.DeviceID]
		if md == nil || p.Ignored {
			continue
		}
		md.PortsTotal++
		if p.OperUp {
			md.PortsUp++
		}
		stats[id] = &monthlyPort{Name: p.Name, Alias: p.Alias, SpeedBps: p.SpeedBps, Up: p.OperUp}
	}
	perPort := []struct {
		query string
		set   func(p *monthlyPort, v float64)
	}{
		{`increase(nocone_port_in_octets_total{sel}[range])`, func(p *monthlyPort, v float64) { p.InBytes = v }},
		{`increase(nocone_port_out_octets_total{sel}[range])`, func(p *monthlyPort, v float64) { p.OutBytes = v }},
		{`max_over_time(rate(nocone_port_in_octets_total{sel}[5m])[range:5m])`, func(p *monthlyPort, v float64) { p.InPeak = v * 8 }},
		{`max_over_time(rate(nocone_port_out_octets_total{sel}[5m])[range:5m])`, func(p *monthlyPort, v float64) { p.OutPeak = v * 8 }},
		{`quantile_over_time(0.95, rate(nocone_port_in_octets_total{sel}[5m])[range:5m])`, func(p *monthlyPort, v float64) { p.In95 = v * 8 }},
		{`quantile_over_time(0.95, rate(nocone_port_out_octets_total{sel}[5m])[range:5m])`, func(p *monthlyPort, v float64) { p.Out95 = v * 8 }},
		{`increase(nocone_port_in_errors_total{sel}[range])`, func(p *monthlyPort, v float64) { p.Errors += v }},
		{`increase(nocone_port_out_errors_total{sel}[range])`, func(p *monthlyPort, v float64) { p.Errors += v }},
		{`increase(nocone_port_in_discards_total{sel}[range])`, func(p *monthlyPort, v float64) { p.Discards += v }},
		{`increase(nocone_port_out_discards_total{sel}[range])`, func(p *monthlyPort, v float64) { p.Discards += v }},
	}
	for _, q := range perPort {
		values, err := at(q.query, "port")
		if err != nil {
			return err
		}
		for id, v := range values {
			if p := stats[id]; p != nil && !math.IsNaN(v) && v >= 0 {
				q.set(p, v)
			}
		}
	}
	for id, p := range stats {
		if p.Total() >= 1 || p.Errors >= 1 || p.Discards >= 1 {
			md := byID[ports[id].DeviceID]
			md.Ports = append(md.Ports, *p)
		}
	}

	// Readings over the month.
	low, err := at(`min_over_time(nocone_entity_value{sel}[range])`, "entity")
	if err != nil {
		return err
	}
	mean, err := at(`avg_over_time(nocone_entity_value{sel}[range])`, "entity")
	if err != nil {
		return err
	}
	high, err := at(`max_over_time(nocone_entity_value{sel}[range])`, "entity")
	if err != nil {
		return err
	}
	for _, md := range rep.Devices {
		for i, id := range md.readingIDs {
			if v, ok := low[id]; ok && !math.IsNaN(v) {
				md.Readings[i].Min = ptr(v)
			}
			if v, ok := mean[id]; ok && !math.IsNaN(v) {
				md.Readings[i].Avg = ptr(v)
			}
			if v, ok := high[id]; ok && !math.IsNaN(v) {
				md.Readings[i].Max = ptr(v)
			}
		}
	}

	// Day by day, from hourly figures added up into the report's own days.
	if rep.End.Sub(rep.Start) < 2*time.Hour {
		return nil
	}
	dayOf := func(unix int64) int {
		// An hourly point covers the hour that ended at it.
		t := time.Unix(unix-1, 0).In(rep.Zone)
		if t.Before(rep.Start) || !t.Before(rep.Month.AddDate(0, 1, 0)) {
			return -1
		}
		return t.Day() - 1
	}
	hourly := func(template string, combine func(sum float64, n int, highest float64) float64, set func(md *monthlyDevice) []*float64) error {
		times, series, err := s.metrics.QueryGrouped(ctx, fill.Replace(template), "device", rep.Start.Add(time.Hour), rep.End, time.Hour)
		if err != nil {
			return err
		}
		for id, values := range series {
			md := byID[id]
			if md == nil {
				continue
			}
			sums, counts := make([]float64, len(rep.Days)), make([]int, len(rep.Days))
			highs := make([]float64, len(rep.Days))
			for i, v := range values {
				if v == nil || math.IsNaN(*v) || i >= len(times) {
					continue
				}
				day := dayOf(times[i])
				if day < 0 || day >= len(sums) {
					continue
				}
				sums[day] += *v
				counts[day]++
				highs[day] = math.Max(highs[day], *v)
			}
			out := set(md)
			for day, n := range counts {
				if n > 0 {
					out[day] = ptr(combine(sums[day], n, highs[day]))
				}
			}
		}
		return nil
	}
	average := func(sum float64, n int, _ float64) float64 { return sum / float64(n) }
	total := func(sum float64, _ int, _ float64) float64 { return sum }
	highest := func(_ float64, _ int, high float64) float64 { return high }
	if err := hourly(`avg_over_time(nocone_device_reachable{sel}[1h]) or avg_over_time(nocone_device_up{sel}[1h])`, average, func(md *monthlyDevice) []*float64 { return md.DayUp }); err != nil {
		return err
	}
	if err := hourly(`max_over_time(nocone_device_cpu_percent{sel}[1h])`, highest, func(md *monthlyDevice) []*float64 { return md.DayCPU }); err != nil {
		return err
	}
	return hourly(`sum by (device) (increase(nocone_port_in_octets_total{sel}[1h])) + sum by (device) (increase(nocone_port_out_octets_total{sel}[1h]))`, total, func(md *monthlyDevice) []*float64 { return md.DayBytes })
}

// finish orders and trims a device's lists, and works its downtime out.
func (md *monthlyDevice) finish(rep *monthlyReport) {
	// A device that gives its load only as processor readings has it worked out from those.
	if md.CPUAvg == nil {
		sum, n, high := 0.0, 0, 0.0
		for _, r := range md.Readings {
			if r.Group == "Processor" && r.Unit == "%" && r.Avg != nil && r.Max != nil {
				sum += *r.Avg
				n++
				high = math.Max(high, *r.Max)
			}
		}
		if n > 0 {
			mean := sum / float64(n)
			md.CPUAvg, md.CPUMax = &mean, &high
		}
	}
	watched := rep.End.Sub(rep.Start)
	if md.Since != nil {
		watched = rep.End.Sub(*md.Since)
	}
	if md.Availability != nil {
		md.Downtime = time.Duration((1 - *md.Availability/100) * float64(watched)).Round(time.Minute)
	} else {
		for _, o := range md.Outages {
			md.Downtime += o.End.Sub(o.Start)
		}
	}
	sort.SliceStable(md.Ports, func(i, j int) bool { return md.Ports[i].Total() > md.Ports[j].Total() })
	if len(md.Ports) > monthlyMaxPorts {
		md.PortsHidden = len(md.Ports) - monthlyMaxPorts
		md.Ports = md.Ports[:monthlyMaxPorts]
	}
	sort.SliceStable(md.Readings, func(i, j int) bool {
		a, b := md.Readings[i], md.Readings[j]
		if a.Group != b.Group {
			return readingOrder[a.Group] < readingOrder[b.Group]
		}
		return naturalKey(a.Name) < naturalKey(b.Name)
	})
	if len(md.Readings) > monthlyMaxReadings {
		md.ReadingsHidden = len(md.Readings) - monthlyMaxReadings
		md.Readings = md.Readings[:monthlyMaxReadings]
	}
	md.AlertsHidden = md.AlertCount - len(md.Alerts)
	md.ProblemsHidden = md.ProblemCount - len(md.Problems)
}

// naturalKey orders names with numbers in them the way people count: "CPU 2" before "CPU 10".
func naturalKey(name string) string {
	var b strings.Builder
	digits := ""
	flush := func() {
		if digits != "" {
			b.WriteString(strings.Repeat("0", max(0, 8-len(digits))) + digits)
			digits = ""
		}
	}
	for _, r := range strings.ToLower(name) {
		if r >= '0' && r <= '9' {
			digits += string(r)
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return b.String()
}

// monthlyFile is the report as a file, with the name to give it.
func (s *Server) monthlyFile(ctx context.Context, user auth.User, scope monthlyScope, month time.Time, now time.Time) (string, []byte, *monthlyReport, error) {
	rep, err := s.buildMonthly(ctx, user, scope, month, now)
	if err != nil {
		return "", nil, nil, err
	}
	var out bytes.Buffer
	if err := renderMonthly(&out, rep); err != nil {
		return "", nil, nil, err
	}
	name := "monthly-report-" + month.Format("2006-01")
	if len(rep.Devices) == 1 {
		name += "-" + fileSafe(rep.Devices[0].Name)
	}
	return name + ".html", out.Bytes(), rep, nil
}

// fileSafe keeps what is safe in a file name.
func fileSafe(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 60 {
			break
		}
	}
	return strings.Trim(b.String(), "._")
}

// handleMonthlyReport serves the report as a page to read and print, or as a file to keep.
func (s *Server) handleMonthlyReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	zone, err := time.LoadLocation(q.Get("tz"))
	if err != nil || q.Get("tz") == "" {
		zone = time.UTC
	}
	month, err := parseMonth(q.Get("month"), zone, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	scope := monthlyScope{DeviceID: q.Get("device"), GroupID: q.Get("group")}
	if (scope.DeviceID != "" && !uuidPattern.MatchString(scope.DeviceID)) || (scope.GroupID != "" && !uuidPattern.MatchString(scope.GroupID)) {
		writeError(w, http.StatusBadRequest, "Choose a device or a device group.")
		return
	}
	name, content, _, err := s.monthlyFile(r.Context(), userFrom(r.Context()), scope, month, time.Now())
	var form auth.FormError
	if errors.As(err, &form) {
		writeError(w, http.StatusBadRequest, form.Error())
		return
	}
	if err != nil {
		s.fail(w, "build monthly report", err)
		return
	}
	h := w.Header()
	// The page carries its own styles and drawings and nothing else: no scripts, no requests.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	if q.Get("download") != "" {
		h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	}
	if _, err := w.Write(content); err != nil {
		slog.Debug("write monthly report", "error", err)
	}
}

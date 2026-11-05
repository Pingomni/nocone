package api

import (
	"fmt"
	"net/http"
	"sort"
	"time"
)

// DowntimeDay is one day of one row: how much of the day was covered, and how much of it was down.
type DowntimeDay struct {
	// Availability is the share of the day it was up, in percent, or null with no data that day.
	Availability *float64 `json:"availability"`
	DownMinutes  float64  `json:"down_minutes"`
	Outages      int      `json:"outages,omitempty"`
}

// DowntimeRow is one device or link across the month.
type DowntimeRow struct {
	ID           string        `json:"id"`
	DeviceID     string        `json:"device_id"`
	Name         string        `json:"name"`
	Detail       string        `json:"detail"`
	Days         []DowntimeDay `json:"days"`
	Availability *float64      `json:"availability"`
	DownMinutes  float64       `json:"down_minutes"`
	Outages      int           `json:"outages"`
}

// DowntimeCalendar is a month of downtime, by day, for devices and described links.
type DowntimeCalendar struct {
	Month    string        `json:"month"`
	TimeZone string        `json:"time_zone"`
	Days     []string      `json:"days"`
	Devices  []DowntimeRow `json:"devices"`
	Links    []DowntimeRow `json:"links"`
	// LinksWatched is how many described ports could have been down, so "none were" means something.
	LinksWatched int `json:"links_watched"`
}

// handleDowntimeCalendar shows a month's downtime a day at a time, in the viewer's time zone. A device
// is down while it answers neither ping nor SNMP, from every poll; hours from before that was recorded
// fall back to whether it was polled in full. A link's time comes from its "Described port down" alert.
func (s *Server) handleDowntimeCalendar(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	zone, err := time.LoadLocation(r.URL.Query().Get("tz"))
	if err != nil || r.URL.Query().Get("tz") == "" {
		zone = time.UTC
	}
	now := time.Now().In(zone)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, zone)
	if text := r.URL.Query().Get("month"); text != "" {
		parsed, err := time.ParseInLocation("2006-01", text, zone)
		if err != nil || parsed.Year() < 2000 || parsed.After(now) {
			writeError(w, http.StatusBadRequest, "Choose a month that has started, as 2026-11.")
			return
		}
		month = parsed
	}
	next := month.AddDate(0, 1, 0)
	var dayStarts []time.Time
	for d := month; d.Before(next); d = d.AddDate(0, 0, 1) {
		dayStarts = append(dayStarts, d)
	}
	dayOf := func(t time.Time) int {
		local := t.In(zone)
		if local.Before(month) || !local.Before(next) {
			return -1
		}
		return local.Day() - 1
	}
	out := DowntimeCalendar{Month: month.Format("2006-01"), TimeZone: zone.String(), Days: make([]string, len(dayStarts)), Devices: []DowntimeRow{}, Links: []DowntimeRow{}}
	for i, d := range dayStarts {
		out.Days[i] = d.Format("2006-01-02")
	}

	devices, selector, err := s.reportScope(r.Context(), user)
	if err != nil {
		s.fail(w, "list devices", err)
		return
	}
	end := next
	if end.After(time.Now()) {
		end = time.Now()
	}
	// Hourly averages, added up into the viewer's days. A whole hour's average needs the hour to be over.
	hourly := map[string][]*float64{}
	var times []int64
	if s.metrics != nil && end.After(month) {
		times, hourly, err = s.metrics.QueryGrouped(r.Context(), fmt.Sprintf(`avg_over_time(nocone_device_reachable{%[1]s}[1h]) or avg_over_time(nocone_device_up{%[1]s}[1h])`, selector), "device", month.Add(time.Hour), end, time.Hour)
		if err != nil {
			writeError(w, http.StatusBadGateway, "Graph history can't be read right now, so device downtime can't be worked out.")
			return
		}
	}
	for _, d := range devices {
		row := DowntimeRow{ID: d.ID, DeviceID: d.ID, Name: deviceLabel(d), Detail: d.Host, Days: make([]DowntimeDay, len(dayStarts))}
		up, hours := make([]float64, len(dayStarts)), make([]float64, len(dayStarts))
		var upAll, hoursAll float64
		for i, v := range hourly[d.ID] {
			if v == nil || i >= len(times) {
				continue
			}
			day := dayOf(time.Unix(times[i], 0).Add(-time.Second)) // the hour that ended then
			if day < 0 {
				continue
			}
			up[day] += *v
			hours[day]++
			upAll += *v
			hoursAll++
		}
		for i := range row.Days {
			if hours[i] > 0 {
				share := up[i] / hours[i] * 100
				row.Days[i] = DowntimeDay{Availability: &share, DownMinutes: (hours[i] - up[i]) * 60}
				row.DownMinutes += row.Days[i].DownMinutes
			}
		}
		if hoursAll > 0 {
			share := upAll / hoursAll * 100
			row.Availability = &share
		}
		out.Devices = append(out.Devices, row)
	}
	// Worst first, then by name, and devices with no history at all last.
	sort.SliceStable(out.Devices, func(a, b int) bool {
		x, y := out.Devices[a], out.Devices[b]
		if (x.Availability == nil) != (y.Availability == nil) {
			return y.Availability == nil
		}
		if x.DownMinutes != y.DownMinutes {
			return x.DownMinutes > y.DownMinutes
		}
		return x.Name < y.Name
	})

	visible := make(map[string]bool, len(devices))
	added := make(map[string]time.Time, len(devices))
	for _, d := range devices {
		visible[d.ID] = true
		added[d.ID] = d.CreatedAt
	}
	outages, err := s.devices.LinkOutages(r.Context(), user.TenantID, month, end)
	if err != nil {
		s.fail(w, "list link outages", err)
		return
	}
	links := map[string]*DowntimeRow{}
	var order []string
	for _, o := range outages {
		if !visible[o.DeviceID] {
			continue
		}
		row := links[o.PortID]
		if row == nil {
			row = &DowntimeRow{ID: o.PortID, DeviceID: o.DeviceID, Name: o.DeviceName + " " + o.PortName, Detail: o.Alias, Days: make([]DowntimeDay, len(dayStarts))}
			links[o.PortID] = row
			order = append(order, o.PortID)
		}
		row.Outages++
		start, stop := o.Start, o.End
		if start.Before(month) {
			start = month
		}
		if stop.After(end) {
			stop = end
		}
		// Split the spell across the days it covers.
		for i, dayStart := range dayStarts {
			dayEnd := dayStart.AddDate(0, 0, 1)
			from, to := maxTime(start, dayStart), minTime(stop, dayEnd)
			if to.After(from) {
				row.Days[i].DownMinutes += to.Sub(from).Minutes()
				row.Days[i].Outages++
			}
		}
	}
	for _, id := range order {
		row := links[id]
		// Only time since its device was added counts: before that, nothing was watching it.
		watched := maxTime(month, added[row.DeviceID])
		for i, dayStart := range dayStarts {
			from, to := maxTime(dayStart, watched), minTime(dayStart.AddDate(0, 0, 1), end)
			if !to.After(from) {
				continue
			}
			share := max(0, 100-row.Days[i].DownMinutes/to.Sub(from).Minutes()*100)
			row.Days[i].Availability = &share
			row.DownMinutes += row.Days[i].DownMinutes
		}
		if elapsed := end.Sub(watched).Minutes(); elapsed > 0 {
			share := max(0, 100-row.DownMinutes/elapsed*100)
			row.Availability = &share
		}
		out.Links = append(out.Links, *row)
	}
	sort.SliceStable(out.Links, func(a, b int) bool { return out.Links[a].DownMinutes > out.Links[b].DownMinutes })
	if n, err := s.devices.DescribedPortCount(r.Context(), user.TenantID); err == nil {
		out.LinksWatched = n
	}
	writeJSON(w, http.StatusOK, out)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

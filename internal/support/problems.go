package support

import (
	"fmt"
	"sort"
	"strings"
)

// Problem is something found wrong at the installation, worded for whoever reads the support file.
type Problem struct {
	// Level is critical, warning or info.
	Level string `json:"level"`
	// Area is what it's about: polling, devices, readings, https, listeners, storage...
	Area string `json:"area"`
	What string `json:"what"`
	// Devices are the IDs of the devices it concerns, as in device-report.json, at most 25.
	Devices []string `json:"devices,omitempty"`
	Count   int      `json:"count,omitempty"`
	Hint    string   `json:"hint,omitempty"`
}

const maxListed = 25

// physicalType is the interface types that are real hardware, as the port pages count them.
var physicalType = map[int]bool{6: true, 7: true, 26: true, 39: true, 56: true, 62: true, 69: true, 71: true, 117: true, 250: true}

var levelRank = map[string]int{"critical": 0, "warning": 1, "info": 2}

type grouped struct {
	level, area, what, hint string
	devices                 []string
	count                   int
}

// Problems looks through the device reports for what's wrong, adds what the server found about
// itself, and puts the worst first.
func Problems(devices []DeviceReport, models []Model, extra []Problem) []Problem {
	groups := map[string]*grouped{}
	var order []string
	add := func(level, area, what, hint, device string, count int) {
		key := level + "|" + area + "|" + what
		g := groups[key]
		if g == nil {
			g = &grouped{level: level, area: area, what: what, hint: hint}
			groups[key] = g
			order = append(order, key)
		}
		if device != "" {
			g.devices = append(g.devices, device)
		}
		g.count += count
	}
	for _, d := range devices {
		snmp := d.SNMPVersion != "none"
		switch {
		case d.InMaintenance:
		case d.Status != "up" && d.Status != "":
			reason := d.StatusReason
			if reason == "" {
				reason = d.Status
			}
			add("critical", "devices", statusLabel(d.Status)+": "+reason, "", d.ID, 1)
		}
		// Some equipment answers without a system object ID: tables with rows show that it answered.
		answered := d.SysObjectID != "" || len(d.Tables.WithRows) > 0
		if snmp && !answered && d.Status == "up" {
			add("warning", "devices", "Answers ping but has never answered SNMP", "Check the SNMP version, community or user, and that the device allows this server.", d.ID, 1)
		}
		if d.Poll.Late {
			add("critical", "polling", "Not polled for more than three intervals", "Polling can't keep up, or has stopped for these devices.", d.ID, 1)
		}
		if snmp && d.Poll.DeadlineMs > 0 && d.Poll.LastMs*10 > d.Poll.DeadlineMs*8 {
			slowest := ""
			if len(d.Poll.PartsMs) > 0 {
				slowest = d.Poll.PartsMs[0].Part
			}
			add("warning", "polling", "Polls take more than 80% of their time limit", "Slowest part: "+slowest+". A longer poll interval for these devices gives them more time.", d.ID, 1)
		}
		if d.Poll.Tuning != nil {
			add("info", "polling", "Device only answers smaller SNMP requests", "The poller fell back to smaller or non-bulk requests, which makes polls slower.", d.ID, 1)
		}
		for message, n := range d.Errors {
			add("warning", "polling", "Errors: "+message, "", d.ID, n)
		}
		for _, f := range d.Tables.Failed {
			add("warning", "readings", fmt.Sprintf("Table %s (%s) fails: %s", f.Table, f.Kind, f.Failure), "", d.ID, 1)
		}
		// Readings and ports of a device that's down or not being polled stop as a matter of course.
		polled := d.Status == "up" && !d.Poll.Late
		for _, r := range d.Readings {
			if !polled {
				break
			}
			name := r.Kind
			if r.Type != "" {
				name += " " + r.Type
			}
			if r.Stale > 0 && r.Stale < r.Count {
				add("info", "readings", "Some "+name+" readings stopped updating", "They were seen before but not in the last hour: the item was removed, or its table stopped answering.", d.ID, r.Stale)
			} else if r.Stale > 0 {
				add("warning", "readings", "All "+name+" readings stopped updating", "Seen before, but not in the last hour.", d.ID, r.Stale)
			}
			if r.NoValue > 0 && r.Kind == "sensor" {
				add("info", "readings", "Sensors without a value ("+name+")", "The device lists them but gives no number.", d.ID, r.NoValue)
			}
		}
		if polled && d.Ports.Stale > 0 && d.Ports.Stale == d.Ports.Total {
			add("warning", "ports", "Ports stopped updating", "None of its ports were updated in the last three polls.", d.ID, d.Ports.Stale)
		}
		if snmp && d.SysObjectID != "" && d.Ports.Total == 0 && d.Type != "power" && d.Status == "up" {
			add("info", "ports", "No ports read", "The interface table came back empty.", d.ID, 1)
		}
		if snmp && d.Status == "up" && answered && d.CPU == nil && d.Type != "power" {
			processors := 0
			for _, r := range d.Readings {
				if r.Kind == "processor" {
					processors += r.Count
				}
			}
			if processors > 0 {
				add("warning", "readings", "No CPU shown for the device although it gives processor readings", "", d.ID, 1)
			} else {
				add("info", "readings", "No CPU read ("+d.Profile+")", "Neither the standard CPU table nor the profile gives one.", d.ID, 1)
			}
		}
		if snmp && d.Status == "up" && d.Ports.Total > 0 {
			hardware := 0
			for _, pt := range d.PortTypes {
				if pt.Connector || physicalType[pt.IfType] {
					hardware += pt.Count
				}
			}
			if hardware == 0 {
				add("info", "ports", "No port is reported as hardware ("+d.Profile+")", "Every port has a virtual type and no connector, so the port map is empty.", d.ID, 1)
			}
		}
		if d.Ping != nil && d.Ping.Loss != nil && *d.Ping.Loss >= 5 && d.Status == "up" {
			add("warning", "devices", "Losing pings", "", d.ID, 1)
		}
		if d.Outages24h >= 3 {
			add("warning", "devices", "Went down three or more times in the last day", "", d.ID, d.Outages24h)
		}
	}
	for _, m := range models {
		if !m.Supported {
			add("info", "profiles", fmt.Sprintf("No profile knows %s (%s)", m.SysObjectID, firstLine(m.Description)), "Only standard data is read. A recording from Settings, System health, helps add one.", "", m.Devices)
		}
	}
	out := make([]Problem, 0, len(order)+len(extra))
	for _, key := range order {
		g := groups[key]
		p := Problem{Level: g.level, Area: g.area, What: g.what, Hint: g.hint, Count: g.count}
		if len(g.devices) > maxListed {
			p.Devices = g.devices[:maxListed]
		} else {
			p.Devices = g.devices
		}
		if p.Count == len(g.devices) && p.Count <= 1 {
			p.Count = 0
		}
		out = append(out, p)
	}
	out = append(out, extra...)
	sort.SliceStable(out, func(i, j int) bool { return levelRank[out[i].Level] < levelRank[out[j].Level] })
	return out
}

func statusLabel(status string) string {
	switch status {
	case "down":
		return "Device down"
	case "snmp_down":
		return "SNMP not answering"
	}
	return "Device " + strings.ReplaceAll(status, "_", " ")
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 80 {
		s = s[:80]
	}
	return strings.TrimSpace(s)
}

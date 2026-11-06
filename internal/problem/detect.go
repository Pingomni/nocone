// Package problem works out what is wrong from what NOCOne already collects. Unlike an alert rule,
// which watches one number, it reads a device's ports, sensors, sessions, peers and history together,
// and across devices, then explains what it found and what to check.
package problem

import (
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"time"
)

// A device or port has to be past these before it counts as a problem.
const (
	flapTransitions   = 4 // Up and down changes on one port within flapWindow.
	flapWindow        = time.Hour
	massPortsDown     = 5 // Ports going down on one device within massWindow.
	massWindow        = 10 * time.Minute
	massSessionsEnded = 5 // PPP sessions ending on one device within sessionWindow.
	sessionWindow     = 5 * time.Minute
	recentChange      = 30 * time.Minute // How long a burst of changes stays a current problem.
	togetherWindow    = 15 * time.Minute // Devices failing this close together may share a cause.
	restartsPerDay    = 2
	outagesIn6Hours   = 3
	opticalDropDB     = 3.0
	opticalBadDropDB  = 6.0
	noLightDBm        = -39.0
	minErrorsPerSec   = 1.0
	minErrorShare     = 0.005
	minDiscardsPerSec = 10.0
	minDiscardShare   = 0.01
	saturatedPercent  = 90.0
	highCPUPercent    = 90.0
	trafficDropShare  = 0.4
	networkDropShare  = 0.5
	minDeviceExpected = 10e6  // Below this, normal traffic is too small to judge a fall.
	minNetExpected    = 100e6 //
	pingLossWarn      = 10.0
	pingLossBad       = 30.0
	alertFlapCount    = 4 // Times one alert returned within two hours.
	maxEvidence       = 10
)

// Finding is one thing found wrong. An empty DeviceID means it's about the network as a whole.
type Finding struct {
	Key, Kind, DeviceID, Severity, Title, Cause, Advice string
	Evidence                                            []string
	// Hold is how long it must last before it opens, so that a brief spike doesn't.
	Hold time.Duration
}

type deviceData struct {
	ID, Name, Host, Status, Reason, Location, Site, Parent string
	CPU                                                    *float64
	PingLoss                                               *float64
	Expected, Current                                      float64 // Traffic: normal for this hour, and now.
}

type portData struct {
	DeviceID, Name, Alias                      string
	AdminUp, OperUp                            bool
	Speed, In, Out, InPps, OutPps              float64
	InErrors, OutErrors, InDiscard, OutDiscard float64
	InUcast, InMcast, InBcast                  float64
}

type eventData struct {
	DeviceID, Message string
	At                time.Time
}

type entityData struct {
	DeviceID, Kind, Name, Unit, State, StateText, Port, Admin, RemoteAS string
	Value, Baseline                                                     *float64
}

type alertFlap struct {
	DeviceID, Rule, Entity, Message string
	Count                           int
}

// pathState is a monitored path that isn't well, as its own checks worked out.
type pathState struct {
	ID, Name, Host, State, Diagnosis string
	Loss                             float64
}

type fullSubnet struct {
	CIDR, Description    string
	Used, Capacity, Warn int
}

type addressConflict struct {
	Address string
	Seen    []string
}

// Snapshot is everything the checks look at, read once so that they all agree.
type Snapshot struct {
	Devices    []deviceData
	Ports      []portData
	Events     []eventData
	Entities   []entityData
	AlertFlaps []alertFlap
	// From the address plan, which isn't about any one device.
	Paths       []pathState
	FullSubnets []fullSubnet
	Conflicts   []addressConflict
	// Signs of switching and routing loops.
	Loops LoopData
	// Recent syslog that some check may want.
	Logs []logLine
	// Addresses answered by the wrong MAC address, and addresses moving between MAC addresses.
	Stolen   []stolenAddress
	ARPFlaps []arpFlap
}

// Analyse finds problems in a snapshot. Whole-network checks only make sense when it holds every device.
func Analyse(s Snapshot, wholeNetwork bool, now time.Time) []Finding {
	out := []Finding{}
	names := map[string]string{}
	for _, d := range s.Devices {
		names[d.ID] = d.Name
	}
	events := map[string][]eventData{}
	for _, e := range s.Events {
		events[e.DeviceID] = append(events[e.DeviceID], e)
	}
	ports := map[string][]portData{}
	for _, p := range s.Ports {
		ports[p.DeviceID] = append(ports[p.DeviceID], p)
	}
	entities := map[string][]entityData{}
	for _, e := range s.Entities {
		entities[e.DeviceID] = append(entities[e.DeviceID], e)
	}
	flaps := map[string][]alertFlap{}
	for _, f := range s.AlertFlaps {
		flaps[f.DeviceID] = append(flaps[f.DeviceID], f)
	}
	together := map[string]bool{}
	if wholeNetwork {
		var shared []Finding
		shared, together = networkFindings(s, events, now)
		out = append(out, shared...)
	}
	out = append(out, loopFindings(s, ports, wholeNetwork)...)
	logs := map[string][]logLine{}
	for _, l := range s.Logs {
		logs[l.DeviceID] = append(logs[l.DeviceID], l)
	}
	for _, d := range s.Devices {
		out = append(out, logFindings(d, logs[d.ID], now)...)
		out = append(out, rogueDHCPFinding(d, logs[d.ID], now)...)
	}
	out = append(out, arpFindings(s, names)...)
	for _, d := range s.Devices {
		if !together[d.ID] {
			out = append(out, reachability(d)...)
		}
		out = append(out, stability(d, events[d.ID], now)...)
		if d.Status != "up" {
			continue // Its ports and readings are only what it last said.
		}
		if d.PingLoss != nil && *d.PingLoss >= pingLossWarn {
			severity := "warning"
			if *d.PingLoss >= pingLossBad {
				severity = "serious"
			}
			out = append(out, Finding{Key: "ping_loss:" + d.ID, Kind: "ping_loss", DeviceID: d.ID, Severity: severity, Hold: 5 * time.Minute,
				Title:  fmt.Sprintf("%s is losing pings", d.Name),
				Cause:  "It answers, but not every time. A failing link, a congested path or a busy device can do this, often before it fails outright.",
				Advice: "Trace the path to it under Path monitor to see where the loss starts.", Evidence: []string{fmt.Sprintf("%.0f%% of pings lost lately", *d.PingLoss)}})
		}
		out = append(out, portFindings(d, ports[d.ID], events[d.ID], now)...)
		out = append(out, entityFindings(d, entities[d.ID], ports[d.ID])...)
		out = append(out, trafficFinding(d)...)
		if d.CPU != nil && *d.CPU >= highCPUPercent {
			out = append(out, Finding{Key: "cpu:" + d.ID, Kind: "cpu", DeviceID: d.ID, Severity: "warning", Hold: 15 * time.Minute,
				Title: fmt.Sprintf("%s CPU has stayed very high", d.Name), Cause: "A busy CPU slows routing protocols and management, and can make the device miss polls.",
				Advice: "Look at its processes and control-plane traffic for what is using the CPU.", Evidence: []string{fmt.Sprintf("CPU %.0f%%", *d.CPU)}})
		}
		for _, f := range flaps[d.ID] {
			out = append(out, Finding{Key: "alert_flap:" + d.ID + ":" + f.Rule + ":" + f.Entity, Kind: "alert_flap", DeviceID: d.ID, Severity: "warning",
				Title:    fmt.Sprintf("An alert on %s keeps clearing and returning", d.Name),
				Cause:    "The reading sits right on its limit, so the limit may be wrong, or the reading may really be unstable.",
				Advice:   "Compare the reading with its limit. Change the limit if it's wrong.",
				Evidence: []string{fmt.Sprintf("%s: %d times in 2 hours", f.Rule, f.Count), f.Message}})
		}
	}
	return out
}

func reachability(d deviceData) []Finding {
	switch d.Status {
	case "down":
		return []Finding{{Key: "unreachable:" + d.ID, Kind: "unreachable", DeviceID: d.ID, Severity: "critical", Hold: 2 * time.Minute,
			Title: d.Name + " is not responding", Cause: "It doesn't answer at all, so it may be off, cut off, or behind a failed link.",
			Advice: "Check its power and the link towards it.", Evidence: []string{d.Host, d.Reason}}}
	case "snmp_down":
		return []Finding{{Key: "unreachable:" + d.ID, Kind: "unreachable", DeviceID: d.ID, Severity: "serious", Hold: 2 * time.Minute,
			Title: d.Name + " is reachable but SNMP doesn't answer", Cause: "The device is alive, but it's not being monitored right now. A changed community, a firewall or a busy CPU are the usual reasons.",
			Advice: "Check its SNMP settings and access list.", Evidence: []string{d.Host, d.Reason}}}
	}
	return nil
}

func stability(d deviceData, events []eventData, now time.Time) []Finding {
	var out []Finding
	restarts, outages := 0, 0
	for _, e := range events {
		if e.Message == "Device restarted" && now.Sub(e.At) <= 24*time.Hour {
			restarts++
		}
		if (e.Message == "Device stopped responding" || e.Message == "SNMP stopped responding") && now.Sub(e.At) <= 6*time.Hour {
			outages++
		}
	}
	if restarts >= restartsPerDay {
		out = append(out, Finding{Key: "restarts:" + d.ID, Kind: "restarts", DeviceID: d.ID, Severity: "serious",
			Title: d.Name + " keeps restarting", Cause: "Repeated restarts usually mean a power, memory or software fault.",
			Advice: "Check its power supply and its logs from before each restart.", Evidence: []string{fmt.Sprintf("%d restarts in 24 hours", restarts)}})
	}
	if outages >= outagesIn6Hours {
		out = append(out, Finding{Key: "unstable:" + d.ID, Kind: "unstable", DeviceID: d.ID, Severity: "serious",
			Title: d.Name + " keeps dropping off", Cause: "It repeatedly stops answering, which points to an unstable path to it, or an overloaded device.",
			Advice: "Check the link towards it for errors, and its CPU.", Evidence: []string{fmt.Sprintf("Stopped answering %d times in 6 hours", outages)}})
	}
	return out
}

// mostWithin is the largest number of times falling inside any one window, and the last of them.
func mostWithin(times []time.Time, window time.Duration) (int, time.Time) {
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	best, start := 0, 0
	var last time.Time
	for i, t := range times {
		for t.Sub(times[start]) > window {
			start++
		}
		if n := i - start + 1; n >= best {
			best, last = n, t
		}
	}
	return best, last
}

func portFindings(d deviceData, ports []portData, events []eventData, now time.Time) []Finding {
	var out []Finding
	transitions := map[string]int{}
	var downs, ended []time.Time
	var downNames, endedNames []string
	for _, e := range events {
		name, change, isPort := portEvent(e.Message)
		if !isPort {
			continue
		}
		switch change {
		case "went down", "came up":
			if now.Sub(e.At) <= flapWindow {
				transitions[name]++
			}
			if change == "went down" && now.Sub(e.At) <= recentChange {
				downs = append(downs, e.At)
				downNames = append(downNames, name)
			}
		case "session ended":
			if now.Sub(e.At) <= recentChange {
				ended = append(ended, e.At)
				endedNames = append(endedNames, name)
			}
		}
	}
	var flapping []string
	for name, n := range transitions {
		if n >= flapTransitions {
			flapping = append(flapping, fmt.Sprintf("%s: %d changes in an hour", name, n))
		}
	}
	if len(flapping) > 0 {
		out = append(out, Finding{Key: "link_flap:" + d.ID, Kind: "link_flap", DeviceID: d.ID, Severity: "serious",
			Title:  fmt.Sprintf("%s on %s keep going up and down", plural(len(flapping), "port", "ports"), d.Name),
			Cause:  "A link that keeps flapping usually has a bad cable, optic or connector, or a failing device at the far end.",
			Advice: "Check the optics and cable, and the far end's logs.", Evidence: flapping})
	}
	if n, _ := mostWithin(downs, massWindow); n >= massPortsDown {
		out = append(out, Finding{Key: "mass_ports_down:" + d.ID, Kind: "mass_ports_down", DeviceID: d.ID, Severity: "critical",
			Title:  fmt.Sprintf("%d ports went down together on %s", n, d.Name),
			Cause:  "Many ports failing at once points to one shared cause: an uplink, a line card or a parent interface.",
			Advice: "Look for what these ports have in common, such as one parent interface or card.", Evidence: downNames})
	}
	if n, _ := mostWithin(ended, sessionWindow); n >= massSessionsEnded {
		out = append(out, Finding{Key: "session_drop:" + d.ID, Kind: "session_drop", DeviceID: d.ID, Severity: "serious",
			Title:  fmt.Sprintf("%d customer sessions dropped together on %s", n, d.Name),
			Cause:  "Customers leaving one at a time is normal. Many at once points to a fault between them and this device.",
			Advice: "Check the access link or switch that these customers share.", Evidence: endedNames})
	}
	var errors, discards, busy []string
	for _, p := range ports {
		if !p.AdminUp || !p.OperUp {
			continue
		}
		packets := p.InPps + p.OutPps
		if bad := p.InErrors + p.OutErrors; bad >= minErrorsPerSec && bad/(bad+packets) >= minErrorShare {
			errors = append(errors, fmt.Sprintf("%s: %.1f errors a second (%.1f%% of packets)", p.Name, bad, bad/(bad+packets)*100))
		}
		if bad := p.InDiscard + p.OutDiscard; bad >= minDiscardsPerSec && bad/(bad+packets) >= minDiscardShare {
			discards = append(discards, fmt.Sprintf("%s: %.0f discards a second (%.1f%% of packets)", p.Name, bad, bad/(bad+packets)*100))
		}
		if p.Speed > 0 {
			if use := max(p.In, p.Out) / p.Speed * 100; use >= saturatedPercent {
				busy = append(busy, fmt.Sprintf("%s: %.0f%% of its speed", p.Name, use))
			}
		}
	}
	if len(errors) > 0 {
		out = append(out, Finding{Key: "port_errors:" + d.ID, Kind: "port_errors", DeviceID: d.ID, Severity: "serious", Hold: 10 * time.Minute,
			Title:  fmt.Sprintf("%s on %s %s receiving damaged traffic", plural(len(errors), "port", "ports"), d.Name, isAre(len(errors))),
			Cause:  "Steady errors usually come from a bad cable, a dirty or failing optic, or a duplex mismatch.",
			Advice: "Clean or replace the optic or cable, and compare both ends' settings.", Evidence: errors})
	}
	if len(discards) > 0 {
		out = append(out, Finding{Key: "port_discards:" + d.ID, Kind: "port_discards", DeviceID: d.ID, Severity: "warning", Hold: 10 * time.Minute,
			Title:  fmt.Sprintf("%s on %s %s dropping traffic", plural(len(discards), "port", "ports"), d.Name, isAre(len(discards))),
			Cause:  "Steady discards usually mean the port's queues are full, even if average use looks fine.",
			Advice: "Look for bursts on this link and consider more capacity.", Evidence: discards})
	}
	if len(busy) > 0 {
		out = append(out, Finding{Key: "saturated:" + d.ID, Kind: "saturated", DeviceID: d.ID, Severity: "warning", Hold: 15 * time.Minute,
			Title:  fmt.Sprintf("%s on %s %s nearly full", plural(len(busy), "port", "ports"), d.Name, isAre(len(busy))),
			Cause:  "A link this full adds delay and starts dropping traffic.",
			Advice: "Move traffic elsewhere or add capacity.", Evidence: busy})
	}
	return out
}

func entityFindings(d deviceData, entities []entityData, ports []portData) []Finding {
	var out []Finding
	adminDown := map[string]bool{}
	for _, p := range ports {
		if !p.AdminUp {
			adminDown[p.Name] = true
		}
	}
	var peers, weak, faults, routes, subscribers []string
	severity, routeSeverity, subscriberSeverity := "warning", "warning", "warning"
	for _, e := range entities {
		switch e.Kind {
		case "bgp_peer":
			// A peer an administrator stopped is doing what it was told.
			if e.Admin != "stopped" && (e.State == "critical" || e.State == "warning") {
				peers = append(peers, fmt.Sprintf("%s (AS %s): %s", e.Name, e.RemoteAS, e.StateText))
			}
		case "optical":
			if e.Value == nil || e.Baseline == nil || *e.Baseline <= noLightDBm || adminDown[e.Port] {
				continue
			}
			drop := *e.Baseline - *e.Value
			if drop < opticalDropDB {
				continue
			}
			if *e.Value <= noLightDBm {
				weak = append(weak, fmt.Sprintf("%s: no light, was %.1f dBm", e.Name, *e.Baseline))
			} else {
				weak = append(weak, fmt.Sprintf("%s: %.1f dBm, was %.1f dBm", e.Name, *e.Value, *e.Baseline))
			}
			if drop >= opticalBadDropDB {
				severity = "serious"
			}
		case "sessions":
			if (e.State != "warning" && e.State != "critical") || e.Value == nil {
				continue
			}
			subscribers = append(subscribers, fmt.Sprintf("%s: %.0f, %s", e.Name, *e.Value, strings.ToLower(e.StateText)))
			if e.State == "critical" {
				subscriberSeverity = "critical"
			}
		case "routing", "bgp_prefixes":
			if e.State != "warning" && e.State != "critical" {
				continue
			}
			if e.Value != nil && e.Kind == "bgp_prefixes" {
				routes = append(routes, fmt.Sprintf("BGP prefixes from %s: %.0f, %s", e.Name, *e.Value, strings.ToLower(e.StateText)))
			} else if e.Value != nil && e.Name == "Routes" {
				routes = append(routes, fmt.Sprintf("Routes: %.0f, %s", *e.Value, strings.ToLower(e.StateText)))
			} else {
				routes = append(routes, e.Name+": "+strings.ToLower(e.StateText))
			}
			if e.State == "critical" {
				routeSeverity = "serious"
			}
		default:
			if e.State == "critical" {
				faults = append(faults, e.Name+": "+e.StateText)
			}
		}
	}
	if len(peers) > 0 {
		out = append(out, Finding{Key: "bgp_down:" + d.ID, Kind: "bgp_down", DeviceID: d.ID, Severity: "serious", Hold: 10 * time.Minute,
			Title:  fmt.Sprintf("%s on %s %s not established", plural(len(peers), "BGP peer", "BGP peers"), d.Name, isAre(len(peers))),
			Cause:  "These peers are enabled but have no session, so routes through them are missing.",
			Advice: "Check the link to each peer, and whether the far end has changed. Disable a peer you no longer use.", Evidence: peers})
	}
	if len(weak) > 0 {
		out = append(out, Finding{Key: "optical_drop:" + d.ID, Kind: "optical_drop", DeviceID: d.ID, Severity: severity, Hold: 10 * time.Minute,
			Title:  fmt.Sprintf("Fibre signal has weakened on %s", d.Name),
			Cause:  "Received light has fallen since NOCOne first saw this module. A dirty connector, a bent or damaged fibre or an ageing optic can do this, often before the link fails.",
			Advice: "Clean the connectors and inspect the fibre path.", Evidence: weak})
	}
	if len(subscribers) > 0 {
		out = append(out, Finding{Key: "subscribers:" + d.ID, Kind: "subscriber_drop", DeviceID: d.ID, Severity: subscriberSeverity, Hold: 2 * time.Minute,
			Title:    fmt.Sprintf("Subscribers on %s changed suddenly", d.Name),
			Cause:    "Subscriber sessions or DHCP leases moved far from their usual number. Many falling at once points to a lost uplink or access link, a RADIUS or DHCP server problem, or the concentrator restarting.",
			Advice:   "Check the access network behind this device, its uplink, and the RADIUS or DHCP servers it uses.",
			Evidence: subscribers})
	}
	if len(routes) > 0 {
		out = append(out, Finding{Key: "routing:" + d.ID, Kind: "routing_change", DeviceID: d.ID, Severity: routeSeverity, Hold: 2 * time.Minute,
			Title:    fmt.Sprintf("The routing table on %s changed suddenly", d.Name),
			Cause:    "Routes or BGP prefixes moved far from their usual number, or the default route went missing. A lost upstream, a peer sending a full table by mistake, or a filter change can do this.",
			Advice:   "Check the BGP sessions and upstream links on this router, and any recent change to its routing policy.",
			Evidence: routes})
	}
	if len(faults) > 0 {
		out = append(out, Finding{Key: "hardware:" + d.ID, Kind: "hardware", DeviceID: d.ID, Severity: "serious", Hold: 2 * time.Minute,
			Title: fmt.Sprintf("%s reports a hardware fault", d.Name), Cause: "The device itself reports these parts in a critical state.",
			Advice: "Inspect the parts listed, and replace any that have failed.", Evidence: faults})
	}
	return out
}

func trafficFinding(d deviceData) []Finding {
	if d.Expected < minDeviceExpected || d.Current >= d.Expected*trafficDropShare {
		return nil
	}
	return []Finding{{Key: "traffic_drop:" + d.ID, Kind: "traffic_drop", DeviceID: d.ID, Severity: "serious", Hold: 15 * time.Minute,
		Title:  fmt.Sprintf("Traffic on %s has fallen well below normal", d.Name),
		Cause:  "A device can look healthy while its customers have no service, for example after losing an upstream or a route.",
		Advice: "Check its uplinks and routing.", Evidence: []string{fmt.Sprintf("Now %s, normally %s at this hour", rate(d.Current), rate(d.Expected))}}}
}

// networkFindings looks across devices for one cause behind many symptoms. It also returns the devices
// it has explained, which then don't each need a problem of their own.
func networkFindings(s Snapshot, events map[string][]eventData, now time.Time) ([]Finding, map[string]bool) {
	var out []Finding
	explained := map[string]bool{}
	type stopped struct {
		d  deviceData
		at time.Time
	}
	var failed []stopped
	for _, d := range s.Devices {
		if d.Status != "down" && d.Status != "snmp_down" {
			continue
		}
		var latest time.Time
		for _, e := range events[d.ID] {
			if strings.HasSuffix(e.Message, "stopped responding") && e.At.After(latest) {
				latest = e.At
			}
		}
		if !latest.IsZero() {
			failed = append(failed, stopped{d, latest})
		}
	}
	sort.Slice(failed, func(i, j int) bool { return failed[i].at.Before(failed[j].at) })
	best, bestEnd := 0, 0
	for start := range failed {
		end := start
		for end+1 < len(failed) && failed[end+1].at.Sub(failed[start].at) <= togetherWindow {
			end++
		}
		if n := end - start + 1; n > best {
			best, bestEnd = n, end
		}
	}
	if best >= 2 {
		group := []deviceData{}
		evidence := []string{}
		for _, f := range failed[bestEnd-best+1 : bestEnd+1] {
			group = append(group, f.d)
			explained[f.d.ID] = true
			evidence = append(evidence, f.d.Name+" ("+f.d.Host+"): "+f.at.UTC().Format("15:04")+" UTC")
		}
		severity := "serious"
		for _, d := range group {
			if d.Status == "down" {
				severity = "critical"
			}
		}
		out = append(out, Finding{Key: "devices_together", Kind: "devices_together", Severity: severity, Hold: 2 * time.Minute,
			Title:    fmt.Sprintf("%d devices stopped responding at about the same time", len(group)),
			Cause:    sharedCause(group),
			Advice:   "Start with what these devices share, rather than checking each one.",
			Evidence: evidence})
	}
	lost := map[string]int{}
	total := 0
	for _, d := range s.Devices {
		for _, e := range events[d.ID] {
			if _, change, isPort := portEvent(e.Message); isPort && change == "went down" && now.Sub(e.At) <= togetherWindow {
				lost[d.Name]++
				total++
			}
		}
	}
	hit := []string{}
	for name, n := range lost {
		if n >= 2 {
			hit = append(hit, fmt.Sprintf("%s: %d ports", name, n))
		}
	}
	if len(hit) >= 2 {
		out = append(out, Finding{Key: "ports_many_devices", Kind: "ports_many_devices", Severity: "serious",
			Title:    fmt.Sprintf("Ports went down on %d devices at the same time", len(hit)),
			Cause:    "Links failing on several devices at once points to a shared fault, such as a fibre cut, a power problem at a site, or a failed device between them.",
			Advice:   "Check what connects these devices, and the site they share.",
			Evidence: hit})
	}
	for _, p := range s.Paths {
		severity, title := "warning", "Path to "+p.Name+" has high latency"
		switch p.State {
		case "loss":
			title = fmt.Sprintf("Path to %s is losing %.1f%% of packets", p.Name, p.Loss)
			if p.Loss >= 20 {
				severity = "serious"
			}
		case "unreachable":
			severity, title = "serious", "Path to "+p.Name+" doesn't reach it"
		case "loop":
			severity, title = "critical", "Routing loop on the path to "+p.Name
		}
		out = append(out, Finding{Key: "path:" + p.ID, Kind: "path_" + p.State, Severity: severity, Hold: 5 * time.Minute, Title: title,
			Cause: p.Diagnosis, Advice: "Open it under Path monitor to see each hop over time.", Evidence: []string{"Traced to " + p.Host}})
	}
	if len(s.FullSubnets) > 0 {
		lines := []string{}
		for _, n := range s.FullSubnets {
			lines = append(lines, strings.TrimSpace(fmt.Sprintf("%s: %d of %d used, warning at %d%% %s", n.CIDR, n.Used, n.Capacity, n.Warn, n.Description)))
		}
		out = append(out, Finding{Key: "ipam_full", Kind: "ipam_full", Severity: "warning",
			Title:  plural(len(lines), "subnet is", "subnets are") + " running out of addresses",
			Cause:  "These subnets have passed their warning level in the address plan. New hosts may fail to get an address.",
			Advice: "Reclaim addresses that are no longer used, or add more space.", Evidence: lines})
	}
	if len(s.Conflicts) > 0 {
		lines := []string{}
		for _, c := range s.Conflicts {
			lines = append(lines, c.Address+": "+strings.Join(c.Seen, ", "))
		}
		out = append(out, Finding{Key: "ipam_conflict", Kind: "ipam_conflict", Severity: "warning", Hold: 30 * time.Minute,
			Title:  plural(len(lines), "address appears", "addresses appear") + " with different hardware on different devices",
			Cause:  "Devices see the same IP address on different MAC addresses. That may be a real conflict, or the same address used in two separate networks.",
			Advice: "Check whether these are one network. If they're separate, this can be ignored by keeping them in separate VRFs in the address plan.", Evidence: lines})
	}
	var expected, current float64
	counted := 0
	for _, d := range s.Devices {
		if d.Status == "up" && d.Expected > 0 {
			expected += d.Expected
			current += d.Current
			counted++
		}
	}
	if counted >= 2 && expected >= minNetExpected && current < expected*networkDropShare {
		out = append(out, Finding{Key: "network_traffic_drop", Kind: "network_traffic_drop", Severity: "critical", Hold: 15 * time.Minute,
			Title:    "Traffic across the network has fallen well below normal",
			Cause:    "A fall this wide, with the devices still answering, usually means an upstream or routing problem.",
			Advice:   "Check upstream links and BGP first.",
			Evidence: []string{fmt.Sprintf("Now %s, normally %s at this hour, across %d devices", rate(current), rate(expected), counted)}})
	}
	return out, explained
}

// sharedCause says what failed devices have in common, only from what is known about them.
func sharedCause(group []deviceData) string {
	same := func(value func(deviceData) string) string {
		first := value(group[0])
		for _, d := range group[1:] {
			if value(d) != first {
				return ""
			}
		}
		return first
	}
	var shared []string
	if v := same(func(d deviceData) string { return d.Location }); v != "" {
		shared = append(shared, "the same location ("+v+")")
	}
	if v := same(func(d deviceData) string { return d.Site }); v != "" {
		shared = append(shared, "the same collector site ("+v+")")
	}
	if v := same(func(d deviceData) string { return d.Parent }); v != "" {
		shared = append(shared, "the same parent device")
	}
	if v := same(func(d deviceData) string { return subnet(d.Host) }); v != "" {
		shared = append(shared, "the same network ("+v+")")
	}
	if len(shared) == 0 {
		return "Several devices failing together suggests a single shared cause, though nothing recorded about them points to one."
	}
	return "Several devices failing together suggests a single shared cause. They have " + strings.Join(shared, " and ") + "."
}

func subnet(host string) string {
	if ip := net.ParseIP(host).To4(); ip != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", ip[0], ip[1], ip[2])
	}
	return ""
}

// portEvent reads a port's name and what happened out of its log line.
func portEvent(message string) (name, change string, ok bool) {
	rest, found := strings.CutPrefix(message, "Port ")
	if !found {
		return "", "", false
	}
	for _, c := range []string{"went down", "came up", "session ended"} {
		if n, found := strings.CutSuffix(rest, " "+c); found {
			return n, c, true
		}
	}
	return "", "", false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func rate(bps float64) string {
	switch {
	case bps >= 1e9:
		return fmt.Sprintf("%.1f Gbps", bps/1e9)
	case bps >= 1e6:
		return fmt.Sprintf("%.0f Mbps", bps/1e6)
	}
	return fmt.Sprintf("%.0f kbps", bps/1e3)
}

// trimEvidence keeps a problem readable however many ports it covers.
func trimEvidence(lines []string) []string {
	lines = slices.Compact(slices.Sorted(slices.Values(lines)))
	if len(lines) > maxEvidence {
		more := len(lines) - maxEvidence
		return append(lines[:maxEvidence:maxEvidence], fmt.Sprintf("and %d more", more))
	}
	return lines
}

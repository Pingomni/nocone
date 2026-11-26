package problem

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Loop detection reads several signs together, because no one of them proves a loop by itself.
//
// At layer 2 a loop makes frames circle between switches without end: broadcast and multicast
// flood every port, MAC addresses jump between the ports the loop runs through, spanning tree keeps
// reconverging, and switches that look for loops say so in syslog. A port whose LLDP neighbour is
// the same device is cabled back to itself.
//
// At layer 3 a loop sends packets back and forth between routers until their time to live runs
// out: routers drop them as header errors and answer with ICMP Time Exceeded, and a path trace shows
// the same routers repeating.
const (
	loopWindow       = 15 * time.Minute
	stormNucastPps   = 5000.0 // Broadcast and multicast together.
	stormShare       = 0.25   // Of all packets in, so a busy port with normal multicast doesn't count.
	macMoveWindow    = 20 * time.Minute
	topologyPerMin   = 1.0 // Spanning tree topology changes a minute.
	topologyTraps    = 3   // STP topology change traps within loopWindow.
	topologyMessages = 5   // Syslog lines about topology changes within loopWindow.
	ttlDropsPps      = 50.0
	ttlDropsBadPps   = 1000.0
	ttlDropShare     = 0.005
	timeExceededPps  = 50.0
)

// These are read by PostgreSQL (~*) and by Go's regexp in tests, so they keep to syntax both share.
const (
	// Messages that say a loop, or what only a loop does.
	loopLogPattern = `loop[ _-]?(detect|protect|guard)|loop(back)? (was |has been |is )?(found|detected)|mac[ _-]?(address )?(flap|move)|mac_?move|macflap|mflp|(is )?flapping between (port|interface)|moving between (port|interface)|own address as source|probably loop`
	// Protection that stepped in, which a loop sets off.
	guardLogPattern = `bpdu[ _-]?guard|broadcast storm|storm[ _-]?control`
	// Spanning tree reconverging.
	topologyLogPattern = `topology[ _-]?change|new root|root (bridge|port) chang|topotc`
)

// SyslogInterest matches every message that detection here reads. An installation that keeps
// its messages in a log store keeps only these in the database, where detection looks.
var SyslogInterest = regexp.MustCompile(`(?i)` + strings.Join([]string{loopLogPattern, guardLogPattern, topologyLogPattern, logPrefilter}, "|"))

// stpTrapOIDs are BRIDGE-MIB's newRoot and topologyChange.
var stpTrapOIDs = []string{"1.3.6.1.2.1.17.0.1", "1.3.6.1.2.1.17.0.2", ".1.3.6.1.2.1.17.0.1", ".1.3.6.1.2.1.17.0.2"}

// loopCounter is a rate that matters for loops: IP header errors, IP packets in, ICMP time exceeded
// sent, and spanning tree topology changes.
type loopCounter struct {
	DeviceID, Name string
	Value          float64
}

// loopLog counts a device's recent syslog lines about loops.
type loopLog struct {
	DeviceID              string
	Loop, Guard, Topology int
	Examples              []string
}

// macMove is how many MAC addresses moved from one port to another on a device lately.
type macMove struct {
	DeviceID, From, To string
	MACs               int
}

// selfLink is a port whose LLDP neighbour is the device itself.
type selfLink struct {
	DeviceID, LocalPort, RemotePort string
}

type deviceCount struct {
	DeviceID string
	Count    int
}

// LoopData is what loop detection reads beyond ports.
type LoopData struct {
	Counters  []loopCounter
	Logs      []loopLog
	MACMoves  []macMove
	SelfLinks []selfLink
	STPTraps  []deviceCount
}

type l2Signs struct {
	storms    []string
	selfLinks []string
	moves     []macMove
	movedMACs int
	logs      loopLog
	topology  []string
	cpuHigh   bool
}

func stormPort(p portData, lim Limits) (bool, string) {
	if !p.OperUp {
		return false, ""
	}
	nucast := p.InBcast + p.InMcast
	if p.InBcast < lim.v("storm_broadcast_pps") && nucast < stormNucastPps {
		return false, ""
	}
	total := p.InUcast + nucast
	if total <= 0 {
		total = p.InPps
	}
	if total > 0 && nucast/total < stormShare {
		return false, ""
	}
	name := p.Name
	if p.Alias != "" {
		name += " (" + p.Alias + ")"
	}
	return true, fmt.Sprintf("%s: %s broadcast and %s multicast packets a second in", name, packets(p.InBcast), packets(p.InMcast))
}

func packets(n float64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1f M", n/1e6)
	case n >= 1e4:
		return fmt.Sprintf("%.0f k", n/1e3)
	}
	return fmt.Sprintf("%.0f", n)
}

// l2Loop works out whether one device shows a switching loop.
func l2Loop(d deviceData, ports []portData, data deviceLoopData, lim Limits) (Finding, bool) {
	var s l2Signs
	for _, p := range ports {
		if hit, line := stormPort(p, lim); hit {
			s.storms = append(s.storms, line)
		}
	}
	for _, l := range data.selfLinks {
		s.selfLinks = append(s.selfLinks, fmt.Sprintf("%s is cabled to this device's own port %s", l.LocalPort, l.RemotePort))
	}
	for _, m := range data.moves {
		s.movedMACs += m.MACs
	}
	s.moves = data.moves
	s.logs = data.logs
	if data.counters["Topology changes"] >= topologyPerMin {
		s.topology = append(s.topology, fmt.Sprintf("Spanning tree topology changing %.1f times a minute", data.counters["Topology changes"]))
	}
	if data.stpTraps >= topologyTraps {
		s.topology = append(s.topology, fmt.Sprintf("%d spanning tree topology change traps in %d minutes", data.stpTraps, int(loopWindow.Minutes())))
	}
	if s.logs.Topology >= topologyMessages {
		s.topology = append(s.topology, fmt.Sprintf("%d syslog messages about topology changes in %d minutes", s.logs.Topology, int(loopWindow.Minutes())))
	}
	s.cpuHigh = d.CPU != nil && *d.CPU >= lim.v("cpu_percent")

	moving := float64(s.movedMACs) >= lim.v("mac_moves")
	strongLog := s.logs.Loop > 0
	if len(s.storms) == 0 && len(s.selfLinks) == 0 && !moving && !strongLog {
		return Finding{}, false
	}
	signs := 0
	for _, has := range []bool{len(s.storms) > 0, moving, strongLog, len(s.topology) > 0, len(s.selfLinks) > 0, s.logs.Guard > 0} {
		if has {
			signs++
		}
	}
	severity := "warning"
	switch {
	case signs >= 2 || len(s.storms) >= 2:
		severity = "critical"
	case len(s.storms) > 0 || strongLog || len(s.selfLinks) > 0:
		severity = "serious"
	}

	var evidence []string
	evidence = append(evidence, s.selfLinks...)
	evidence = append(evidence, s.storms...)
	sort.Slice(s.moves, func(i, j int) bool { return s.moves[i].MACs > s.moves[j].MACs })
	if moving {
		for _, m := range s.moves {
			evidence = append(evidence, fmt.Sprintf("%s moved from %s to %s", plural(m.MACs, "MAC address", "MAC addresses"), m.From, m.To))
		}
	}
	if strongLog {
		evidence = append(evidence, fmt.Sprintf("%s about loops or MAC flapping in %d minutes", plural(s.logs.Loop, "syslog message", "syslog messages"), int(loopWindow.Minutes())))
		for _, e := range s.logs.Examples {
			evidence = append(evidence, "Syslog: "+e)
		}
	}
	if s.logs.Guard > 0 {
		evidence = append(evidence, fmt.Sprintf("%s from BPDU guard or storm control", plural(s.logs.Guard, "syslog message", "syslog messages")))
	}
	evidence = append(evidence, s.topology...)
	if s.cpuHigh {
		evidence = append(evidence, fmt.Sprintf("CPU %.0f%%, which flooding often causes", *d.CPU))
	}

	title := fmt.Sprintf("Possible switching loop on %s", d.Name)
	if severity == "critical" {
		title = fmt.Sprintf("Switching loop on %s", d.Name)
	}
	if len(s.selfLinks) > 0 && signs == 1 {
		title = fmt.Sprintf("A port on %s is cabled back to the same device", d.Name)
	}
	cause := "Frames are going round in a circle between switch ports, so broadcasts are repeated without end and MAC addresses keep jumping between ports. A loop at layer 2 can take a whole network down within minutes."
	if len(s.selfLinks) > 0 && signs == 1 {
		cause = "LLDP on this port hears the same device, so the cable goes from one of its ports to another. Unless spanning tree blocks one of them, that is a loop."
	}
	advice := "Look for a cable or device added near " + loopPorts(s) + ", or a change to spanning tree. To stop the flooding now, shut one of those ports. Then make sure spanning tree or loop protection is on for every edge port, and BPDU guard where users can plug in."
	return Finding{Key: "l2_loop:" + d.ID, Kind: "l2_loop", DeviceID: d.ID, Severity: severity, Hold: 2 * time.Minute,
		Title: title, Cause: cause, Advice: advice, Evidence: evidence}, true
}

// loopPorts names the ports a loop most likely runs through: where MAC addresses move between, or
// where the storm is.
func loopPorts(s l2Signs) string {
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		if n != "" && !seen[n] && len(names) < 4 {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, m := range s.moves {
		add(m.From)
		add(m.To)
	}
	for _, line := range s.storms {
		add(strings.SplitN(line, ":", 2)[0])
	}
	if len(names) == 0 {
		return "this device"
	}
	return strings.Join(names, ", ")
}

// l3Loop works out whether a router is dropping packets that ran out of time to live in numbers only
// a routing loop makes.
func l3Loop(d deviceData, counters map[string]float64) (Finding, bool) {
	drops, in, exceeded := counters["IP header errors"], counters["IP packets in"], counters["ICMP time exceeded sent"]
	// Header errors also count bad checksums and the like, so either the router must be saying time
	// exceeded too, or the number must be huge. Routers limit how fast they send ICMP, so a little is enough.
	byDrops := drops >= ttlDropsPps && (in <= 0 || drops/in >= ttlDropShare) && (exceeded >= 1 || drops >= ttlDropsBadPps)
	byICMP := exceeded >= timeExceededPps
	if !byDrops && !byICMP {
		return Finding{}, false
	}
	severity := "serious"
	if drops >= ttlDropsBadPps || (in > 0 && drops/in >= 0.05) {
		severity = "critical"
	}
	var evidence []string
	if drops > 0 {
		line := fmt.Sprintf("%s packets a second dropped with header errors, most often time to live running out", packets(drops))
		if in > 0 {
			line += fmt.Sprintf(" (%.1f%% of packets in)", drops/in*100)
		}
		evidence = append(evidence, line)
	}
	if exceeded > 0 {
		evidence = append(evidence, fmt.Sprintf("%s ICMP Time Exceeded messages sent a second", packets(exceeded)))
	}
	return Finding{Key: "l3_loop:" + d.ID, Kind: "l3_loop", DeviceID: d.ID, Severity: severity, Hold: 5 * time.Minute,
		Title:    fmt.Sprintf("Possible routing loop through %s", d.Name),
		Cause:    "Packets reach this router with no time to live left, far more than traceroutes cause. That happens when routers send a destination back and forth between them, each thinking the other is the way there.",
		Advice:   "Trace a path through this router under Path monitor: a loop shows as the same routers repeating. Then compare the routes for that destination here and on the next router, often a static or default route pointing back.",
		Evidence: evidence}, true
}

// deviceLoopData is one device's share of LoopData.
type deviceLoopData struct {
	counters  map[string]float64
	logs      loopLog
	moves     []macMove
	selfLinks []selfLink
	stpTraps  int
}

func byDevice(data LoopData) map[string]*deviceLoopData {
	out := map[string]*deviceLoopData{}
	get := func(id string) *deviceLoopData {
		if out[id] == nil {
			out[id] = &deviceLoopData{counters: map[string]float64{}}
		}
		return out[id]
	}
	for _, c := range data.Counters {
		get(c.DeviceID).counters[c.Name] = c.Value
	}
	for _, l := range data.Logs {
		get(l.DeviceID).logs = l
	}
	for _, m := range data.MACMoves {
		get(m.DeviceID).moves = append(get(m.DeviceID).moves, m)
	}
	for _, l := range data.SelfLinks {
		get(l.DeviceID).selfLinks = append(get(l.DeviceID).selfLinks, l)
	}
	for _, t := range data.STPTraps {
		get(t.DeviceID).stpTraps = t.Count
	}
	return out
}

// loopFindings checks every device that answers, then the network: a loop between switches floods
// all of them, so several devices storming at once is one loop, not several.
func loopFindings(s Snapshot, ports map[string][]portData, wholeNetwork bool) []Finding {
	data := byDevice(s.Loops)
	var out []Finding
	var l2, l3 []string
	empty := &deviceLoopData{counters: map[string]float64{}}
	for _, d := range s.Devices {
		if d.Status != "up" {
			continue
		}
		dd := data[d.ID]
		if dd == nil {
			dd = empty
		}
		if f, ok := l2Loop(d, ports[d.ID], *dd, s.Limits); ok {
			out = append(out, f)
			if f.Severity != "warning" {
				l2 = append(l2, d.Name)
			}
		}
		if f, ok := l3Loop(d, dd.counters); ok {
			out = append(out, f)
			l3 = append(l3, d.Name)
		}
	}
	if !wholeNetwork {
		return out
	}
	if len(l2) >= 2 {
		out = append(out, Finding{Key: "l2_loop_network", Kind: "l2_loop_network", Severity: "critical", Hold: 2 * time.Minute,
			Title:    fmt.Sprintf("A switching loop is flooding %d devices", len(l2)),
			Cause:    "These devices show the signs of a layer 2 loop at the same time. One loop floods every switch in its broadcast domain, so this is most likely one loop, not several.",
			Advice:   "Start with the device whose MAC addresses are moving between ports, or the one with a port cabled back to itself: the loop runs through it. Shut one port of the loop to stop the flooding.",
			Evidence: l2})
	}
	if len(l3) >= 2 {
		out = append(out, Finding{Key: "l3_loop_network", Kind: "l3_loop_network", Severity: "critical", Hold: 5 * time.Minute,
			Title:    fmt.Sprintf("%d routers are dropping packets that ran out of time to live", len(l3)),
			Cause:    "A routing loop sends packets back and forth between routers, so every router in the loop drops them. These routers are most likely in the same loop.",
			Advice:   "Compare the routes on these routers for the affected destinations: one of them points back at another.",
			Evidence: l3})
	}
	return out
}

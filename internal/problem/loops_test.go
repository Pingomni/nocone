package problem

import (
	"regexp"
	"strings"
	"testing"
)

func findingOf(findings []Finding, kind string) (Finding, bool) {
	for _, f := range findings {
		if f.Kind == kind {
			return f, true
		}
	}
	return Finding{}, false
}

func TestLoopMessagePatterns(t *testing.T) {
	loop := regexp.MustCompile("(?i)" + loopLogPattern)
	guard := regexp.MustCompile("(?i)" + guardLogPattern)
	topology := regexp.MustCompile("(?i)" + topologyLogPattern)
	for _, line := range []string{
		"%SW_MATM-4-MACFLAP_NOTIF: Host 0011.2233.4455 in vlan 10 is flapping between port Gi1/0/1 and port Gi1/0/2",
		"L2ALD_MAC_MOVE_NOTIFICATION: MAC 00:11:22:33:44:55 moved from ge-0/0/1 to ge-0/0/2",
		"bridge1: bridge port received packet with own address as source address (aa:bb:cc:dd:ee:ff), probably loop",
		"ether5: loop detected",
		"Loop-protect: port 12 disabled, loop detected",
		"%L2IFPPI/4/MFLPIFBLOCK: The MAC address flapping is detected",
		"MAC address 00:11:22:33:44:55 is moving between interfaces 1/1 and 1/2",
		"%ETHPORT-5-IF_DOWN_ERROR_DISABLED: loopback detected on Ethernet1/3",
	} {
		if !loop.MatchString(line) {
			t.Errorf("not a loop message: %s", line)
		}
	}
	for _, line := range []string{
		"%LINK-3-UPDOWN: Interface GigabitEthernet0/1, changed state to down",
		"user admin logged in from 10.0.0.5",
		"%SYS-5-CONFIG_I: Configured from console",
		"interface Loopback0 is up",
		"dhcp lease for 00:11:22:33:44:55 renewed",
	} {
		if loop.MatchString(line) {
			t.Errorf("taken as a loop message: %s", line)
		}
	}
	if !guard.MatchString("%SPANTREE-2-BLOCK_BPDUGUARD: Received BPDU on port Gi0/5 with BPDU Guard enabled") || !guard.MatchString("Broadcast storm detected on port 3") {
		t.Error("guard messages")
	}
	if !topology.MatchString("STP: VLAN 10 topology change detected") || !topology.MatchString("%MSTP-6-TOPOTC: topology") || topology.MatchString("Interface up") {
		t.Error("topology messages")
	}
}

func TestSwitchingLoop(t *testing.T) {
	storm := portData{DeviceID: "a", Name: "ether3", AdminUp: true, OperUp: true, InUcast: 2000, InBcast: 40000, InMcast: 9000}
	quiet := portData{DeviceID: "a", Name: "ether1", AdminUp: true, OperUp: true, InUcast: 90000, InBcast: 20, InMcast: 300}
	// A busy port with lots of multicast, like a video feed, isn't a storm.
	video := portData{DeviceID: "a", Name: "ether9", AdminUp: true, OperUp: true, InUcast: 500000, InMcast: 20000}

	// Nothing loop-like: no finding.
	s := Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{quiet, video}}
	if _, ok := findingOf(Analyse(s, true, at), "l2_loop"); ok {
		t.Fatal("a quiet switch")
	}
	// Spanning tree reconverging alone isn't a loop.
	s.Loops = LoopData{Counters: []loopCounter{{"a", "Topology changes", 3}}}
	if _, ok := findingOf(Analyse(s, true, at), "l2_loop"); ok {
		t.Fatal("topology changes alone")
	}

	// A storm on one port: serious.
	s.Ports = append(s.Ports, storm)
	s.Loops = LoopData{}
	f, ok := findingOf(Analyse(s, true, at), "l2_loop")
	if !ok || f.Severity != "serious" || !strings.Contains(strings.Join(f.Evidence, "|"), "ether3: 40 k broadcast") || !strings.HasPrefix(f.Title, "Possible switching loop") {
		t.Fatalf("storm: %+v", f)
	}

	// With MAC addresses jumping between two ports and spanning tree churning: critical, naming the ports.
	s.Loops = LoopData{
		Counters: []loopCounter{{"a", "Topology changes", 3}},
		MACMoves: []macMove{{"a", "ether3", "ether5", 30}, {"a", "ether5", "ether3", 12}},
	}
	f, _ = findingOf(Analyse(s, true, at), "l2_loop")
	evidence := strings.Join(f.Evidence, "|")
	if f.Severity != "critical" || f.Title != "Switching loop on a" || !strings.Contains(evidence, "30 MAC addresses moved from ether3 to ether5") || !strings.Contains(evidence, "topology changing 3.0 times a minute") || !strings.Contains(f.Advice, "ether3, ether5") {
		t.Fatalf("loop: %+v", f)
	}

	// A switch saying so in syslog is enough by itself.
	s = Snapshot{Devices: []deviceData{up("b")}, Loops: LoopData{Logs: []loopLog{{DeviceID: "b", Loop: 4, Examples: []string{"ether2: loop detected"}}}}}
	f, ok = findingOf(Analyse(s, true, at), "l2_loop")
	if !ok || f.Severity != "serious" || !strings.Contains(strings.Join(f.Evidence, "|"), "Syslog: ether2: loop detected") {
		t.Fatalf("syslog: %+v", f)
	}

	// A few MAC addresses moving is people moving laptops.
	s = Snapshot{Devices: []deviceData{up("c")}, Loops: LoopData{MACMoves: []macMove{{"c", "e1", "e2", 3}}}}
	if _, ok := findingOf(Analyse(s, true, at), "l2_loop"); ok {
		t.Fatal("a few moves")
	}

	// A port cabled back to its own device.
	s = Snapshot{Devices: []deviceData{up("d")}, Loops: LoopData{SelfLinks: []selfLink{{"d", "ether4", "ether7"}}}}
	f, ok = findingOf(Analyse(s, true, at), "l2_loop")
	if !ok || f.Severity != "serious" || !strings.Contains(f.Title, "cabled back") {
		t.Fatalf("self link: %+v", f)
	}

	// A device that doesn't answer is judged by what it last said, so not at all.
	down := up("e")
	down.Status = "down"
	s = Snapshot{Devices: []deviceData{down}, Ports: []portData{{DeviceID: "e", Name: "x", OperUp: true, InBcast: 1e5}}}
	if _, ok := findingOf(Analyse(s, true, at), "l2_loop"); ok {
		t.Fatal("a device that's down")
	}
}

func TestOneLoopFloodingSeveralSwitches(t *testing.T) {
	ports := []portData{
		{DeviceID: "a", Name: "e1", OperUp: true, InBcast: 30000},
		{DeviceID: "b", Name: "e1", OperUp: true, InBcast: 30000},
	}
	s := Snapshot{Devices: []deviceData{up("a"), up("b")}, Ports: ports}
	got := Analyse(s, true, at)
	if f, ok := findingOf(got, "l2_loop_network"); !ok || f.Severity != "critical" || len(f.Evidence) != 2 {
		t.Fatalf("network: %+v", got)
	}
	// Looking at one device can't see the others.
	if _, ok := findingOf(Analyse(s, false, at), "l2_loop_network"); ok {
		t.Fatal("whole-network finding from one device")
	}
}

func TestRoutingLoop(t *testing.T) {
	counters := func(drops, in, exceeded float64) LoopData {
		return LoopData{Counters: []loopCounter{{"r", "IP header errors", drops}, {"r", "IP packets in", in}, {"r", "ICMP time exceeded sent", exceeded}}}
	}
	cases := []struct {
		name     string
		data     LoopData
		severity string
	}{
		{"normal traceroutes", counters(2, 1e5, 2), ""},
		{"header errors without time exceeded are something else", counters(200, 1e4, 0), ""},
		{"a small share of a busy router", counters(60, 1e6, 3), ""},
		{"drops and time exceeded", counters(400, 2e4, 10), "serious"},
		{"a flood of drops", counters(5000, 1e5, 10), "critical"},
		{"time exceeded without header errors", counters(0, 0, 80), "serious"},
	}
	for _, c := range cases {
		s := Snapshot{Devices: []deviceData{up("r")}, Loops: c.data}
		f, ok := findingOf(Analyse(s, true, at), "l3_loop")
		if c.severity == "" {
			if ok {
				t.Errorf("%s: %+v", c.name, f)
			}
			continue
		}
		if !ok || f.Severity != c.severity {
			t.Errorf("%s: want %s, got %+v", c.name, c.severity, f)
		}
	}
	// A path trace that found a loop.
	s := Snapshot{Paths: []pathState{{ID: "p", Name: "Upstream", Host: "198.51.100.1", State: "loop", Diagnosis: "Routing loop"}}}
	if f, ok := findingOf(Analyse(s, true, at), "path_loop"); !ok || f.Severity != "critical" || !strings.Contains(f.Title, "Routing loop") {
		t.Fatalf("path: %+v", f)
	}
}

func TestRoutingTableChanges(t *testing.T) {
	s := Snapshot{Devices: []deviceData{up("r")}, Entities: []entityData{
		{DeviceID: "r", Kind: "routing", Name: "Routes", State: "critical", StateText: "Down from about 900000", Value: num(180000)},
		{DeviceID: "r", Kind: "bgp_prefixes", Name: "10.0.0.2 IPv4 unicast", State: "warning", StateText: "Up from about 20", Value: num(800)},
		{DeviceID: "r", Kind: "routing", Name: "Default route", State: "ok", StateText: "Via 10.0.0.1", Value: num(1)},
	}}
	f, ok := findingOf(Analyse(s, true, at), "routing_change")
	evidence := strings.Join(f.Evidence, "|")
	if !ok || f.Severity != "serious" || !strings.Contains(evidence, "Routes: 180000, down from about 900000") || !strings.Contains(evidence, "BGP prefixes from 10.0.0.2 IPv4 unicast: 800, up from about 20") || strings.Contains(evidence, "Default") {
		t.Fatalf("%+v", f)
	}
	// A routing problem isn't a hardware fault.
	if _, ok := findingOf(Analyse(s, true, at), "hardware"); ok {
		t.Fatal("taken as hardware")
	}
}

func TestSubscribersDropping(t *testing.T) {
	s := Snapshot{Devices: []deviceData{up("bras")}, Entities: []entityData{
		{DeviceID: "bras", Kind: "sessions", Name: "PPP sessions", State: "critical", StateText: "Down from about 640", Value: num(12)},
		{DeviceID: "bras", Kind: "sessions", Name: "Active sessions", Value: num(5)},
	}}
	got := Analyse(s, true, at)
	f, ok := findingOf(got, "subscriber_drop")
	if !ok || f.Severity != "critical" || len(f.Evidence) != 1 || f.Evidence[0] != "PPP sessions: 12, down from about 640" {
		t.Fatalf("%+v", got)
	}
	if _, ok := findingOf(got, "hardware"); ok {
		t.Fatal("taken as hardware")
	}
}

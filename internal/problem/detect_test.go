package problem

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

func up(id string) deviceData { return deviceData{ID: id, Name: id, Host: "10.0.0.1", Status: "up"} }

func num(v float64) *float64 { return &v }

func kinds(findings []Finding) string {
	out := []string{}
	for _, f := range findings {
		out = append(out, f.Kind)
	}
	return strings.Join(out, ",")
}

func TestAHealthyNetworkHasNoProblems(t *testing.T) {
	d := up("a")
	d.Expected, d.Current = 1e9, 0.9e9
	d.CPU = num(40)
	s := Snapshot{
		Devices: []deviceData{d},
		Ports:   []portData{{DeviceID: "a", Name: "e1", AdminUp: true, OperUp: true, Speed: 1e10, In: 1e9, Out: 1e9, InPps: 1e5, InErrors: 0.1}},
		Events:  []eventData{{"a", "Port e1 went down", at.Add(-time.Minute)}, {"a", "Port e1 came up", at}, {"a", "Device restarted", at.Add(-time.Hour)}, {"a", "Port <pppoe-x> session ended", at}},
		Entities: []entityData{
			{DeviceID: "a", Kind: "optical", Name: "rx", Value: num(-3), Baseline: num(-2)},
			{DeviceID: "a", Kind: "bgp_peer", Name: "p", State: "ok", StateText: "Established"},
		},
	}
	if got := Analyse(s, true, at); len(got) != 0 {
		t.Fatalf("found %+v", got)
	}
}

// Real readings from a router: an administrator stopped these peers, so they aren't faults.
func TestABGPPeerStoppedOnPurposeIsNotAProblem(t *testing.T) {
	s := Snapshot{Devices: []deviceData{up("a")}, Entities: []entityData{
		{DeviceID: "a", Kind: "bgp_peer", Name: "193.77.91.69", State: "critical", StateText: "Idle", Admin: "stopped"},
	}}
	if got := Analyse(s, true, at); len(got) != 0 {
		t.Fatalf("found %+v", got)
	}
	s.Entities = append(s.Entities, entityData{DeviceID: "a", Kind: "bgp_peer", Name: "10.9.9.202", State: "warning", StateText: "Active", Admin: "running", RemoteAS: "198890"})
	got := Analyse(s, true, at)
	if kinds(got) != "bgp_down" || len(got[0].Evidence) != 1 || !strings.Contains(got[0].Evidence[0], "10.9.9.202 (AS 198890): Active") {
		t.Fatalf("found %+v", got)
	}
}

func TestOneDeviceChecks(t *testing.T) {
	flap := []eventData{}
	for i := range flapTransitions {
		change := "went down"
		if i%2 == 1 {
			change = "came up"
		}
		flap = append(flap, eventData{"a", "Port e1 " + change, at.Add(-time.Duration(i+40) * time.Minute)})
	}
	burst := func(format string, n int, gap time.Duration) []eventData {
		out := []eventData{}
		for i := range n {
			out = append(out, eventData{"a", fmt.Sprintf(format, i), at.Add(-time.Duration(i) * gap)})
		}
		return out
	}
	busy := up("a")
	busy.CPU = num(95)
	drop := up("a")
	drop.Expected, drop.Current = 1e9, 0.1e9
	for _, c := range []struct {
		name string
		s    Snapshot
		want string
		sev  string
	}{
		{"flapping link", Snapshot{Devices: []deviceData{up("a")}, Events: flap}, "link_flap", "serious"},
		{"ports down together", Snapshot{Devices: []deviceData{up("a")}, Events: burst("Port e%d went down", massPortsDown, time.Minute)}, "mass_ports_down", "critical"},
		{"sessions dropped together", Snapshot{Devices: []deviceData{up("a")}, Events: burst("Port <pppoe-%d> session ended", massSessionsEnded, time.Minute)}, "session_drop", "serious"},
		{"restarts", Snapshot{Devices: []deviceData{up("a")}, Events: []eventData{{"a", "Device restarted", at}, {"a", "Device restarted", at.Add(-5 * time.Hour)}}}, "restarts", "serious"},
		{"keeps dropping off", Snapshot{Devices: []deviceData{up("a")}, Events: []eventData{{"a", "Device stopped responding", at}, {"a", "SNMP stopped responding", at}, {"a", "Device stopped responding", at}}}, "unstable", "serious"},
		{"errors", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1", AdminUp: true, OperUp: true, InPps: 100, InErrors: 5}}}, "port_errors", "serious"},
		{"discards", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1", AdminUp: true, OperUp: true, OutPps: 100, OutDiscard: 20}}}, "port_discards", "warning"},
		{"full link", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1", AdminUp: true, OperUp: true, Speed: 1e9, In: 0.95e9}}}, "saturated", "warning"},
		{"weak light", Snapshot{Devices: []deviceData{up("a")}, Entities: []entityData{{DeviceID: "a", Kind: "optical", Name: "rx", Value: num(-6), Baseline: num(-2)}}}, "optical_drop", "warning"},
		{"no light", Snapshot{Devices: []deviceData{up("a")}, Entities: []entityData{{DeviceID: "a", Kind: "optical", Name: "rx", Value: num(-40), Baseline: num(-2)}}}, "optical_drop", "serious"},
		{"hardware", Snapshot{Devices: []deviceData{up("a")}, Entities: []entityData{{DeviceID: "a", Kind: "status", Name: "psu1", State: "critical", StateText: "Failed"}}}, "hardware", "serious"},
		{"cpu", Snapshot{Devices: []deviceData{busy}}, "cpu", "warning"},
		{"traffic fall", Snapshot{Devices: []deviceData{drop}}, "traffic_drop", "serious"},
		{"losing pings", Snapshot{Devices: []deviceData{{ID: "a", Name: "a", Status: "up", PingLoss: num(15)}}}, "ping_loss", "warning"},
		{"losing many pings", Snapshot{Devices: []deviceData{{ID: "a", Name: "a", Status: "up", PingLoss: num(40)}}}, "ping_loss", "serious"},
		{"alert flapping", Snapshot{Devices: []deviceData{up("a")}, AlertFlaps: []alertFlap{{"a", "Limits", "k", "x is 4", 5}}}, "alert_flap", "warning"},
	} {
		got := Analyse(c.s, false, at)
		if kinds(got) != c.want || got[0].Severity != c.sev || got[0].DeviceID != "a" {
			t.Errorf("%s: found %+v", c.name, got)
		}
	}
}

func TestReadingsThatMustNotCount(t *testing.T) {
	for _, c := range []struct {
		name string
		s    Snapshot
	}{
		{"never had light, so no fall", Snapshot{Devices: []deviceData{up("a")}, Entities: []entityData{{DeviceID: "a", Kind: "optical", Name: "rx", Value: num(-40), Baseline: num(-40)}}}},
		{"port switched off", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1"}}, Entities: []entityData{{DeviceID: "a", Kind: "optical", Name: "rx", Port: "e1", Value: num(-40), Baseline: num(-2)}}}},
		{"a few errors on a busy port", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1", AdminUp: true, OperUp: true, InPps: 1e6, InErrors: 5}}}},
		{"errors on a port that is down", Snapshot{Devices: []deviceData{up("a")}, Ports: []portData{{DeviceID: "a", Name: "e1", AdminUp: true, InErrors: 500}}}},
		{"old burst", Snapshot{Devices: []deviceData{up("a")}, Events: []eventData{{"a", "Port a went down", at.Add(-time.Hour)}, {"a", "Port b went down", at.Add(-time.Hour)}, {"a", "Port c went down", at.Add(-time.Hour)}, {"a", "Port d went down", at.Add(-time.Hour)}, {"a", "Port e went down", at.Add(-time.Hour)}}}},
		{"spread-out sessions", Snapshot{Devices: []deviceData{up("a")}, Events: []eventData{{"a", "Port a session ended", at}, {"a", "Port b session ended", at.Add(-6 * time.Minute)}, {"a", "Port c session ended", at.Add(-12 * time.Minute)}, {"a", "Port d session ended", at.Add(-18 * time.Minute)}, {"a", "Port e session ended", at.Add(-24 * time.Minute)}}}},
		{"quiet device", Snapshot{Devices: []deviceData{{ID: "a", Name: "a", Status: "up", Expected: 1e6, Current: 0}}}},
	} {
		if got := Analyse(c.s, true, at); len(got) != 0 {
			t.Errorf("%s: found %+v", c.name, got)
		}
	}
}

func TestDevicesFailingTogetherBecomeOneProblem(t *testing.T) {
	a := deviceData{ID: "a", Name: "a", Host: "10.1.1.1", Status: "down", Location: "Tirana", Reason: "timeout"}
	b := deviceData{ID: "b", Name: "b", Host: "10.1.1.2", Status: "snmp_down", Location: "Tirana"}
	c := deviceData{ID: "c", Name: "c", Host: "10.2.1.1", Status: "down", Location: "Durres"}
	s := Snapshot{Devices: []deviceData{a, b, c}, Events: []eventData{
		{"a", "Device stopped responding", at.Add(-5 * time.Minute)},
		{"b", "SNMP stopped responding", at.Add(-4 * time.Minute)},
		{"c", "Device stopped responding", at.Add(-3 * time.Hour)},
	}}
	got := Analyse(s, true, at)
	if kinds(got) != "devices_together,unreachable" {
		t.Fatalf("found %+v", got)
	}
	together := got[0]
	if together.DeviceID != "" || !strings.Contains(together.Title, "2 devices") || together.Severity != "critical" {
		t.Fatalf("%+v", together)
	}
	if !strings.Contains(together.Cause, "the same location (Tirana)") || !strings.Contains(together.Cause, "10.1.1.0/24") {
		t.Fatalf("cause: %s", together.Cause)
	}
	if got[1].DeviceID != "c" {
		t.Fatalf("the unrelated failure: %+v", got[1])
	}
	// A look at one device can't know about the others.
	if got := Analyse(Snapshot{Devices: []deviceData{a}, Events: s.Events[:1]}, false, at); kinds(got) != "unreachable" {
		t.Fatalf("one device: %+v", got)
	}
	// Nothing in common: say so instead of inventing a reason.
	b.Location, b.Host = "Durres", "10.9.9.9"
	got = Analyse(Snapshot{Devices: []deviceData{a, b}, Events: s.Events[:2]}, true, at)
	if !strings.Contains(got[0].Cause, "nothing recorded") {
		t.Fatalf("cause: %s", got[0].Cause)
	}
}

func TestAcrossDevices(t *testing.T) {
	s := Snapshot{Devices: []deviceData{up("a"), up("b")}, Events: []eventData{
		{"a", "Port e1 went down", at}, {"a", "Port e2 went down", at}, {"b", "Port e1 went down", at}, {"b", "Port e2 went down", at},
	}}
	if got := Analyse(s, true, at); kinds(got) != "ports_many_devices" {
		t.Fatalf("found %+v", got)
	}
	if got := Analyse(s, false, at); len(got) != 0 {
		t.Fatalf("a look at one device: %+v", got)
	}
	a, b := up("a"), up("b")
	a.Expected, a.Current, b.Expected, b.Current = 100e6, 45e6, 100e6, 45e6
	if got := Analyse(Snapshot{Devices: []deviceData{a, b}}, true, at); kinds(got) != "network_traffic_drop" {
		t.Fatalf("found %+v", got)
	}
}

func TestLongEvidenceIsTrimmed(t *testing.T) {
	lines := []string{}
	for i := range maxEvidence + 5 {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	got := trimEvidence(lines)
	if len(got) != maxEvidence+1 || got[maxEvidence] != "and 5 more" {
		t.Fatalf("%v", got)
	}
}

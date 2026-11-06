package trace

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func num(v float64) *float64 { return &v }

func hop(n int, ip string, loss, avg float64) HopStat {
	return HopStat{Hop: n, IP: ip, Sent: 60, Lost: int(loss * 60 / 100), Loss: loss, Avg: num(avg)}
}

func TestDiagnosis(t *testing.T) {
	for _, c := range []struct {
		name    string
		hops    []HopStat
		reached bool
		state   string
		at      int
		says    string
	}{
		{"healthy", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 10), hop(3, "c", 0, 20)}, true, "ok", 0, "healthy"},
		// The classic false alarm: a router ignoring probes.
		{"loss that doesn't carry on", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 40, 10), hop(3, "c", 0, 20)}, true, "ok", 0, "can be ignored"},
		{"loss that starts in the middle", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 30, 10), hop(3, "c", 28, 20), hop(4, "d", 30, 25)}, true, "loss", 2, "starting at hop 2"},
		{"loss from the first hop", []HopStat{hop(1, "a", 20, 1), hop(2, "b", 21, 10)}, true, "loss", 1, "close to this server"},
		{"loss only at the end", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 10), hop(3, "c", 25, 20)}, true, "loss", 3, "only at the destination"},
		{"never gets there", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 10), {Hop: 3, Sent: 60, Lost: 60, Loss: 100}}, false, "unreachable", 2, "hop 2 (b)"},
		{"nothing answers", []HopStat{{Hop: 1, Sent: 5, Lost: 5, Loss: 100}}, false, "unreachable", 0, "not even the first hop"},
		{"too early", []HopStat{{Hop: 1, IP: "a", Sent: 3, Avg: num(1)}}, true, "waiting", 0, "3 of 10"},
		{"nothing yet", nil, false, "waiting", 0, "first trace"},
		{"routing loop", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 5), hop(3, "c", 0, 9), hop(4, "b", 0, 12), hop(5, "c", 0, 15), hop(6, "b", 0, 18), hop(7, "c", 0, 21)}, false, "loop", 2, "hop 2 (b) and hop 3 (c)"},
		{"loop with silent hops after", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 5), hop(3, "c", 0, 9), hop(4, "b", 0, 12), hop(5, "c", 0, 15), {Hop: 6, Sent: 60, Lost: 60, Loss: 100}}, false, "loop", 2, "Routing loop"},
		// Seen once each way isn't a full turn twice.
		{"an address once more", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 5), hop(3, "c", 0, 9), hop(4, "b", 0, 12), {Hop: 5, Sent: 60, Lost: 60, Loss: 100}}, false, "unreachable", 4, "hop 4"},
		// Some routers answer twice in a row, which isn't a loop.
		{"the same router twice", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 5), hop(3, "b", 0, 6), hop(4, "b", 0, 7), {Hop: 5, Sent: 60, Lost: 60, Loss: 100}}, false, "unreachable", 4, "hop 4"},
		// Reaching the destination means no loop, whatever repeats on the way.
		{"reached anyway", []HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 5), hop(3, "c", 0, 9), hop(4, "b", 0, 12), hop(5, "c", 0, 15), hop(6, "d", 0, 20)}, true, "ok", 0, "healthy"},
	} {
		got := Diagnose(c.hops, c.reached, 5, 0)
		if got.State != c.state || got.Hop != c.at || !strings.Contains(got.Summary, c.says) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	got := Diagnose([]HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 90), hop(3, "c", 0, 95)}, true, 5, 50)
	if got.State != "latency" || got.Hop != 2 || !strings.Contains(got.Summary, "hop 2") {
		t.Errorf("latency: %+v", got)
	}
	if got := Diagnose([]HopStat{hop(1, "a", 0, 1), hop(2, "b", 0, 90)}, true, 5, 0); got.State != "ok" {
		t.Errorf("no limit set: %+v", got)
	}
}

func TestStats(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("192.0.2.2")
	ok := func(h int, addr netip.Addr, ms int) Probe {
		return Probe{Hop: h, Address: addr, RTT: time.Duration(ms) * time.Millisecond, Answered: true}
	}
	rounds := []Round{
		{Reached: true, Probes: []Probe{ok(1, a, 2), ok(2, b, 10)}},
		{Reached: true, Probes: []Probe{ok(1, a, 4), {Hop: 2}}},
		{Reached: true, Probes: []Probe{ok(1, a, 6), ok(2, b, 30)}},
		{Reached: true, Probes: []Probe{{Hop: 1}, ok(2, b, 20)}},
	}
	got := Stats(rounds, map[string]string{"192.0.2.1": "gw"})
	if len(got) != 2 || got[0].Name != "gw" || got[0].Sent != 4 || got[0].Lost != 1 || got[0].Loss != 25 || *got[0].Min != 2 || *got[0].Max != 6 || *got[0].Avg != 4 || got[0].Last != nil {
		t.Fatalf("hop 1: %+v", got[0])
	}
	if *got[1].Avg != 20 || *got[1].Last != 20 || got[1].IP != "192.0.2.2" {
		t.Fatalf("hop 2: %+v", got[1])
	}
	// Only as far as the path goes now.
	afterwards := Stats(append(rounds, Round{Reached: true, Probes: []Probe{ok(1, a, 1)}}), nil)
	if len(afterwards) != 1 {
		t.Fatalf("after a shorter route: %+v", afterwards)
	}
}

func TestRoundsThatLoseTheirEnd(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	ok := func(h int) Probe { return Probe{Hop: h, Address: a, RTT: time.Millisecond, Answered: true} }
	m := &memory{}
	full := Round{Reached: true, Probes: []Probe{ok(1), ok(2), ok(3)}}
	if got := m.fill(full); len(got.Probes) != 3 || !got.Reached {
		t.Fatalf("full: %+v", got)
	}
	// Hops 2 and 3 lost: it comes back with two rows, but three were sent.
	short := m.fill(Round{Probes: []Probe{ok(1), {Hop: 2}}})
	if len(short.Probes) != 3 || short.Reached || short.Probes[2].Answered {
		t.Fatalf("short: %+v", short)
	}
	stats := Stats([]Round{full, short}, nil)
	if stats[2].Sent != 2 || stats[2].Lost != 1 || stats[2].Loss != 50 {
		t.Fatalf("the last hop's loss wasn't counted: %+v", stats[2])
	}
	rounds := []Round{full}
	for range reachRounds - 1 {
		rounds = append(rounds, short)
	}
	if !reachedLately(rounds) {
		t.Fatal("missed a few probes, and called it unreachable")
	}
	if reachedLately(append(rounds, short)) {
		t.Fatal("still reachable after a long silence")
	}
	if reachedLately(nil) {
		t.Fatal("no rounds at all")
	}
}

func TestRouteChanges(t *testing.T) {
	m := &memory{}
	one := []string{"a", "b", "c"}
	two := []string{"a", "x", "c"}
	report := func(path []string) bool {
		_, changed := m.noteRoute(path)
		return changed
	}
	for range stableRounds {
		if report(one) {
			t.Fatal("the first path isn't a change")
		}
	}
	// A silent hop isn't a new route.
	if report([]string{"a", "*", "c"}) {
		t.Fatal("a lost probe counted")
	}
	// Traffic balanced across two routes doesn't settle, so it isn't reported each time.
	for range 10 {
		if report(two) {
			t.Fatal("balancing reported")
		}
		if report(one) {
			t.Fatal("balancing reported")
		}
	}
	changes := 0
	for range stableRounds {
		if report(two) {
			changes++
		}
	}
	if changes != 1 {
		t.Fatalf("a settled change: %d", changes)
	}
	if report(two) {
		t.Fatal("reported twice")
	}
	if samePath([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("different lengths")
	}
}

func TestValidatingAPath(t *testing.T) {
	for _, bad := range []Target{{}, {Host: "not a host"}, {Host: "169.254.169.254"}, {Host: "224.0.0.1"}, {Host: "0.0.0.0"}, {Host: "a.example", Method: "gre"}, {Host: "a.example", Port: 70000}, {Host: "a.example", Interval: 7}, {Host: "a.example", MaxHops: 99}, {Host: "a.example", LossWarn: 101}, {Host: "$(id).example"}} {
		if err := validate(&bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	in := Target{Host: " 8.8.8.8 "}
	if err := validate(&in); err != nil || in.Name != "8.8.8.8" || in.Method != "icmp" || in.Interval != 10 || in.MaxHops != 30 {
		t.Errorf("defaults: %+v %v", in, err)
	}
}

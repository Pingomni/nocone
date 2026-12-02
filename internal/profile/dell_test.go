package profile

import (
	"testing"

	"github.com/Pingomni/nocone/internal/snmp"
)

// The probe tells a PowerConnect from an N-series switch, which lists its fans in both makers' tables.
func TestPowerConnectRefinesDell(t *testing.T) {
	l := lib(t)
	dell := l.Identify("1.3.6.1.4.1.674.10895.3030", "")
	if got := l.Refine(dell, "", "", func(oid string) bool { return oid == "1.3.6.1.4.1.89.1.8.0" }).ID; got != "dell-powerconnect" {
		t.Errorf("PowerConnect became %s", got)
	}
	if got := l.Refine(dell, "", "", func(string) bool { return false }).ID; got != "dell" {
		t.Errorf("N-series became %s", got)
	}
	for _, s := range l.Effective(l.Get("dell")) {
		if len(s.ID) > 12 && s.ID[:12] == "powerconnect" {
			t.Errorf("dell reads %s", s.ID)
		}
	}
	if s := specOf(t, "dell-powerconnect", "port-stack"); s.Interval != 1800 {
		t.Errorf("port-stack every %d", s.Interval)
	}
	specOf(t, "dell-powerconnect", "fdb-qbridge")
}

func TestDellCPU(t *testing.T) {
	get := func(specID string, gets ...snmp.Var) []Entity {
		t.Helper()
		m := map[string]snmp.Var{}
		for _, v := range gets {
			m[v.OID] = v
		}
		got, err := Run(fakeWalker{gets: m}, specOf(t, "dell-powerconnect", specID), nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const n = "1.3.6.1.4.1.674.10895.5000.2.6132.1.1.1.1.4."
	text := strVar(n+"9.0", "    5 Secs (  6.510%)   60 Secs (  7.172%)  300 Secs (  6.943%)")
	if got := get("dnos-cpu", text); len(got) != 1 || got[0].Value == nil || *got[0].Value != 7.172 || len(got[0].Attrs) != 0 {
		t.Fatalf("older firmware: %+v", got)
	}
	if got := get("dnos-cpu", text, intVar(n+"11.0", 9)); len(got) != 1 || *got[0].Value != 9 {
		t.Fatalf("newer firmware: %+v", got)
	}
	if got := get("dnos-cpu", strVar(n+"9.0", "none")); len(got) != 0 {
		t.Fatalf("no figure: %+v", got)
	}
	if got := get("dnos-memory", intVar(n+"1.0", 250), intVar(n+"2.0", 1000)); len(got) != 1 || *got[0].Value != 75 {
		t.Fatalf("memory: %+v", got)
	}
	if got := get("powerconnect-cpu", intVar("1.3.6.1.4.1.89.1.8.0", 12)); len(got) != 1 || *got[0].Value != 12 {
		t.Fatalf("PowerConnect: %+v", got)
	}
	if got := get("powerconnect-cpu", intVar("1.3.6.1.4.1.89.1.8.0", 101)); len(got) != 0 {
		t.Fatalf("101 means not measured: %+v", got)
	}
}

// The temperature is in column 9 or 10 by firmware; each switch must give it once.
func TestPowerConnectEnvironment(t *testing.T) {
	const tb = "1.3.6.1.4.1.89.53.15.1"
	for name, vars := range map[string][]snmp.Var{
		"five fans": {intVar(tb+".8.1", 5), intVar(tb+".9.1", 41), intVar(tb+".10.1", 1)},
		"six fans":  {intVar(tb+".8.1", 5), intVar(tb+".9.1", 5), intVar(tb+".10.1", 41), intVar(tb+".11.1", 1)},
	} {
		var all []Entity
		for _, id := range []string{"powerconnect-temperature", "powerconnect-temperature-6fan"} {
			got, err := Run(fakeWalker{tables: map[string][]snmp.Var{tb: vars}}, specOf(t, "dell-powerconnect", id), nil)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, got...)
		}
		if len(all) != 1 || *all[0].Value != 41 || all[0].Name != "Unit 1" {
			t.Errorf("%s: %+v", name, all)
		}
	}
	spec := specOf(t, "dell-powerconnect", "powerconnect-fan")
	ft := spec.Table
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{ft: {
		strVar(ft+".2.67109249", "fan1_unit1"), intVar(ft+".3.67109249", 1), strVar(ft+".2.67109250", "fan2_unit1"), intVar(ft+".3.67109250", 5),
	}}}, spec, nil)
	if err != nil || len(got) != 1 || got[0].Name != "fan1_unit1" || got[0].State != "ok" {
		t.Fatalf("fans: %+v %v", got, err)
	}
}

func TestTapeLibraryIBMTables(t *testing.T) {
	const fr, dr = "1.3.6.1.4.1.2.6.257.1.3.2.1", "1.3.6.1.4.1.2.6.257.1.5.2.1"
	w := fakeWalker{tables: map[string][]snmp.Var{
		fr: {intVar(fr+".3.1", 2), intVar(fr+".4.1", 1), intVar(fr+".28.1", 2), intVar(fr+".28.2", 3)},
		dr: {intVar(dr+".7.1", 1), intVar(dr+".13.1", 2), intVar(dr+".7.2", 2), intVar(dr+".13.2", 3)},
	}}
	got, err := Run(w, specOf(t, "tape-library", "ibm-library-power"), nil)
	if err != nil || len(got) != 1 || got[0].State != "warning" || got[0].Attrs["supply_2"] != "Not installed" {
		t.Fatalf("power: %+v %v", got, err)
	}
	if got, err = Run(w, specOf(t, "tape-library", "ibm-library-drive-link"), nil); err != nil || len(got) != 1 || got[0].StateText != "Link" {
		t.Fatalf("drives: %+v %v", got, err)
	}
}

// Slots have no state, so a cartridge moving raises no event.
func TestTapeSlots(t *testing.T) {
	spec := specOf(t, "tape-library", "sml-slot")
	tb := spec.Table
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{tb: {
		strVar(tb+".2.1", "Slot 1"), intVar(tb+".3.1", 2), intVar(tb+".10.1", 1), intVar(tb+".17.1", 2), strVar(tb+".19.1", "ABC123L7"),
		strVar(tb+".2.2", "Drive 1"), intVar(tb+".3.2", 4), intVar(tb+".10.2", 2),
	}}}, spec, nil)
	if err != nil || len(got) != 2 || got[0].Kind != "tape_slot" || got[0].State != "" || got[0].Attrs["media"] != "present" || got[0].Attrs["label"] != "ABC123L7" || got[0].Attrs["cleaner"] != "" || got[1].Attrs["place"] != "drive" || got[1].Attrs["media"] != "empty" {
		t.Fatalf("slots: %+v %v", got, err)
	}
	ps := specOf(t, "tape-library", "ibm-library-port-b")
	fr := ps.Table
	ports, err := Run(fakeWalker{tables: map[string][]snmp.Var{fr: {intVar(fr+".20.1", 1), strVar(fr+".21.1", "10.0.0.9"), intVar(fr+".4.1", 1)}}}, ps, nil)
	if err != nil || len(ports) != 1 || ports[0].StateText != "Enabled" || ports[0].Attrs["address"] != "10.0.0.9" {
		t.Fatalf("port B: %+v %v", ports, err)
	}
	psu, err := Run(fakeWalker{tables: map[string][]snmp.Var{fr: {intVar(fr+".4.1", 1)}}}, specOf(t, "tape-library", "ibm-library-psu-2"), nil)
	if err != nil || len(psu) != 1 || psu[0].StateText != "Not installed" || psu[0].State != "ok" {
		t.Fatalf("supply: %+v %v", psu, err)
	}
}

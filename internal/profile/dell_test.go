package profile

import (
	"testing"

	"github.com/Pingomni/nocone/internal/snmp"
)

func TestDellCPU(t *testing.T) {
	get := func(specID string, gets ...snmp.Var) []Entity {
		t.Helper()
		m := map[string]snmp.Var{}
		for _, v := range gets {
			m[v.OID] = v
		}
		got, err := Run(fakeWalker{gets: m}, specOf(t, "dell", specID), nil)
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
			got, err := Run(fakeWalker{tables: map[string][]snmp.Var{tb: vars}}, specOf(t, "dell", id), nil)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, got...)
		}
		if len(all) != 1 || *all[0].Value != 41 || all[0].Name != "Unit 1" {
			t.Errorf("%s: %+v", name, all)
		}
	}
	spec := specOf(t, "dell", "powerconnect-fan")
	ft := spec.Table
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{ft: {
		strVar(ft+".2.67109249", "fan1_unit1"), intVar(ft+".3.67109249", 1), strVar(ft+".2.67109250", "fan2_unit1"), intVar(ft+".3.67109250", 5),
	}}}, spec, nil)
	if err != nil || len(got) != 1 || got[0].Name != "fan1_unit1" || got[0].State != "ok" {
		t.Fatalf("fans: %+v %v", got, err)
	}
}

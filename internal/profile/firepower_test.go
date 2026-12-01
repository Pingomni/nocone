package profile

import (
	"testing"

	"github.com/Pingomni/nocone/internal/snmp"
)

// The Firepower chassis tables are indexed by one number, and say what a row is in their columns.
func TestFirepowerChassis(t *testing.T) {
	run := func(specID string, vars func(table string) []snmp.Var) []Entity {
		t.Helper()
		spec := specOf(t, "cisco-ftd", specID)
		got, err := Run(fakeWalker{tables: map[string][]snmp.Var{spec.Table: vars(spec.Table)}}, spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	fans := run("fpr-fan-env", func(tb string) []snmp.Var {
		return []snmp.Var{
			intVar(tb+".7.101", 8640), intVar(tb+".8.101", 1), intVar(tb+".9.101", 1),
			intVar(tb+".7.102", 0), intVar(tb+".8.102", 2), intVar(tb+".9.102", 2),
		}
	})
	if len(fans) != 2 || fans[0].Name != "Fan 1" || fans[0].Value == nil || *fans[0].Value != 8640 || fans[0].State != "ok" || fans[1].State != "critical" || fans[1].StateText != "Inoperable" {
		t.Fatalf("fans: %+v", fans)
	}

	psus := run("fpr-psu-env", func(tb string) []snmp.Var {
		return []snmp.Var{intVar(tb+".4.11", 1), intVar(tb+".5.11", 1), intVar(tb+".4.12", 2), intVar(tb+".5.12", 6)}
	})
	// An empty second bay is how many of these firewalls ship, so it raises nothing.
	if len(psus) != 2 || psus[0].Name != "Power supply 1" || psus[1].StateText != "Not fitted" || psus[1].State != "ok" {
		t.Fatalf("power supplies: %+v", psus)
	}

	faults := run("fpr-fault", func(tb string) []snmp.Var {
		return []snmp.Var{
			strVar(tb+".5.1", "sys/chassis-1/psu-2"), strVar(tb+".11.1", "Power supply 2 in chassis 1 power: off"), intVar(tb+".16.1", 3), intVar(tb+".20.1", 5),
			strVar(tb+".5.2", "sys/chassis-1/fan-1"), strVar(tb+".11.2", "An old fault"), intVar(tb+".16.2", 1), intVar(tb+".20.2", 0),
		}
	})
	if len(faults) != 1 || faults[0].Name != "Power supply 2 in chassis 1 power: off" || faults[0].State != "critical" || faults[0].Attrs["affects"] != "sys/chassis-1/psu-2" {
		t.Fatalf("faults: %+v", faults)
	}

	temps := run("fpr-cpu-temperature", func(tb string) []snmp.Var { return []snmp.Var{intVar(tb+".4.1", 47), intVar(tb+".5.1", 24)} })
	if len(temps) != 1 || *temps[0].Value != 47 || temps[0].Unit != "°C" {
		t.Fatalf("cpu temperature: %+v", temps)
	}

	memory := run("fpr-memory", func(tb string) []snmp.Var {
		return []snmp.Var{intVar(tb+".10.1", 16000000), intVar(tb+".11.1", 4000000)}
	})
	if len(memory) != 1 || memory[0].Value == nil || *memory[0].Value != 25 {
		t.Fatalf("memory: %+v", memory)
	}
}

// A UPS that doesn't measure something answers -1, and that isn't a reading.
func TestScalarNotMeasured(t *testing.T) {
	spec := specOf(t, "apc", "apc-battery-capacity")
	oid := spec.Scalar["value"]
	got, err := Run(fakeWalker{gets: map[string]snmp.Var{oid: intVar(oid, -1)}}, spec, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("not measured: %+v %v", got, err)
	}
	got, err = Run(fakeWalker{gets: map[string]snmp.Var{oid: intVar(oid, 200)}}, spec, nil)
	if err != nil || len(got) != 1 || *got[0].Value != 200 || got[0].Unit != "Ah" {
		t.Fatalf("measured: %+v %v", got, err)
	}
	// The rating comes along as a detail of the load.
	load := specOf(t, "apc", "apc-load")
	got, err = Run(fakeWalker{gets: map[string]snmp.Var{load.Scalar["value"]: intVar(load.Scalar["value"], 34), load.Scalar["rated_va"]: strVar(load.Scalar["rated_va"], "3000")}}, load, nil)
	if err != nil || len(got) != 1 || got[0].Attrs["rated_va"] != "3000" {
		t.Fatalf("load: %+v %v", got, err)
	}
}

package profile

import (
	"math"
	"strconv"
	"testing"

	"github.com/Pingomni/nocone/internal/snmp"
)

// IOS XE files a transceiver's optical power under "other" in the standard sensor table. Cisco's
// own table says it is dBm, so those rows come from there, once.
func TestCiscoOpticalPower(t *testing.T) {
	const standard, physical, cisco = "1.3.6.1.2.1.99.1.1.1", "1.3.6.1.2.1.47.1.1.1.1", "1.3.6.1.4.1.9.9.91.1.1.1.1"
	row := func(table string, index, kind, value int) []snmp.Var {
		return []snmp.Var{intVar(table+".1."+strconv.Itoa(index), kind), intVar(table+".2."+strconv.Itoa(index), 9), intVar(table+".3."+strconv.Itoa(index), 1),
			intVar(table+".4."+strconv.Itoa(index), value), intVar(table+".5."+strconv.Itoa(index), 1)}
	}
	tables := map[string][]snmp.Var{
		standard: append(row(standard, 507, 1, -189), row(standard, 505, 8, 301)...),
		cisco:    append(row(cisco, 507, 14, -189), row(cisco, 505, 8, 301)...),
		physical: {strVar(physical+".7.507", "subslot 0/0 transceiver 10 Rx Power Sensor"), strVar(physical+".7.505", "subslot 0/0 transceiver 10 Temperature Sensor")},
	}
	run := func(w fakeWalker, id string) []Entity {
		t.Helper()
		got, err := Run(w, specOf(t, "cisco", id), nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	w := fakeWalker{tables: tables}
	plain := run(w, "entity-sensor")
	if len(plain) != 1 || plain[0].Unit != "°C" || plain[0].Name != "subslot 0/0 transceiver 10 Temperature Sensor" {
		t.Fatalf("standard table: %+v", plain)
	}
	optical := run(w, "cisco-optical")
	if len(optical) != 1 || optical[0].Unit != "dBm" || optical[0].Value == nil || math.Abs(*optical[0].Value+18.9) > 1e-9 ||
		optical[0].Name != "subslot 0/0 transceiver 10 Rx Power Sensor" || optical[0].Attrs["type"] != "optical power" || optical[0].State != "ok" {
		t.Fatalf("optical power: %+v", optical)
	}
	// Equipment without Cisco's table keeps every row of the standard one.
	delete(tables, cisco)
	if got := run(w, "entity-sensor"); len(got) != 2 {
		t.Fatalf("without Cisco's table: %+v", got)
	}
	if got := run(w, "cisco-optical"); len(got) != 0 {
		t.Fatalf("optical power without Cisco's table: %+v", got)
	}
}

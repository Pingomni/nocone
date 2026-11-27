package poller

import (
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

// The chassis is found by its class, wherever it sits in the table, and its model is read once.
func TestChassisModelIsReadFromTheChassisRow(t *testing.T) {
	const class, model = "1.3.6.1.2.1.47.1.1.1.1.5", "1.3.6.1.2.1.47.1.1.1.1.13"
	w := addressWalker{
		walks: map[string][]snmp.Var{class: {
			{OID: "." + class + ".10", Type: gosnmp.Integer, Value: 0},
			{OID: "." + class + ".46", Type: gosnmp.Integer, Value: 3},
			{OID: "." + class + ".47", Type: gosnmp.Integer, Value: 12},
		}},
		gets: map[string]snmp.Var{model + ".46": {OID: model + ".46", Type: gosnmp.OctetString, Value: []byte("FS-VMW-SW-K9 ")}},
	}
	c := NewCollector(time.Second, 1, nil)
	if got := c.chassisModel(w, "d1"); got != "FS-VMW-SW-K9" {
		t.Fatalf("got %q", got)
	}
	if got := c.chassisModel(addressWalker{}, "d1"); got != "FS-VMW-SW-K9" {
		t.Fatalf("read again within the hour: %q", got)
	}
	if got := c.chassisModel(addressWalker{}, "d2"); got != "" {
		t.Fatalf("a device without a chassis gave %q", got)
	}
}

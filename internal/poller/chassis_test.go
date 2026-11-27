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
	if got := c.identityOf(w, "d1", nil).model; got != "FS-VMW-SW-K9" {
		t.Fatalf("got %q", got)
	}
	if got := c.identityOf(addressWalker{}, "d1", nil).model; got != "FS-VMW-SW-K9" {
		t.Fatalf("read again within the hour: %q", got)
	}
	if got := c.identityOf(addressWalker{}, "d2", nil).model; got != "" {
		t.Fatalf("a device without a chassis gave %q", got)
	}
}

// A vendor MIB that answers is noted; one that doesn't isn't.
func TestProbesThatAnswerAreNoted(t *testing.T) {
	const qnap, netgear = "1.3.6.1.4.1.55062.1.12.3.0", "1.3.6.1.4.1.4526.22.1.0"
	w := addressWalker{gets: map[string]snmp.Var{qnap: {OID: qnap, Type: gosnmp.OctetString, Value: []byte("TS-873A")}, netgear: {OID: netgear, Type: gosnmp.NoSuchObject}}}
	seen := NewCollector(time.Second, 1, nil).identityOf(w, "d1", []string{qnap, netgear})
	if !seen.answers[qnap] || seen.answers[netgear] {
		t.Fatalf("got %v", seen.answers)
	}
}

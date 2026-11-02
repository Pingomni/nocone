package capture

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

type fake []snmp.Var

func (f fake) Walk(string) ([]snmp.Var, error) { return f, nil }

func TestRecordRemovesIdentifyingDetails(t *testing.T) {
	data := fake{
		{OID: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte("core1.acme-bank.example")},
		{OID: ".1.3.6.1.2.1.1.6.0", Type: gosnmp.OctetString, Value: []byte("Acme HQ, 5 Main St")},
		{OID: ".1.3.6.1.2.1.1.1.0", Type: gosnmp.OctetString, Value: []byte("Router at 203.0.113.7, contact admin@acme-bank.example")},
		{OID: ".1.3.6.1.2.1.31.1.1.1.18.1", Type: gosnmp.OctetString, Value: []byte("To Customer Acme Bank")},
		{OID: ".1.3.6.1.2.1.15.3.1.7.203.0.113.7", Type: gosnmp.IPAddress, Value: "203.0.113.7"},
		{OID: ".1.3.6.1.2.1.47.1.1.1.1.11.1", Type: gosnmp.OctetString, Value: []byte("SERIAL123")},
		{OID: ".1.3.6.1.2.1.2.2.1.10.1", Type: gosnmp.Counter32, Value: uint(55)},
		{OID: ".1.3.6.1.2.1.2.2.1.8.1", Type: gosnmp.Integer, Value: 1},
	}
	var out bytes.Buffer
	n, err := Record(data, []string{"1"}, &out)
	if err != nil || n != 8 {
		t.Fatalf("%d %v", n, err)
	}
	text := out.String()
	for _, secret := range []string{"acme", "Acme", "203.0.113.7", "203.0.113", "SERIAL123", "Main St"} {
		if strings.Contains(text, secret) {
			t.Errorf("%q survived:\n%s", secret, text)
		}
	}
	// The same address in an index and in a value must map to the same replacement.
	var mapped string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "1.3.6.1.2.1.15.3.1.7.") {
			parts := strings.Split(line, "|")
			mapped = parts[2]
			if !strings.HasSuffix(parts[0], mapped) {
				t.Fatalf("index and value disagree: %s", line)
			}
		}
	}
	if mapped == "" {
		t.Fatal("BGP row missing")
	}
	if !strings.Contains(text, "1.3.6.1.2.1.2.2.1.10.1|65|55") || !strings.Contains(text, "1.3.6.1.2.1.2.2.1.8.1|2|1") {
		t.Fatalf("data lost:\n%s", text)
	}
}

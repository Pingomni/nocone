package poller

import (
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/snmp"
)

type addressWalker struct {
	walks map[string][]snmp.Var
	gets  map[string]snmp.Var
}

func (w addressWalker) Walk(oid string) ([]snmp.Var, error) { return w.walks[oid], nil }
func (w addressWalker) Get(oids ...string) (map[string]snmp.Var, error) {
	out := map[string]snmp.Var{}
	for _, o := range oids {
		if v, ok := w.gets[o]; ok {
			out[o] = v
		}
	}
	return out, nil
}

// An IPv4 address the old table already lists isn't shown twice, and an address on an interface
// missing from the interface table gets that interface's own name, or says which one it is.
func TestAddressRowsAreTidied(t *testing.T) {
	w := addressWalker{
		walks: map[string][]snmp.Var{"1.3.6.1.2.1.4.20.1.1": {{OID: "1.3.6.1.2.1.4.20.1.1.10.4.100.1", Type: gosnmp.IPAddress, Value: "10.4.100.1"}}},
		gets:  map[string]snmp.Var{"1.3.6.1.2.1.31.1.1.1.1.197": {OID: "1.3.6.1.2.1.31.1.1.1.1.197", Type: gosnmp.OctetString, Value: []byte("loopback0")}},
	}
	rows := []profile.Entity{
		{Name: "10.4.100.1", Attrs: map[string]string{"address": "10.4.100.1", "port": "mgmt1/1/1"}},
		{Name: "10.255.0.254", Attrs: map[string]string{"address": "10.255.0.254", "port": "197"}},
		{Name: "192.0.2.9", Attrs: map[string]string{"address": "192.0.2.9", "port": "238"}},
	}
	rows = withoutListedIPv4(w, profile.Spec{Table: "1.3.6.1.2.1.4.34.1"}, rows)
	nameUnknownInterfaces(w, rows)
	if len(rows) != 2 || rows[0].Attrs["port"] != "loopback0" || rows[1].Attrs["port"] != "Interface 238" {
		t.Fatalf("got %+v", rows)
	}
}

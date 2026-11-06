package profile

import (
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

func byKey(rows []Entity) map[string]Entity {
	out := map[string]Entity{}
	for _, r := range rows {
		out[r.Key] = r
	}
	return out
}

func TestRoutesAndTheDefaultRoute(t *testing.T) {
	spec := Spec{ID: "routes", Kind: "routing", Builtin: "routes"}
	w := fakeWalker{
		gets: map[string]snmp.Var{oidInetRouteNumber: {OID: oidInetRouteNumber, Type: gosnmp.Gauge32, Value: uint(11)}},
		tables: map[string][]snmp.Var{
			// Two defaults: via 158.173.160.225 with policy 0.0, and a connected one, which has no next hop.
			oidInetDefault4: {intVar(oidInetDefault4+".2.0.0.1.4.158.173.160.225", 2), intVar(oidInetDefault4+".2.0.0.1.4.0.0.0.0", 3)},
			oidCidrDefault:  {intVar(oidCidrDefault+".0.10.0.0.1", 2)},
		},
	}
	rows, err := Run(w, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byKey(rows)
	if c := got["routes:count"]; c.Value == nil || *c.Value != 11 || c.Name != "Routes" {
		t.Fatalf("count: %+v", c)
	}
	if d := got["routes:default"]; d.State != "ok" || d.StateText != "Via 158.173.160.225, 10.0.0.1" {
		t.Fatalf("default: %+v", d)
	}

	// A router with routes and no default.
	w.tables = nil
	rows, _ = Run(w, spec, nil)
	if d := byKey(rows)["routes:default"]; d.State != "critical" {
		t.Fatalf("missing: %+v", d)
	}
	// Something that doesn't route at all reports nothing.
	rows, _ = Run(fakeWalker{}, spec, nil)
	if len(rows) != 0 {
		t.Fatalf("not a router: %+v", rows)
	}
}

func TestBGPPrefixes(t *testing.T) {
	peerRow := "0.1.4.10.0.0.1.1.4.10.0.0.2" // instance, local type/address, remote type/address
	j := fakeWalker{tables: map[string][]snmp.Var{
		oidJnxPeerIndex:    {intVar(oidJnxPeerIndex+"."+peerRow, 7)},
		oidJnxPeerRemote:   {{OID: oidJnxPeerRemote + "." + peerRow, Type: gosnmp.OctetString, Value: []byte{10, 0, 0, 2}}},
		oidJnxPeerRemoteAS: {intVar(oidJnxPeerRemoteAS+"."+peerRow, 64512)},
		oidJnxPrefixes: {
			intVar(oidJnxPrefixes+".7.7.1.1", 900), intVar(oidJnxPrefixes+".8.7.1.1", 850), intVar(oidJnxPrefixes+".10.7.1.1", 12), intVar(oidJnxPrefixes+".11.7.1.1", 800),
			intVar(oidJnxPrefixes+".8.7.2.1", 40),
		},
	}}
	rows, err := Run(j, Spec{ID: "juniper-bgp-prefixes", Kind: "bgp_prefixes", Builtin: "juniper-bgp-prefixes"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := byKey(rows)
	v4 := got["juniper-bgp-prefixes:7.1.1"]
	if v4.Name != "10.0.0.2 IPv4 unicast" || v4.Value == nil || *v4.Value != 850 || v4.Attrs["received"] != "900" || v4.Attrs["advertised"] != "12" || v4.Attrs["active"] != "800" || v4.Attrs["remote_as"] != "64512" {
		t.Fatalf("juniper v4: %+v", v4)
	}
	if v6 := got["juniper-bgp-prefixes:7.2.1"]; v6.Name != "10.0.0.2 IPv6 unicast" || *v6.Value != 40 {
		t.Fatalf("juniper v6: %+v", v6)
	}

	c := fakeWalker{tables: map[string][]snmp.Var{oidCiscoPrefixes: {
		intVar(oidCiscoPrefixes+".1.1.4.192.0.2.9.1.1", 700), intVar(oidCiscoPrefixes+".6.1.4.192.0.2.9.1.1", 3),
	}}}
	rows, err = Run(c, Spec{ID: "cisco-bgp-prefixes", Kind: "bgp_prefixes", Builtin: "cisco-bgp-prefixes"}, nil)
	if err != nil || len(rows) != 1 || rows[0].Name != "192.0.2.9 IPv4 unicast" || *rows[0].Value != 700 || rows[0].Attrs["advertised"] != "3" {
		t.Fatalf("cisco: %+v %v", rows, err)
	}
}

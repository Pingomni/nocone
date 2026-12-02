package profile

import (
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

func ipVar(oid string, a, b, c, d byte) snmp.Var {
	return snmp.Var{OID: oid, Type: gosnmp.OctetString, Value: []byte{a, b, c, d}}
}

// Tunnel numbers change at every rekey, so peers are found by address and their tunnels added up.
func TestCiscoVPNPeers(t *testing.T) {
	spec := specOf(t, "cisco-ftd", "cisco-vpn-peers")
	p2, p1 := oidCiscoIPsecTunnel, oidCiscoIKETunnel
	w := fakeWalker{tables: map[string][]snmp.Var{
		p2 + ".5":  {ipVar(p2+".5.101", 203, 0, 113, 5), ipVar(p2+".5.102", 203, 0, 113, 5), ipVar(p2+".5.200", 198, 51, 100, 9)},
		p2 + ".4":  {ipVar(p2+".4.101", 192, 0, 2, 1)},
		p2 + ".10": {intVar(p2+".10.101", 360000), intVar(p2+".10.102", 6000)},
		p2 + ".27": {intVar(p2+".27.101", 1000), intVar(p2+".27.102", 500)},
		p2 + ".40": {intVar(p2+".40.101", 300), intVar(p2+".40.102", 200)},
		p1 + ".8":  {ipVar(p1+".8.7", 203, 0, 113, 5), ipVar(p1+".8.8", 192, 0, 2, 77)},
		p1 + ".9":  {strVar(p1+".9.7", "branch-a.example")},
		p1 + ".16": {intVar(p1+".16.8", 12000)},
	}}
	got, err := Run(w, spec, nil)
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	// Sorted by address: 192.0.2.77 (key exchange only), 198.51.100.9, 203.0.113.5.
	ike, plain, busy := got[0], got[1], got[2]
	if busy.Key != "cisco-vpn-peers:203.0.113.5" || busy.Name != "VPN 203.0.113.5" || busy.Kind != "vpn_tunnel" || busy.State != "ok" || busy.Attrs["tunnels"] != "2" || busy.Attrs["up_for_s"] != "3600" ||
		busy.Attrs["identity"] != "branch-a.example" || busy.Attrs["local"] != "192.0.2.1" || busy.Attrs["role"] != VPNPeerRole || !busy.Counter || *busy.Value != 2000*8 {
		t.Errorf("busy peer: %+v", busy)
	}
	if plain.Attrs["tunnels"] != "1" || plain.Value != nil || plain.StateText != "Up" {
		t.Errorf("peer without counters: %+v", plain)
	}
	if ike.StateText != "Up, no data tunnel" || ike.Attrs["tunnels"] != "0" || ike.Attrs["up_for_s"] != "120" {
		t.Errorf("key exchange only: %+v", ike)
	}
	// Nothing up at all is an answer, not an error: the poller then marks the known peers down.
	if got, err := Run(fakeWalker{}, spec, nil); err != nil || len(got) != 0 {
		t.Errorf("no tunnels: %+v %v", got, err)
	}
}

func TestMikroTikVPNPeers(t *testing.T) {
	spec := specOf(t, "mikrotik", "mikrotik-vpn-peers")
	tb := oidMikroTikIKE
	row := func(i string, state int, a, b, c, d byte, extra ...snmp.Var) []snmp.Var {
		return append([]snmp.Var{intVar(tb+".7."+i, state), ipVar(tb+".16."+i, a, b, c, d), intVar(tb+".11."+i, 2), intVar(tb+".8."+i, 720000), intVar(tb+".6."+i, 2), intVar(tb+".20."+i, 100), intVar(tb+".21."+i, 50)}, extra...)
	}
	var vars []snmp.Var
	vars = append(vars, row("1", 2, 203, 0, 113, 5, strVar(tb+".10.1", "hq.example"))...)
	vars = append(vars, row("2", 1, 198, 51, 100, 9)...)
	vars = append(vars, row("3", 2, 192, 0, 2, 50, ipVar(tb+".19.3", 10, 9, 9, 2))...) // a remote user
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{tb: vars}}, spec, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got[0].Attrs["remote"] != "198.51.100.9" || got[0].State != "warning" || got[0].StateText != "Negotiating" {
		t.Errorf("negotiating: %+v", got[0])
	}
	if e := got[1]; e.State != "ok" || e.Attrs["identity"] != "hq.example" || e.Attrs["protocol"] != "IKEv2" || e.Attrs["tunnels"] != "2" || e.Attrs["up_for_s"] != "7200" || *e.Value != 150*8 {
		t.Errorf("established: %+v", e)
	}
}

package profile

import (
	"math"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

func TestBuiltInProfilesPassLint(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range lib.Lint() {
		t.Error(e)
	}
}

func lintOf(t *testing.T, files map[string]string) []error {
	t.Helper()
	dir := fstest.MapFS{}
	for name, body := range files {
		dir[name] = &fstest.MapFile{Data: []byte(body)}
	}
	lib, err := LoadFS(dir)
	if err != nil {
		return []error{err}
	}
	return lib.Lint()
}

func TestLintCatchesProblems(t *testing.T) {
	good := "id: generic\nname: G\nprovenance: [RFC]\n"
	cases := map[string]string{
		"provenance":  "id: a\nname: A\nextends: generic\n",
		"not an OID":  "id: a\nname: A\nextends: generic\nprovenance: [x]\nmatch: {sys_object_id: [banana]}\n",
		"unknown":     "id: a\nname: A\nextends: nope\nprovenance: [x]\n",
		"must extend": "id: a\nname: A\nprovenance: [x]\n",
		"kind":        "id: a\nname: A\nextends: generic\nprovenance: [x]\nentities: [{id: e, table: 1.2.3}]\n",
		"table":       "id: a\nname: A\nextends: generic\nprovenance: [x]\nentities: [{id: e, kind: k}]\n",
		"level":       "id: a\nname: A\nextends: generic\nprovenance: [x]\nentities: [{id: e, kind: k, table: 1.2, state: 1, states: {'1': {text: x, level: bad}}}]\n",
		"twice":       "id: a\nname: A\nextends: generic\nprovenance: [x]\nentities: [{id: e, kind: k, table: 1.2}, {id: e, kind: k, table: 1.2}]\n",
	}
	for want, body := range cases {
		errs := lintOf(t, map[string]string{"generic.yaml": good, "a.yaml": body})
		joined := ""
		for _, e := range errs {
			joined += e.Error() + "\n"
		}
		if !strings.Contains(joined, want) {
			t.Errorf("%s: lint said %q", want, joined)
		}
	}
	if errs := lintOf(t, map[string]string{"generic.yaml": good, "a.yaml": "id: a\nnme: typo\n"}); len(errs) == 0 {
		t.Error("unknown field accepted")
	}
}

func TestIdentifyPrefersLongestMatch(t *testing.T) {
	dir := fstest.MapFS{
		"generic.yaml": {Data: []byte("id: generic\nname: G\nprovenance: [x]\n")},
		"v.yaml":       {Data: []byte("id: v\nname: V\nextends: generic\nprovenance: [x]\nmatch: {sys_object_id: [1.3.6.1.4.1.9]}\n")},
		"m.yaml":       {Data: []byte("id: m\nname: M\nextends: v\nprovenance: [x]\nmatch: {sys_object_id: [1.3.6.1.4.1.9.1]}\n")},
		"d.yaml":       {Data: []byte("id: d\nname: D\nextends: generic\nprovenance: [x]\nmatch: {sys_descr: '^Acme OS'}\n")},
	}
	lib, err := LoadFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ oid, descr, want string }{
		{".1.3.6.1.4.1.9.1.5", "", "m"},
		{"1.3.6.1.4.1.9.2", "", "v"},
		{"1.3.6.1.4.1.91", "", "generic"}, // a prefix must end on a dot boundary
		{"1.3.6.1.4.1.99", "Acme OS 3", "d"},
		{"", "unknown", "generic"},
	}
	for _, c := range cases {
		if got := lib.Identify(c.oid, c.descr).ID; got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestInheritanceReplacesByID(t *testing.T) {
	dir := fstest.MapFS{
		"generic.yaml": {Data: []byte("id: generic\nname: G\nprovenance: [x]\nentities:\n  - {id: a, kind: one, table: 1.1}\n  - {id: b, kind: two, table: 1.2}\n")},
		"v.yaml":       {Data: []byte("id: v\nname: V\nextends: generic\nprovenance: [x]\nentities:\n  - {id: b, kind: replaced, table: 1.3}\n  - {id: c, kind: three, table: 1.4}\n")},
	}
	lib, err := LoadFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	specs := lib.Effective(lib.Get("v"))
	if len(specs) != 3 || specs[1].Kind != "replaced" || specs[2].Kind != "three" {
		t.Fatalf("effective %+v", specs)
	}
}

type fakeWalker struct {
	tables map[string][]snmp.Var
	gets   map[string]snmp.Var
}

func (f fakeWalker) Walk(oid string) ([]snmp.Var, error)             { return f.tables[oid], nil }
func (f fakeWalker) Get(oids ...string) (map[string]snmp.Var, error) { return f.gets, nil }

func intVar(oid string, n int) snmp.Var { return snmp.Var{OID: oid, Type: gosnmp.Integer, Value: n} }
func strVar(oid, s string) snmp.Var {
	return snmp.Var{OID: oid, Type: gosnmp.OctetString, Value: []byte(s)}
}

func TestRunPercentAllocationAndFilter(t *testing.T) {
	spec := Spec{ID: "s", Kind: "storage", Table: "1.2", Name: "{3}", Value: 6, Percent: 5, Unit: "%", Require: map[int][]string{2: {"4"}}}
	w := fakeWalker{tables: map[string][]snmp.Var{"1.2": {
		intVar("1.2.2.1", 4), strVar("1.2.3.1", "/data"), intVar("1.2.5.1", 200), intVar("1.2.6.1", 50),
		intVar("1.2.2.2", 9), strVar("1.2.3.2", "skip me"), intVar("1.2.5.2", 1), intVar("1.2.6.2", 1),
	}}}
	got, err := Run(w, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "/data" || got[0].Value == nil || *got[0].Value != 25 {
		t.Fatalf("got %+v", got)
	}
}

func TestRunEntitySensorExponentJoinAndState(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var spec Spec
	for _, s := range lib.Effective(lib.Get("generic")) {
		if s.ID == "entity-sensor" {
			spec = s
		}
	}
	const sensor, phys = "1.3.6.1.2.1.99.1.1.1", "1.3.6.1.2.1.47.1.1.1.1"
	w := fakeWalker{tables: map[string][]snmp.Var{
		sensor: {
			intVar(sensor+".1.7", 8), intVar(sensor+".2.7", 9), intVar(sensor+".3.7", 1), intVar(sensor+".4.7", 425), intVar(sensor+".5.7", 1),
			intVar(sensor+".1.8", 4), intVar(sensor+".2.8", 8), intVar(sensor+".3.8", 0), intVar(sensor+".4.8", 3300), intVar(sensor+".5.8", 3),
		},
		phys: {strVar(phys+".1.7", ""), strVar(phys+".7.7", "CPU temp"), strVar(phys+".7.8", "3V3 rail")},
	}}
	got, err := Run(w, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Unit != "°C" || got[1].Unit != "V" {
		t.Fatalf("units %q %q", got[0].Unit, got[1].Unit)
	}
	if got[0].Name != "CPU temp" || *got[0].Value != 42.5 || got[0].State != "ok" || got[0].Attrs["type"] != "temperature" {
		t.Fatalf("temperature %+v value %v", got[0], *got[0].Value)
	}
	if math.Abs(*got[1].Value-3.3) > 1e-9 || got[1].State != "critical" || got[1].StateText != "Not working" {
		t.Fatalf("voltage %+v value %v", got[1], *got[1].Value)
	}
}

func TestFormatsAndIndexAttributes(t *testing.T) {
	spec := Spec{ID: "f", Kind: "fdb", Table: "1.5", Name: "{index}", Attrs: map[string]Attr{
		"vlan": {Index: 1},
		"mac":  {IndexTail: 6, Format: "mac"},
		"ip":   {Col: 2, Format: "ip"},
		"port": {Col: 3, PortName: true},
		"up":   {Col: 4, Format: "ticks"},
	}}
	w := fakeWalker{tables: map[string][]snmp.Var{"1.5": {
		{OID: "1.5.2.10.170.187.204.0.0.1", Type: gosnmp.IPAddress, Value: []byte{192, 0, 2, 1}},
		intVar("1.5.3.10.170.187.204.0.0.1", 7),
		{OID: "1.5.4.10.170.187.204.0.0.1", Type: gosnmp.TimeTicks, Value: uint32(6000)},
	}}}
	got, err := Run(w, spec, map[int]string{7: "Eth7"})
	if err != nil {
		t.Fatal(err)
	}
	a := got[0].Attrs
	if a["vlan"] != "10" || a["mac"] != "aa:bb:cc:00:00:01" || a["ip"] != "192.0.2.1" || a["port"] != "Eth7" || a["up"] != "1m0s" {
		t.Fatalf("attrs %+v", a)
	}
}

func TestScalarSpec(t *testing.T) {
	spec := Spec{ID: "c", Kind: "processor", Name: "CPU", Unit: "%", Scalar: map[string]string{"value": "1.1.0"}}
	w := fakeWalker{gets: map[string]snmp.Var{"1.1.0": intVar("1.1.0", 33)}}
	got, err := Run(w, spec, nil)
	if err != nil || len(got) != 1 || *got[0].Value != 33 {
		t.Fatalf("%+v %v", got, err)
	}
	missing := fakeWalker{gets: map[string]snmp.Var{"1.1.0": {OID: "1.1.0", Type: gosnmp.NoSuchObject}}}
	got, err = Run(missing, spec, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("missing scalar: %+v %v", got, err)
	}
}

func specOf(t *testing.T, profileID, specID string) Spec {
	t.Helper()
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range lib.Effective(lib.Get(profileID)) {
		if s.ID == specID {
			return s
		}
	}
	t.Fatalf("no spec %s in %s", specID, profileID)
	return Spec{}
}

func TestQoSNamesComeThroughAChainOfTables(t *testing.T) {
	spec := specOf(t, "cisco", "cisco-qos-class")
	const stats, objects, classes, policies = "1.3.6.1.4.1.9.9.166.1.15.1.1", "1.3.6.1.4.1.9.9.166.1.5.1.1", "1.3.6.1.4.1.9.9.166.1.7.1.1", "1.3.6.1.4.1.9.9.166.1.1.1.1"
	w := fakeWalker{tables: map[string][]snmp.Var{
		stats:    {intVar(stats+".17.100.200", 900), intVar(stats+".6.100.200", 5000)},
		objects:  {intVar(objects+".2.100.200", 777)},
		classes:  {strVar(classes+".1.777", "VOICE"), strVar(classes+".1.888", "WRONG")},
		policies: {intVar(policies+".3.100", 2), intVar(policies+".4.100", 7)},
	}}
	got, err := Run(w, spec, map[int]string{7: "Gi0/7"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "VOICE" || got[0].Attrs["port"] != "Gi0/7" || got[0].Attrs["direction"] != "output" || *got[0].Value != 900 || got[0].Attrs["before_policy_bytes"] != "5000" {
		t.Fatalf("got %+v", got)
	}
}

func TestLLDPNeighbourGetsItsManagementAddress(t *testing.T) {
	spec := specOf(t, "generic", "lldp-neighbour")
	const remotes, addresses = "1.0.8802.1.1.2.1.4.1.1", "1.0.8802.1.1.2.1.4.2.1"
	w := fakeWalker{tables: map[string][]snmp.Var{
		remotes: {strVar(remotes+".9.0.5.1", "core-sw"), strVar(remotes+".9.0.6.2", "no-address")},
		// An IPv6 address comes first for the first neighbour, and is skipped.
		addresses: {
			intVar(addresses+".3.0.5.1.2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.1", 2),
			intVar(addresses+".3.0.5.1.1.4.10.0.0.9", 2),
		},
	}}
	got, err := Run(w, spec, map[int]string{5: "Eth5", 6: "Eth6"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Attrs["remote_address"] != "10.0.0.9" || got[0].Attrs["local_port"] != "Eth5" {
		t.Fatalf("got %+v", got)
	}
	if _, ok := got[1].Attrs["remote_address"]; ok {
		t.Fatalf("second neighbour got an address: %+v", got[1])
	}
}

func TestPortStackSkipsTopAndBottomRows(t *testing.T) {
	spec := specOf(t, "generic", "port-stack")
	const table = "1.3.6.1.2.1.31.1.2.1"
	w := fakeWalker{tables: map[string][]snmp.Var{table: {
		intVar(table+".3.0.1", 1), intVar(table+".3.5.1", 1), intVar(table+".3.5.2", 1), intVar(table+".3.2.0", 1), intVar(table+".3.9.3", 2),
	}}}
	got, err := Run(w, spec, map[int]string{5: "Port-channel5", 1: "Gi1", 2: "Gi2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Attrs["parent"] != "Port-channel5" || got[1].Attrs["child"] != "Gi2" {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadBalancerAndTunnelStates(t *testing.T) {
	const pool = "1.3.6.1.4.1.3375.2.2.5.6.2.1"
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{pool: {
		strVar(pool+".1.1", "web"), strVar(pool+".9.1", "/Common/node1"), intVar(pool+".4.1", 443), intVar(pool+".5.1", 3),
	}}}, specOf(t, "f5", "f5-pool-member"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "/Common/node1:443" || got[0].State != "critical" || got[0].StateText != "Offline" || got[0].Attrs["pool"] != "web" {
		t.Fatalf("got %+v", got)
	}
	const tunnels = "1.3.6.1.4.1.12356.101.12.2.2.1"
	got, err = Run(fakeWalker{tables: map[string][]snmp.Var{tunnels: {
		strVar(tunnels+".2.1", "hq"), strVar(tunnels+".3.1", "lan"), intVar(tunnels+".20.1", 1),
	}}}, specOf(t, "fortinet", "fortigate-ipsec-tunnel"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "hq lan" || got[0].State != "critical" {
		t.Fatalf("got %+v", got)
	}
}

func TestEIGRPPeerIsNamedByItsAddress(t *testing.T) {
	const peers = "1.3.6.1.4.1.9.9.449.1.4.1.1"
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{peers: {
		{OID: peers + ".3.0.100.0", Type: gosnmp.OctetString, Value: []byte{10, 0, 0, 9}},
	}}}, specOf(t, "cisco", "cisco-eigrp"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "10.0.0.9" {
		t.Fatalf("got %+v", got)
	}
}

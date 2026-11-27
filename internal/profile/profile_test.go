package profile

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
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

// Junos lists software images and device file systems as full disks. Real disks stay, and so does
// a Linux RAID device, which has a similar name.
func TestPretendDisksAreLeftOut(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var spec Spec
	for _, s := range lib.byID["generic"].Entities {
		if s.ID == "hr-storage" {
			spec = s
		}
	}
	var vars []snmp.Var
	names := map[string]bool{
		"/dev/md0.uzip, mounted on: /":                  false,
		"/dev/md8, mounted on: /packages/mnt/jsdn-i386": false,
		"devfs: dev file system, mounted on: /dev":      false,
		"junosprocfs, mounted on: /proc":                false,
		"tmpfs, mounted on: /.mount/mfs":                false,
		"/dev/ad1s1a, mounted on: /var/log":             true,
		"/dev/md15, mounted on: /tmp":                   true,
		"/dev/md0":                                      true,
		"/":                                             true,
	}
	i := 0
	for name := range names {
		i++
		vars = append(vars, intVar(fmt.Sprintf("1.3.6.1.2.1.25.2.3.1.2.%d", i), 0))
		vars[len(vars)-1].Value = ".1.3.6.1.2.1.25.2.1.4"
		vars = append(vars, strVar(fmt.Sprintf("1.3.6.1.2.1.25.2.3.1.3.%d", i), name), intVar(fmt.Sprintf("1.3.6.1.2.1.25.2.3.1.5.%d", i), 100), intVar(fmt.Sprintf("1.3.6.1.2.1.25.2.3.1.6.%d", i), 100))
	}
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{spec.Table: vars}}, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, e := range got {
		kept[e.Name] = true
	}
	for name, want := range names {
		if kept[name] != want {
			t.Errorf("%q kept: %v, want %v", name, kept[name], want)
		}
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

// These are what a CCR2116-12G-4S+ on RouterOS 7 really answered. Its optical table stops at column
// 12, so a filter on a later column threw away every module until this was checked on the device.
func TestMikroTikTablesFromARealRouter(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	const gauge, optical = "1.3.6.1.4.1.14988.1.1.3.100.1", "1.3.6.1.4.1.14988.1.1.19.1.1"
	vars := map[string][]snmp.Var{gauge: {}, optical: {}}
	addGauge := func(index int, name string, value, unit int) {
		vars[gauge] = append(vars[gauge], strVar(fmt.Sprintf("%s.2.%d", gauge, index), name), intVar(fmt.Sprintf("%s.3.%d", gauge, index), value), intVar(fmt.Sprintf("%s.4.%d", gauge, index), unit))
	}
	addGauge(17, "cpu-temperature", 33, 1)
	addGauge(50, "sfp-temperature", 17, 1)
	addGauge(51, "switch-temperature", 25, 1)
	addGauge(54, "fan-state", 0, 6)
	addGauge(7001, "fan1-speed", 4170, 2)
	addGauge(7101, "board-temperature1", 26, 1)
	addGauge(7401, "psu1-state", 0, 6)
	addGauge(7402, "psu2-state", 1, 6)
	addGauge(9000, "made-up-voltage", 121, 3)
	row := map[int]snmp.Var{2: strVar(optical+".2.3", "sfp-sfpplus1"), 3: intVar(optical+".3.3", 0), 4: intVar(optical+".4.3", 0), 5: intVar(optical+".5.3", 85000), 6: intVar(optical+".6.3", 17),
		7: intVar(optical+".7.3", 3334), 8: intVar(optical+".8.3", 5), 9: intVar(optical+".9.3", -2500), 10: intVar(optical+".10.3", -3100), 11: strVar(optical+".11.3", "BTON"), 12: strVar(optical+".12.3", "202412310065")}
	for col := 2; col <= 12; col++ {
		vars[optical] = append(vars[optical], row[col])
	}
	walker := fakeWalker{tables: vars}
	found := map[string]Entity{}
	for _, spec := range lib.Effective(lib.byID["mikrotik"]) {
		if spec.Table != gauge && spec.Table != optical {
			continue
		}
		rows, err := Run(walker, spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if _, dup := found[r.Name]; dup {
				t.Errorf("%s came from two specs", r.Name)
			}
			found[r.Name] = r
		}
	}
	check := func(name string, value float64, unit string) {
		t.Helper()
		r, ok := found[name]
		if !ok {
			t.Errorf("no %s in %v", name, keysOf(found))
			return
		}
		if r.Value == nil || math.Abs(*r.Value-value) > 1e-9 || r.Unit != unit || r.Kind != "sensor" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	check("sfp-temperature", 17, "°C")
	check("switch-temperature", 25, "°C")
	check("board-temperature1", 26, "°C")
	check("fan1-speed", 4170, "rpm")
	check("psu1-state", 0, "")
	check("psu2-state", 1, "")
	check("fan-state", 0, "")
	check("made-up-voltage", 12.1, "V")
	check("sfp-sfpplus1 module temperature", 17, "°C")
	check("sfp-sfpplus1 module voltage", 3.334, "V")
	check("sfp-sfpplus1 laser bias", 5, "mA")
	check("sfp-sfpplus1 transmit power", -2.5, "dBm")
	check("sfp-sfpplus1 receive power", -3.1, "dBm")
	if _, dup := found["cpu-temperature"]; dup {
		t.Error("the CPU temperature is already read, and keeps its history there")
	}
	if r := found["sfp-sfpplus1 receive power"]; r.Attrs["port"] != "sfp-sfpplus1" {
		t.Errorf("not tied to its port: %+v", r.Attrs)
	}
	if m := found["sfp-sfpplus1 module"]; m.Kind != "inventory" || m.Attrs["description"] != "BTON" || m.Attrs["serial"] != "202412310065" {
		t.Errorf("module: %+v", m)
	}
}

func keysOf(m map[string]Entity) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The new IP-MIB table holds the address in its index: 1.4.10.4.100.1 is 10.4.100.1. Each row is
// named after its address, broadcast rows are left out, and IPv6 is read too.
func TestAddressesInTheIndexAreRead(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var spec Spec
	for _, s := range lib.byID["generic"].Entities {
		if s.ID == "ip-address" {
			spec = s
		}
	}
	const table = "1.3.6.1.2.1.4.34.1"
	row := func(index string, ifIndex, kind int) []snmp.Var {
		return []snmp.Var{intVar(table+".3."+index, ifIndex), intVar(table+".4."+index, kind)}
	}
	var vars []snmp.Var
	vars = append(vars, row("1.4.10.4.100.1", 5, 1)...)
	vars = append(vars, row("1.4.10.4.100.255", 5, 3)...)
	vars = append(vars, row("2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.1", 5, 1)...)
	vars = append(vars, row("3.8.192.168.2.1.0.0.0.7", 6, 1)...)
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{table: vars}}, spec, map[int]string{5: "mgmt1/1/1", 6: "vlan120"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, e := range got {
		names[e.Name] = e.Attrs["port"]
	}
	want := map[string]string{"10.4.100.1": "mgmt1/1/1", "2001:db8::1": "mgmt1/1/1", "192.168.2.1": "vlan120"}
	if len(names) != len(want) {
		t.Fatalf("got %v", names)
	}
	for name, port := range want {
		if names[name] != port {
			t.Fatalf("got %v, want %v", names, want)
		}
	}
}

// iLO temperatures are named by where they sit unless the iLO gives its own label, and sensors
// that aren't fitted are left out.
func TestILOTemperaturesAreNamedByPlace(t *testing.T) {
	spec := specOf(t, "hpe-ilo", "ilo-temperature")
	const table = "1.3.6.1.4.1.232.6.2.6.8.1"
	row := func(n, locale, celsius, condition int, label string) []snmp.Var {
		index := "0." + strconv.Itoa(n)
		vars := []snmp.Var{intVar(table+".2."+index, n), intVar(table+".3."+index, locale), intVar(table+".4."+index, celsius), intVar(table+".6."+index, condition)}
		if label != "" {
			vars = append(vars, strVar(table+".8."+index, label))
		}
		return vars
	}
	var vars []snmp.Var
	vars = append(vars, row(1, 11, 22, 2, "01-Inlet Ambient")...)
	vars = append(vars, row(2, 6, 40, 3, "")...)
	vars = append(vars, row(3, 6, -99, 1, "")...)
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{table: vars}}, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sensors, want 2: %+v", len(got), got)
	}
	if got[0].Name != "01-Inlet Ambient" || *got[0].Value != 22 || got[0].State != "ok" {
		t.Fatalf("first sensor %+v", got[0])
	}
	if got[1].Name != "CPU 2" || got[1].State != "warning" || got[1].StateText != "Degraded" {
		t.Fatalf("second sensor %+v", got[1])
	}
}

// A Fabric OS sensor table holds temperatures, fans and power supplies; each spec takes its own.
func TestFabricOSSensorsAreSplitByType(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	const table = "1.3.6.1.4.1.1588.2.1.1.1.1.22.1"
	row := func(i, kind, status, value int, info string) []snmp.Var {
		n := strconv.Itoa(i)
		return []snmp.Var{intVar(table+".2."+n, kind), intVar(table+".3."+n, status), intVar(table+".4."+n, value), strVar(table+".5."+n, info)}
	}
	var vars []snmp.Var
	vars = append(vars, row(1, 1, 4, 35, "SLOT #0: TEMP #1")...)
	vars = append(vars, row(2, 2, 2, 0, "FAN #1")...)
	vars = append(vars, row(3, 3, 4, 1, "Power Supply #1")...)
	vars = append(vars, row(4, 3, 6, 0, "Power Supply #2")...)
	w := fakeWalker{tables: map[string][]snmp.Var{table: vars}}
	for id, want := range map[string][]string{
		"fos-temperature":  {"SLOT #0: TEMP #1 ok"},
		"fos-fan":          {"FAN #1 critical"},
		"fos-power-supply": {"Power Supply #1 ok"},
	} {
		got, err := Run(w, specOf(t, "brocade", id), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range got {
			names = append(names, e.Name+" "+e.State)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("%s: got %v, want %v", id, names, want)
		}
	}
	if p := lib.Identify("1.3.6.1.4.1.1588.2.1.1.170", ""); p == nil || p.ID != "brocade" {
		t.Fatalf("a Connectrix DS-6610B matched %v", p)
	}
	if p := lib.Identify("1.3.6.1.4.1.232.9.4.11", ""); p == nil || p.ID != "hpe-ilo" {
		t.Fatalf("an iLO 5 matched %v", p)
	}
}

// A Firewall Management Center answers as any Linux host does; its chassis model tells it apart.
func TestChassisModelRefinesLinux(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	linux := lib.Identify("1.3.6.1.4.1.8072.3.2.10", "Linux fmc 5.15.155-yocto-standard")
	if linux.ID != "linux" || !lib.HasRefinements(linux) {
		t.Fatalf("got %s", linux.ID)
	}
	for model, want := range map[string]string{"FS-VMW-SW-K9": "cisco-fmc", "FMC1600-K9": "cisco-fmc", "FS-KVM-SW-K9": "cisco-fmc", "": "linux", "PowerEdge R640": "linux"} {
		if got := lib.Refine(linux, "", model, nil).ID; got != want {
			t.Errorf("%q: got %s, want %s", model, got, want)
		}
	}
	cisco := lib.Identify("1.3.6.1.4.1.9.1.2663", "Cisco Firepower Threat Defense, Version 7.4.1")
	if got := lib.Refine(cisco, "Cisco Firepower Threat Defense, Version 7.4.1", "", nil).ID; got != "cisco-ftd" {
		t.Errorf("an FTD became %s", got)
	}
	if got := lib.Refine(cisco, "Cisco IOS Software, C2960X Software", "", nil).ID; got != "cisco" {
		t.Errorf("a Catalyst became %s", got)
	}
}

// A NAS that reports itself as Linux is found by its vendor MIB answering, and the newer QNAP
// MIB wins where both answer.
func TestProbeRefinesLinux(t *testing.T) {
	lib, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	linux := lib.Identify("1.3.6.1.4.1.8072.3.2.10", "Linux nas 4.14.24-qnap")
	answering := func(oids ...string) func(string) bool {
		return func(oid string) bool { return slices.Contains(oids, oid) }
	}
	for want, oids := range map[string][]string{
		"qnap":             {"1.3.6.1.4.1.55062.1.12.3.0", "1.3.6.1.4.1.24681.1.3.12.0"},
		"qnap-legacy":      {"1.3.6.1.4.1.24681.1.3.12.0"},
		"netgear-readynas": {"1.3.6.1.4.1.4526.22.1.0"},
		"linux":            nil,
	} {
		if got := lib.Refine(linux, "", "", answering(oids...)).ID; got != want {
			t.Errorf("%v: got %s, want %s", oids, got, want)
		}
	}
	if p := lib.Identify("1.3.6.1.4.1.4526.100.16", ""); p.ID != "netgear-readynas" {
		t.Errorf("ReadyNAS OS matched %s", p.ID)
	}
}

// ReadyNAS reports °F; it's shown in °C. Its states come in either case.
func TestReadyNASTemperatureAndStates(t *testing.T) {
	const disks = "1.3.6.1.4.1.4526.22.3.1"
	vars := []snmp.Var{strVar(disks+".3.1", "1"), strVar(disks+".9.1", "Online"), intVar(disks+".10.1", 104)}
	w := fakeWalker{tables: map[string][]snmp.Var{disks: vars}}
	temps, err := Run(w, specOf(t, "netgear-readynas", "readynas-disk-temperature"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(temps) != 1 || math.Abs(*temps[0].Value-40) > 0.01 {
		t.Fatalf("104 °F read as %+v", temps)
	}
	states, err := Run(w, specOf(t, "netgear-readynas", "readynas-disk"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].State != "ok" || states[0].Name != "Disk 1" {
		t.Fatalf("got %+v", states)
	}
}

// FortiGate names its hardware sensors but gives no type, so each reading is sorted by its name.
func TestFortiGateSensorsAreSortedByName(t *testing.T) {
	const table = "1.3.6.1.4.1.12356.101.4.3.2.1"
	var vars []snmp.Var
	for i, row := range [][3]string{{"CPU ON-DIE Temp", "52", "0"}, {"FAN1", "4650", "0"}, {"+12V", "12.1", "0"}, {"VCC 1.05V", "1.04", "1"}, {"PS1 Status", "0", "1"}, {"TD1", "38", "0"}} {
		n := strconv.Itoa(i + 1)
		vars = append(vars, strVar(table+".2."+n, row[0]), strVar(table+".3."+n, row[1]), intVar(table+".4."+n, map[string]int{"0": 0, "1": 1}[row[2]]))
	}
	w := fakeWalker{tables: map[string][]snmp.Var{table: vars}}
	for id, want := range map[string][]string{
		"fortigate-temperature":  {"CPU ON-DIE Temp ok", "TD1 ok"},
		"fortigate-fan":          {"FAN1 ok"},
		"fortigate-voltage":      {"+12V ok", "VCC 1.05V critical"},
		"fortigate-power-supply": {"PS1 Status critical"},
	} {
		got, err := Run(w, specOf(t, "fortinet", id), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range got {
			names = append(names, e.Name+" "+e.State)
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: got %v, want %v", id, names, want)
		}
	}
}

// A single value can be shown as a share of another, and a model with nothing to measure against
// gives nothing rather than a division by zero.
func TestScalarAgainstTotal(t *testing.T) {
	spec := specOf(t, "fortinet", "fortigate-disk")
	got, err := Run(fakeWalker{gets: map[string]snmp.Var{
		"1.3.6.1.4.1.12356.101.4.1.6.0": intVar("1.3.6.1.4.1.12356.101.4.1.6.0", 25),
		"1.3.6.1.4.1.12356.101.4.1.7.0": intVar("1.3.6.1.4.1.12356.101.4.1.7.0", 100),
	}}, spec, nil)
	if err != nil || len(got) != 1 || *got[0].Value != 25 {
		t.Fatalf("got %+v, %v", got, err)
	}
	got, err = Run(fakeWalker{gets: map[string]snmp.Var{
		"1.3.6.1.4.1.12356.101.4.1.6.0": intVar("1.3.6.1.4.1.12356.101.4.1.6.0", 0),
		"1.3.6.1.4.1.12356.101.4.1.7.0": intVar("1.3.6.1.4.1.12356.101.4.1.7.0", 0),
	}}, spec, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("a model without a disk gave %+v, %v", got, err)
	}
	if p := lib(t).Identify("1.3.6.1.4.1.19746.3.1.42", ""); p.ID != "datadomain" {
		t.Fatalf("a Data Domain matched %s", p.ID)
	}
}

func lib(t *testing.T) *Library {
	t.Helper()
	l, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// A tape library is found by its library MIB answering, whichever maker's ID it reports.
func TestTapeLibraryRefinesDellAndUnknown(t *testing.T) {
	l := lib(t)
	answers := func(oid string) bool { return oid == "1.3.6.1.4.1.14851.3.1.3.1.0" }
	for _, oid := range []string{"1.3.6.1.4.1.674.10893.2.102", "1.3.6.1.4.1.99999.1", "1.3.6.1.4.1.8072.3.2.10"} {
		p := l.Identify(oid, "")
		if !l.HasRefinements(p) {
			t.Fatalf("%s (%s) can't be refined", oid, p.ID)
		}
		if got := l.Refine(p, "", "", answers).ID; got != "tape-library" {
			t.Errorf("%s: got %s", oid, got)
		}
	}
	if got := l.Refine(l.Identify("1.3.6.1.4.1.674.10893.2.102", ""), "", "", nil).ID; got != "dell" {
		t.Errorf("a Dell switch became %s", got)
	}
}

// A single reading can carry details, such as when a UPS battery was last replaced.
func TestScalarDetails(t *testing.T) {
	spec := specOf(t, "apc", "apc-battery-replace")
	got, err := Run(fakeWalker{gets: map[string]snmp.Var{
		"1.3.6.1.4.1.318.1.1.1.2.2.4.0": intVar("1.3.6.1.4.1.318.1.1.1.2.2.4.0", 1),
		"1.3.6.1.4.1.318.1.1.1.2.1.3.0": strVar("1.3.6.1.4.1.318.1.1.1.2.1.3.0", "01/07/2021"),
	}}, spec, nil)
	if err != nil || len(got) != 1 || got[0].State != "ok" || got[0].Attrs["last_replaced"] != "01/07/2021" {
		t.Fatalf("got %+v, %v", got, err)
	}
	runtime := specOf(t, "apc", "apc-runtime")
	got, err = Run(fakeWalker{gets: map[string]snmp.Var{"1.3.6.1.4.1.318.1.1.1.2.2.3.0": {OID: "1.3.6.1.4.1.318.1.1.1.2.2.3.0", Type: gosnmp.TimeTicks, Value: uint32(24000)}}}, runtime, nil)
	if err != nil || len(got) != 1 || math.Abs(*got[0].Value-4) > 0.01 {
		t.Fatalf("4 minutes of runtime read as %+v, %v", got, err)
	}
}

// Memory reported only as total and free is shown as the share used, and optical power in
// microwatts is shown in dBm.
func TestFreeAndTotalAndMilliwatts(t *testing.T) {
	mem := Spec{ID: "m", Kind: "memory", Unit: "%", Scalar: map[string]string{"total": "1.1.0", "free": "1.2.0"}}
	got, err := Run(fakeWalker{gets: map[string]snmp.Var{"1.1.0": intVar("1.1.0", 1000), "1.2.0": intVar("1.2.0", 250)}}, mem, nil)
	if err != nil || len(got) != 1 || math.Abs(*got[0].Value-75) > 0.01 {
		t.Fatalf("memory %+v %v", got, err)
	}
	optic := Spec{ID: "o", Kind: "sensor", Unit: "dBm", Table: "1.5", Value: 2, Scale: 0.001, ToDBm: true}
	got, err = Run(fakeWalker{tables: map[string][]snmp.Var{"1.5": {intVar("1.5.2.1", 500), intVar("1.5.2.2", 0)}}}, optic, nil)
	if err != nil || len(got) != 2 || math.Abs(*got[0].Value-(-3.0103)) > 0.01 || got[1].Value != nil {
		t.Fatalf("optics %+v %v", got, err)
	}
}

// A firewall without failover shows no failover rows; a pair shows both units. Only connections in
// use are counted, not the peak.
func TestFTDFailoverAndConnections(t *testing.T) {
	const hw, conn = "1.3.6.1.4.1.9.9.147.1.2.1.1.1", "1.3.6.1.4.1.9.9.147.1.2.2.2.1"
	w := fakeWalker{tables: map[string][]snmp.Var{
		hw: {
			strVar(hw+".2.6", "Failover LAN Interface"), intVar(hw+".3.6", 3), strVar(hw+".4.6", "Failover Off"),
			strVar(hw+".2.7", "Primary unit (this device)"), intVar(hw+".3.7", 9), strVar(hw+".4.7", "Active unit"),
		},
		conn: {intVar(conn+".5.40.6", 1234), intVar(conn+".5.40.7", 9999)},
	}}
	failover, err := Run(w, specOf(t, "cisco-ftd", "ftd-failover"), nil)
	if err != nil || len(failover) != 1 || failover[0].StateText != "Active" {
		t.Fatalf("failover %+v %v", failover, err)
	}
	inUse, err := Run(w, specOf(t, "cisco-ftd", "ftd-connections"), nil)
	if err != nil || len(inUse) != 1 || *inUse[0].Value != 1234 {
		t.Fatalf("connections %+v %v", inUse, err)
	}
}

package profile

import (
	"strings"
	"testing"

	"github.com/Pingomni/nocone/internal/snmp"
)

func TestServicesFromExtendLines(t *testing.T) {
	spec := Spec{ID: "linux-services", Kind: "service", Extend: "nocone-services"}
	lines := []string{
		"nginx.service|loaded|active|running|enabled|forking|success|1793860588|0|2460949|1",
		"mysql.service|loaded|failed|failed|enabled|notify|exit-code|1793860000|3|0|1",
		"cloud-init.service|loaded|active|exited|enabled|oneshot|success|1792745709|0|0|0",
		"redis-server.service|not-found|inactive|dead|||success||0|0|1",
		"apache2.service|not-found|inactive|dead|||success||0|0|0",
		"named.service|loaded|inactive|dead|enabled|notify|success||0|0|0",
		"e2scrub_reap.service|loaded|inactive|dead|enabled|oneshot|success||0|0|0",
		"packagekit.service|loaded|inactive|dead|static|dbus|success|1793860700|0|0|0",
		"dnsdist.service|loaded|activating|start|enabled|notify|success||1|0|0",
		"garbage without bars",
	}
	index := extendIndex("nocone-services")
	var vars []snmp.Var
	for i, l := range lines {
		vars = append(vars, strVar(nsExtendOutLine+"."+index+"."+string(rune('1'+i)), l))
	}
	// Another extend's output is left alone.
	vars = append(vars, strVar(nsExtendOutLine+"."+extendIndex("other")+".1", "nginx.service|loaded|failed|failed|enabled|simple|x|1|0|0|0"))
	if !strings.HasPrefix(index, "15.110.111.99.111.110.101") {
		t.Fatalf("index %s", index)
	}
	got, err := Run(fakeWalker{tables: map[string][]snmp.Var{nsExtendOutLine: vars}}, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Entity{}
	for _, e := range got {
		byName[e.Name] = e
	}
	want := map[string]string{"nginx": "ok Running", "mysql": "critical Failed", "redis-server": "critical Not installed", "named": "critical Stopped", "dnsdist": "warning Starting"}
	if len(byName) != len(want) {
		t.Fatalf("got %d services: %+v", len(byName), byName)
	}
	for name, state := range want {
		e, ok := byName[name]
		if !ok || e.State+" "+e.StateText != state {
			t.Errorf("%s: %+v", name, e)
		}
	}
	n := byName["nginx"]
	if n.Key != "linux-services:nginx" || n.Kind != "service" || n.Attrs["since"] != "1793860588" || n.Attrs["pid"] != "2460949" || n.Attrs["watched"] != "1" {
		t.Errorf("nginx attrs: %+v", n)
	}
	if byName["mysql"].Attrs["restarts"] != "3" || byName["named"].Attrs["stopped"] != "1" {
		t.Errorf("mysql %+v named %+v", byName["mysql"].Attrs, byName["named"].Attrs)
	}
}

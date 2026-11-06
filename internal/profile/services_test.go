package profile

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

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
		"polkit.service|loaded|active|running|static|dbus|success|1793860700|0|2460964|0",
		"systemd-journald.service|loaded|active|running|static|notify|success|1793860700|0|2460935|0",
		"php8.3-fpm.service|loaded|active|running|enabled|notify|success|1793860700|0|5000|0",
		"my-own-app.service|loaded|active|running|enabled|simple|success|1793860700|0|5001|1",
		"my-other-app.service|loaded|active|running|enabled|simple|success|1793860700|0|5002|0",
		"dnsone-api.service|loaded|active|running|enabled|simple|success|1793860700|0|5003|0|/etc/systemd/system/dnsone-api.service",
		"cron.service|loaded|active|running|enabled|simple|success|1793860700|0|5004|0|/usr/lib/systemd/system/cron.service",
		"ssh.service|loaded|active|running|enabled|notify|success|1793860700|0|5005|0|/usr/lib/systemd/system/ssh.service",
		"dnsone-sync.service|loaded|activating|start|static|oneshot|success||0|5006|0|/etc/systemd/system/dnsone-sync.service",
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
	// Only main applications and watched services: the system's own units and unknown ones are left out.
	want := map[string]string{"nginx": "ok Running", "mysql": "critical Failed", "redis-server": "critical Not installed", "named": "critical Stopped", "dnsdist": "warning Starting", "php8.3-fpm": "ok Running", "my-own-app": "ok Running", "dnsone-api": "ok Running", "ssh": "ok Running"}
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

func TestMainServiceNames(t *testing.T) {
	for name, want := range map[string]bool{"nginx": true, "postgresql@16-main": true, "php8.3-fpm": true, "wg-quick@wg0": true, "openvpn-server@office": true,
		"nginx-helper": false, "polkit": false, "systemd-resolved": false, "user@1000": false, "dbus": false, "php": false} {
		if got := isMainService(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestServiceUsageAndAppFigures(t *testing.T) {
	spec := Spec{ID: "linux-services", Kind: "service", Extend: "nocone-services"}
	line := "nginx.service|loaded|active|running|enabled|forking|success|1793860588|0|2460949|0|/usr/lib/systemd/system/nginx.service|13107863000|12980224|6"
	service, ok := serviceLine(spec, line)
	if !ok {
		t.Fatal("nginx dropped")
	}
	got := map[string]Entity{}
	for _, e := range serviceUsage(spec, service, line) {
		got[e.Attrs["metric"]] = e
	}
	if len(got) != 3 || !got["cpu"].Counter || *got["cpu"].Value != 1310.7863 || got["cpu"].Unit != "%" || got["cpu"].Key != "linux-services:nginx:cpu" {
		t.Fatalf("cpu: %+v", got["cpu"])
	}
	if mb := *got["memory"].Value; mb < 12.37 || mb > 12.38 || got["tasks"].Kind != "app_metric" || *got["tasks"].Value != 6 {
		t.Fatalf("memory %v, tasks %+v", mb, got["tasks"])
	}
	// A stopped service uses nothing worth graphing, and an old script's shorter lines give nothing.
	stopped := Entity{State: "critical"}
	if serviceUsage(spec, stopped, line) != nil || serviceUsage(spec, service, "nginx.service|loaded|active|running|enabled|forking|success|1|0|1|0") != nil {
		t.Error("usage where there should be none")
	}

	apps := Spec{ID: "linux-app-stats", Kind: "app_metric", Extend: "nocone-app-stats"}
	index := extendIndex("nocone-app-stats")
	lines := []string{"nginx|requests|123456|c|/s|Requests", "redis|memory|1048576|g|B|Memory used", "bad app|x|1|g||", "nginx|connections|-1|g||", "mysql|queries|abc|c|/s|Queries", "nginx|x|1|q||"}
	var vars []snmp.Var
	for i, l := range lines {
		vars = append(vars, strVar(nsExtendOutLine+"."+index+"."+string(rune('1'+i)), l))
	}
	rows, err := Run(fakeWalker{tables: map[string][]snmp.Var{nsExtendOutLine: vars}}, apps, nil)
	if err != nil || len(rows) != 2 {
		t.Fatalf("app figures: %+v %v", rows, err)
	}
	if rows[0].Key != "linux-app-stats:nginx:requests" || !rows[0].Counter || rows[0].Name != "Requests" || rows[0].Attrs["app"] != "nginx" || rows[1].Counter || rows[1].Unit != "B" {
		t.Errorf("rows: %+v", rows)
	}
}

func TestVersions(t *testing.T) {
	spec := Spec{ID: "linux-versions", Kind: "app_version", Extend: "nocone-versions"}
	lines := []string{
		"app|nginx|1.24.0|nginx|1.24.0-2ubuntu7.19",
		"app|postgresql@16-main|16.15|postgresql-16|16.15-0ubuntu0.24.04.1",
		"runtime|php|8.3.6|/usr/bin/php8.3|4",
		"runtime|nodejs|20.11.1|/usr/bin/node|2",
		"runtime|cobol|1.0|/usr/bin/cobc|0",
		"app|bad name;rm|1.0|x|1.0",
		"app|x|$(id)|x|1",
		"garbage",
	}
	vars := make([]snmp.Var, len(lines))
	for i, l := range lines {
		vars[i] = snmp.Var{OID: nsExtendOutLine + "." + extendIndex("nocone-versions") + "." + strconv.Itoa(i+1), Type: gosnmp.OctetString, Value: []byte(l)}
	}
	rows, err := Run(fakeWalker{tables: map[string][]snmp.Var{nsExtendOutLine: vars}}, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("%+v", rows)
	}
	if r := rows[1]; r.Kind != "app_version" || r.Attrs["unit"] != "postgresql@16-main" || r.Attrs["version"] != "16.15" || r.Attrs["package"] != "postgresql-16" {
		t.Errorf("app: %+v", r)
	}
	if r := rows[2]; r.Kind != "runtime" || r.Name != "PHP 8.3.6" || *r.Value != 4 || r.Attrs["runtime"] != "php" || r.Attrs["path"] != "/usr/bin/php8.3" || r.Key != "linux-versions:runtime:php:8.3.6" {
		t.Errorf("runtime: %+v", r)
	}
	if rows[3].Name != "Node.js 20.11.1" {
		t.Errorf("node: %+v", rows[3])
	}
}

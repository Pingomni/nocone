package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/capture"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/simulator"
	"github.com/Pingomni/nocone/internal/snmp"
	"github.com/Pingomni/nocone/internal/support"
)

// healthServer is a test server with the fault recorder attached, and "admin" as platform administrator.
func healthServer(t *testing.T) (base string, admin *http.Cookie, rec *faults.Recorder, captures *support.Captures, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	rec = faults.NewRecorder()
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		captures = support.NewCaptures(ctx, p, s.devices)
		s.UseSupport(rec, captures)
	})
	if _, err := pool.Exec(ctx, `TRUNCATE system_faults, problem_reports`); err != nil {
		t.Fatal(err)
	}
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auth.SetPlatformAdmin(ctx, pool, "admin", false) })
	return srv.URL + "/api/v1", loginAs(t, srv.URL, "admin"), rec, captures, pool
}

type healthView struct {
	Faults      []faults.Fault  `json:"faults"`
	Reports     []faults.Report `json:"reports"`
	Unsupported []support.Model `json:"unsupported"`
}

func readHealth(t *testing.T, base string, cookie *http.Cookie) healthView {
	t.Helper()
	res := get(t, base+"/platform/health", cookie)
	text := readAll(t, res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("health: %d %s", res.StatusCode, text)
	}
	var view healthView
	if err := json.Unmarshal([]byte(text), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestSystemHealthCollectsServerAndBrowserFaults(t *testing.T) {
	base, admin, rec, _, _ := healthServer(t)
	addUser(t, "Acme", "viewer1", "viewer")
	viewer := loginAs(t, strings.TrimSuffix(base, "/api/v1"), "viewer1")

	// The page is the installation administrator's alone.
	if res := get(t, base+"/platform/health", viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer read system health: %d", res.StatusCode)
	}
	if res := get(t, base+"/platform/health"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", res.StatusCode)
	}
	if res := post(t, base+"/client-errors", `{"message":"x"}`, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a stranger reported a browser error: %d", res.StatusCode)
	}

	// Anyone signed in can have a browser error. The same one from two pages and two builds is one fault.
	for _, body := range []string{
		`{"message":"TypeError: Cannot read properties of undefined (reading 'ports')","stack":"TypeError: Cannot read properties of undefined (reading 'ports')\n    at PortTable (https://noc.example/assets/index-C3x9aB2k.js:10:5)","page":"/devices/7f3c1a52-0b1e-4c7d-9a44-1c2d3e4f5a6b"}`,
		`{"message":"TypeError: Cannot read properties of undefined (reading 'ports')","stack":"TypeError: Cannot read properties of undefined (reading 'ports')\n    at PortTable (https://noc.example/assets/index-Zq81LmP0.js:31:8)","page":"/devices/11111111-2222-3333-4444-555555555555"}`,
	} {
		if res := post(t, base+"/client-errors", body, nil, viewer); res.StatusCode != http.StatusNoContent {
			t.Fatalf("browser error: %d %s", res.StatusCode, readAll(t, res))
		}
	}
	if res := post(t, base+"/client-errors", `{"message":""}`, nil, viewer); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty browser error: %d", res.StatusCode)
	}
	// What the server logs lands in the same place.
	log := slog.New(rec.Handler(slog.NewJSONHandler(io.Discard, nil)))
	log.Error("poll device", "device", "d1", "error", errors.New("value out of range: underflow"))
	log.Error("poll device", "device", "d2", "error", errors.New("value out of range: underflow"))

	view := readHealth(t, base, admin)
	if len(view.Faults) != 2 {
		t.Fatalf("want 2 faults, got %+v", view.Faults)
	}
	var browser, server faults.Fault
	for _, f := range view.Faults {
		if f.Source == faults.Browser {
			browser = f
		} else {
			server = f
		}
	}
	if browser.Count != 2 || !strings.Contains(browser.Detail, "Page: /devices/<id>") || strings.Contains(browser.Detail, "viewer1") {
		t.Fatalf("browser fault: %+v", browser)
	}
	if server.Count != 2 || server.Title != "poll device: value out of range: underflow" || server.Level != "error" {
		t.Fatalf("server fault: %+v", server)
	}

	// Marked fixed, it leaves the list. When it happens again, it is back with its whole history.
	if res := post(t, base+"/platform/health/faults/"+server.ID+"/resolve", ``, nil, viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer marked a fault fixed: %d", res.StatusCode)
	}
	if res := post(t, base+"/platform/health/faults/"+server.ID+"/resolve", ``, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("resolve: %d", res.StatusCode)
	}
	if view = readHealth(t, base, admin); len(view.Faults) != 1 || view.Faults[0].Source != faults.Browser {
		t.Fatalf("after resolving: %+v", view.Faults)
	}
	log.Error("poll device", "device", "d3", "error", errors.New("value out of range: underflow"))
	view = readHealth(t, base, admin)
	if len(view.Faults) != 2 {
		t.Fatalf("the fault that came back isn't shown: %+v", view.Faults)
	}
	for _, f := range view.Faults {
		if f.Source == faults.Server && f.Count != 3 {
			t.Fatalf("count after coming back: %d", f.Count)
		}
	}
	if res := post(t, base+"/platform/health/faults/resolve", ``, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("resolve all: %d", res.StatusCode)
	}
	if view = readHealth(t, base, admin); len(view.Faults) != 0 {
		t.Fatalf("after resolving all: %+v", view.Faults)
	}
}

func TestRequestPanicIsRecordedAndAnswered(t *testing.T) {
	rec := faults.NewRecorder()
	previous := slog.Default()
	slog.SetDefault(slog.New(rec.Handler(slog.NewJSONHandler(io.Discard, nil))))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s := &Server{recorder: rec}
	handler := s.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		var nothing map[string]int
		nothing["boom"] = 1
	}))
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	res := get(t, srv.URL+"/anything")
	if res.StatusCode != http.StatusInternalServerError || !strings.Contains(readAll(t, res), "Something went wrong") {
		t.Fatalf("a panic wasn't answered: %d", res.StatusCode)
	}
	lines := rec.Recent()
	if len(lines) != 1 || lines[0].Message != "request crashed" || !strings.Contains(lines[0].Fields, "assignment to entry in nil map") || !strings.Contains(lines[0].Fields, "health_test.go") {
		t.Fatalf("the panic wasn't recorded with its stack: %+v", lines)
	}
}

func TestProblemReportsReachTheAdministrator(t *testing.T) {
	base, admin, _, _, _ := healthServer(t)
	addUser(t, "Acme", "viewer2", "viewer")
	viewer := loginAs(t, strings.TrimSuffix(base, "/api/v1"), "viewer2")

	if res := post(t, base+"/problem-reports", `{"description":"   "}`, nil, viewer); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty report: %d", res.StatusCode)
	}
	if res := post(t, base+"/problem-reports", `{"description":"`+strings.Repeat("a", 4001)+`"}`, nil, viewer); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("long report: %d", res.StatusCode)
	}
	if res := post(t, base+"/problem-reports", `{"description":"The traffic graph of port 3 is empty since yesterday.","page":"/devices/abc/ports/3"}`, map[string]string{"User-Agent": "TestBrowser/1"}, viewer); res.StatusCode != http.StatusNoContent {
		t.Fatalf("report: %d %s", res.StatusCode, readAll(t, res))
	}
	view := readHealth(t, base, admin)
	if len(view.Reports) != 1 {
		t.Fatalf("reports: %+v", view.Reports)
	}
	r := view.Reports[0]
	if r.Username != "viewer2" || r.Organization != "Acme" || r.Page != "/devices/abc/ports/3" || r.Browser != "TestBrowser/1" || !strings.Contains(r.Description, "port 3") {
		t.Fatalf("report: %+v", r)
	}
	if res := post(t, base+"/platform/health/reports/"+r.ID+"/close", ``, nil, viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer closed a report: %d", res.StatusCode)
	}
	if res := post(t, base+"/platform/health/reports/"+r.ID+"/close", ``, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("close: %d", res.StatusCode)
	}
	if view = readHealth(t, base, admin); len(view.Reports) != 0 {
		t.Fatalf("after closing: %+v", view.Reports)
	}
	fixed := readAll(t, get(t, base+"/platform/health/fixed", admin))
	if !strings.Contains(fixed, "port 3") {
		t.Fatalf("the closed report is gone: %s", fixed)
	}
}

// fakeDevice answers a recording with a few values that hold things a customer wouldn't want sent.
type fakeDevice struct{ fail map[string]bool }

func (f fakeDevice) Walk(oid string) ([]snmp.Var, error) {
	if f.fail[oid] {
		return nil, errors.New("request timeout")
	}
	switch oid {
	case "1.3.6.1.2.1.1":
		return []snmp.Var{
			{OID: "1.3.6.1.2.1.1.1.0", Type: gosnmp.OctetString, Value: []byte("ExampleOS 9.1 on X-5000")},
			{OID: "1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte("core-router-paris")},
			{OID: "1.3.6.1.2.1.1.4.0", Type: gosnmp.OctetString, Value: []byte("jean@customer.example")},
		}, nil
	case "1.3.6.1.4.1":
		return []snmp.Var{{OID: "1.3.6.1.4.1.99999.1.1.0", Type: gosnmp.Integer, Value: 42}, {OID: "1.3.6.1.4.1.99999.1.2.0", Type: gosnmp.OctetString, Value: []byte("uplink to 10.44.55.66")}}, nil
	}
	return nil, nil
}

func TestUnsupportedDeviceIsListedRecordedAndInTheSupportFile(t *testing.T) {
	base, admin, rec, captures, pool := healthServer(t)
	root := strings.TrimSuffix(base, "/api/v1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "s3cret-community", Name: "sw1", Ports: 1})
	if err != nil {
		t.Fatal(err)
	}
	res := post(t, base+"/devices", `{"host":"127.0.0.1","port":`+itoa(sim.Port())+`,"display_name":"Paris core","snmp":{"version":"2c","community":"s3cret-community"}}`, nil, admin)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d %s", res.StatusCode, readAll(t, res))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(readAll(t, res)), &created); err != nil {
		t.Fatal(err)
	}
	status := func() (bool, *support.Capture) {
		t.Helper()
		var out struct {
			Unsupported bool             `json:"unsupported"`
			Capture     *support.Capture `json:"capture"`
		}
		if err := json.Unmarshal([]byte(readAll(t, get(t, base+"/devices/"+created.ID+"/capture", admin))), &out); err != nil {
			t.Fatal(err)
		}
		return out.Unsupported, out.Capture
	}
	setModel := func(profile string) {
		t.Helper()
		err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE devices SET sys_object_id_seen = '1.3.6.1.4.1.99999.5000', sys_descr = 'Linux core-router-paris 5.4 mgmt 10.44.55.66', profile_id = $2 WHERE id = $1`, created.ID, profile)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// A model a profile knows isn't listed.
	setModel("linux")
	if unsupported, _ := status(); unsupported {
		t.Fatal("a supported device is called unsupported")
	}
	if text := readAll(t, get(t, base+"/devices/unsupported", admin)); strings.TrimSpace(text) != "[]" {
		t.Fatalf("unsupported list: %s", text)
	}
	setModel("generic")
	if unsupported, cp := status(); !unsupported || cp != nil {
		t.Fatalf("unsupported %v, recording %+v", unsupported, cp)
	}
	if text := readAll(t, get(t, base+"/devices/unsupported", admin)); !strings.Contains(text, created.ID) || !strings.Contains(text, "Paris core") {
		t.Fatalf("unsupported list: %s", text)
	}
	view := readHealth(t, base, admin)
	if len(view.Unsupported) != 1 || view.Unsupported[0].SysObjectID != "1.3.6.1.4.1.99999.5000" || view.Unsupported[0].Devices != 1 {
		t.Fatalf("unsupported models: %+v", view.Unsupported)
	}
	// The installation-wide list is about models, so it names no device and no address.
	if d := view.Unsupported[0].Description; strings.Contains(d, "core-router-paris") || strings.Contains(d, "10.44.55.66") {
		t.Fatalf("the model's description names the device: %q", d)
	}

	// Recording needs the right to manage devices.
	addUser(t, "Acme", "viewer3", "viewer")
	viewer := loginAs(t, root, "viewer3")
	if res := post(t, base+"/devices/"+created.ID+"/capture/run", ``, nil, viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer started a recording: %d", res.StatusCode)
	}
	if res := get(t, base+"/devices/"+created.ID+"/capture/download", admin); res.StatusCode != http.StatusNotFound {
		t.Fatalf("download before any recording: %d", res.StatusCode)
	}
	release := make(chan struct{})
	captures.Dial = func(context.Context, string, int, snmp.Credentials) (capture.Walker, func(), error) {
		<-release
		return fakeDevice{fail: map[string]bool{"1.3.6.1.2.1.47": true}}, func() {}, nil
	}
	if res := post(t, base+"/devices/"+created.ID+"/capture/run", ``, nil, admin); res.StatusCode != http.StatusAccepted {
		t.Fatalf("start: %d %s", res.StatusCode, readAll(t, res))
	}
	if _, cp := status(); cp == nil || cp.Status != "running" || cp.RequestedBy != "admin" {
		t.Fatalf("while running: %+v", cp)
	}
	if res := post(t, base+"/devices/"+created.ID+"/capture/run", ``, nil, admin); res.StatusCode != http.StatusConflict {
		t.Fatalf("a second recording started beside the first: %d", res.StatusCode)
	}
	close(release)
	captures.Wait()
	_, cp := status()
	if cp == nil || cp.Status != "done" || cp.Values != 5 || !strings.Contains(cp.Note, "1.3.6.1.2.1.47") || cp.FinishedAt == nil {
		t.Fatalf("finished: %+v", cp)
	}
	if res := get(t, base+"/devices/"+created.ID+"/capture/download", viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer downloaded a recording: %d", res.StatusCode)
	}
	res = get(t, base+"/devices/"+created.ID+"/capture/download", admin)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("download: %d", res.StatusCode)
	}
	unzipped, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	recording, err := io.ReadAll(unzipped)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"core-router-paris", "jean@customer.example", "10.44.55.66", "s3cret-community"} {
		if strings.Contains(string(recording), leak) {
			t.Fatalf("the recording holds %q:\n%s", leak, recording)
		}
	}
	if !strings.Contains(string(recording), "1.3.6.1.4.1.99999.1.1.0|2|42") || !strings.Contains(string(recording), "ExampleOS 9.1 on X-5000") {
		t.Fatalf("the recording lacks the device's data:\n%s", recording)
	}

	// A device that doesn't answer gives a failure that says so, and the old recording is gone.
	captures.Dial = func(context.Context, string, int, snmp.Credentials) (capture.Walker, func(), error) {
		return nil, nil, errors.New("request timeout")
	}
	if res := post(t, base+"/devices/"+created.ID+"/capture/run", ``, nil, admin); res.StatusCode != http.StatusAccepted {
		t.Fatalf("start again: %d", res.StatusCode)
	}
	captures.Wait()
	if _, cp := status(); cp == nil || cp.Status != "failed" || !strings.Contains(cp.Error, "couldn't be reached") {
		t.Fatalf("failed recording: %+v", cp)
	}
	if res := get(t, base+"/devices/"+created.ID+"/capture/download", admin); res.StatusCode != http.StatusNotFound {
		t.Fatalf("download after a failed recording: %d", res.StatusCode)
	}

	// What the device gives, for the compatibility part of the support file.
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			WITH d AS (UPDATE devices SET cpu_percent = 12, poll_timings = '{"fdb-qbridge": 9000, "vlan": 40, "custom-paris": 20000}', disabled_kinds = '{arp}',
			           snmp_tuning = '{"max_repetitions": 5, "no_bulk": false}',
			           poll_parts = jsonb_build_object(
			               'hr-memory', jsonb_build_object('k', 'memory', 'n', 1, 't', extract(epoch FROM now())::bigint),
			               'entity-sensor', jsonb_build_object('k', 'sensor', 'n', 3, 't', extract(epoch FROM now())::bigint),
			               'lldp-neighbour', jsonb_build_object('k', 'neighbour', 'n', 0, 't', extract(epoch FROM now())::bigint),
			               'hr-storage', jsonb_build_object('k', 'storage', 'n', 0, 'e', 'timeout', 't', extract(epoch FROM now())::bigint),
			               'old-table', jsonb_build_object('k', 'inventory', 'n', 4, 't', extract(epoch FROM now() - interval '30 days')::bigint))
			           WHERE id = $1 RETURNING id, tenant_id),
			p AS (INSERT INTO ports (tenant_id, device_id, if_index, name, alias) SELECT tenant_id, id, 1, 'ether1', 'Paris core uplink' FROM d)
			INSERT INTO entities (tenant_id, device_id, kind, key, name, value, attrs)
			SELECT tenant_id, id, v.kind, v.key, 'Paris core ' || v.key, 1, v.attrs::jsonb FROM d,
			(VALUES ('memory', 'm1', '{}'), ('sensor', 'entity-sensor:1', '{"type":"temperature"}'), ('sensor', 'entity-sensor:2', '{"type":"temperature"}'), ('sensor', 'vendor-env:7', '{}')) v(kind, key, attrs)`, created.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// The support file: every part is there, and nothing that names the customer's network.
	slog.New(rec.Handler(slog.NewJSONHandler(io.Discard, nil))).Error("poll device", "device", created.ID, "error", errors.New("dial udp 10.44.55.66:161: timeout, tell jean@customer.example"))
	if res := post(t, base+"/problem-reports", `{"description":"Graphs are empty."}`, nil, viewer); res.StatusCode != http.StatusNoContent {
		t.Fatalf("report: %d", res.StatusCode)
	}
	if res := get(t, base+"/platform/health/support-file", viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a viewer downloaded the support file: %d", res.StatusCode)
	}
	// A listener switched on from the system page shows as on, though the configuration file has none.
	if _, err := pool.Exec(ctx, `UPDATE installation_settings SET trap_enabled = true`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `UPDATE installation_settings SET trap_enabled = false`)
	})
	res = get(t, base+"/platform/health/support-file", admin)
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), "nocone-support-") {
		t.Fatalf("support file: %d %s", res.StatusCode, res.Header.Get("Content-Disposition"))
	}
	raw := []byte(readAll(t, res))
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range archive.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(rc)
		rc.Close()
		parts[f.Name] = string(content)
	}
	for _, name := range []string{"README.txt", "about.json", "errors.json", "reports.json", "devices.json", "compatibility.json", "settings.json", "log.json"} {
		if parts[name] == "" {
			t.Fatalf("the support file lacks %s (has %v)", name, len(parts))
		}
	}
	whole := strings.Join([]string{parts["about.json"], parts["errors.json"], parts["reports.json"], parts["devices.json"], parts["compatibility.json"], parts["settings.json"], parts["log.json"]}, "\n")
	for _, leak := range []string{"core-router-paris", "Paris core", "10.44.55.66", "jean@customer.example", "s3cret-community", "127.0.0.1", "Acme"} {
		if strings.Contains(whole, leak) {
			t.Fatalf("the support file holds %q", leak)
		}
	}
	for part, want := range map[string]string{"errors.json": "poll device: dial udp", "reports.json": "Graphs are empty.", "devices.json": "1.3.6.1.4.1.99999.5000", "about.json": `"devices": 1`, "log.json": "poll device"} {
		if !strings.Contains(parts[part], want) {
			t.Fatalf("%s lacks %q:\n%s", part, want, parts[part])
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(parts["settings.json"]), " "), `{ "name": "SNMP traps", "on": true }`) || !strings.Contains(strings.Join(strings.Fields(parts["settings.json"]), " "), `{ "name": "Syslog over UDP", "on": false }`) {
		t.Fatalf("listeners in settings.json:\n%s", parts["settings.json"])
	}
	var compat support.Compatibility
	if err := json.Unmarshal([]byte(parts["compatibility.json"]), &compat); err != nil {
		t.Fatal(err)
	}
	if sum := compat.Summary; len(compat.Models) != 1 || sum.Devices != 1 || sum.Models != 1 || sum.Unsupported != 1 || sum.DevicesUnsupported != 1 || sum.Full != 0 {
		t.Fatalf("compatibility summary: %+v with %d models", sum, len(compat.Models))
	}
	model := compat.Models[0]
	if model.SysObjectID != "1.3.6.1.4.1.99999.5000" || model.Level != "unsupported" || model.Devices != 1 || model.PortsAverage != 1 {
		t.Fatalf("compatibility model: %+v", model)
	}
	if model.Basics["ports"] != 1 || model.Basics["cpu"] != 1 || model.Basics["memory"] != 1 || model.Basics["sensors"] != 1 || model.Basics["storage"] != 0 {
		t.Fatalf("basics: %v", model.Basics)
	}
	if strings.Join(model.Missing, ",") != "storage,inventory,neighbours" {
		t.Fatalf("missing: %v", model.Missing)
	}
	if model.Readings["sensor"] != (support.Reading{Devices: 1, Items: 3}) || model.SensorTypes["temperature"] != 2 || model.SensorTypes["other"] != 1 {
		t.Fatalf("readings: %v, sensor types: %v", model.Readings, model.SensorTypes)
	}
	// Only the slow part is listed, and never a reading someone named themselves.
	if len(model.SlowPartsMs) != 1 || model.SlowPartsMs["fdb-qbridge"] != 9000 || model.SwitchedOff["arp"] != 1 {
		t.Fatalf("slow parts: %v, switched off: %v", model.SlowPartsMs, model.SwitchedOff)
	}
	// Why each basic is missing: asked and empty, asked and failed, or never asked. A table last
	// asked for a month ago is left out.
	if len(model.Tables) != 4 || model.Tables["lldp-neighbour"].Kind != "neighbour" || model.Tables["lldp-neighbour"].Asked != 1 || model.Tables["lldp-neighbour"].Empty != 1 || model.Tables["hr-storage"].Failed != 1 || model.Tables["hr-storage"].Failures[0] != "timeout" || model.Tables["entity-sensor"].WithData != 1 {
		t.Fatalf("tables: %+v", model.Tables)
	}
	if why := model.WhyMissing; !strings.HasPrefix(why["neighbours"], "asked, nothing") || !strings.HasPrefix(why["storage"], "asked, reading failed") || !strings.HasPrefix(why["inventory"], "not asked") {
		t.Fatalf("why missing: %v", why)
	}
	if strings.Join(model.AskedButEmpty, ",") != "neighbour" || strings.Join(model.Failing, ",") != "storage" {
		t.Fatalf("empty: %v, failing: %v", model.AskedButEmpty, model.Failing)
	}
	if len(model.UntypedSensors) != 1 || model.UntypedSensors[0] != (support.UntypedSensors{Table: "vendor-env", Items: 1}) {
		t.Fatalf("untyped sensors: %+v", model.UntypedSensors)
	}
	if model.OS != "Linux" || model.Versions["5.4"] != 1 || model.Polling.SmallerRequests != 1 || model.Polling.WithoutBulk != 0 {
		t.Fatalf("software %q %v, polling %+v", model.OS, model.Versions, model.Polling)
	}
	// Once a profile knows the model, the same readings make it fully supported.
	setModel("linux")
	compat, err = support.Compat(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(compat.Models) != 1 || compat.Models[0].Level != "full" || compat.Summary.DevicesFull != 1 || compat.Summary.Unsupported != 0 {
		t.Fatalf("with a profile: %+v", compat)
	}
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND kind = 'memory'`, created.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if compat, err = support.Compat(ctx, pool); err != nil || compat.Models[0].Level != "partial" || compat.Summary.Partial != 1 {
		t.Fatalf("without memory: %+v %v", compat, err)
	}

	// Taking the file is written down.
	var audited int
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Acme'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('support.file', 'device.capture')`).Scan(&audited)
	})
	if err != nil || audited < 3 {
		t.Fatalf("audit records: %d %v", audited, err)
	}
}

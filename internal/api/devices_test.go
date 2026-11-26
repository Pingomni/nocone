package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/simulator"
)

func loginAs(t *testing.T, base, username string) *http.Cookie {
	t.Helper()
	res := post(t, base+"/api/v1/auth/login", `{"username":"`+username+`","password":"correct horse battery"}`, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login %s: %d", username, res.StatusCode)
	}
	return res.Cookies()[0]
}

func addUser(t *testing.T, tenant, username, role string) {
	t.Helper()
	ctx := context.Background()
	pool, err := db.Connect(ctx, os.Getenv("NOCONE_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := auth.CreateUser(ctx, pool, tenant, username, "", role, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
}

func readAll(t *testing.T, res *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestResponsesAreCompressedWhenAsked(t *testing.T) {
	srv := testServer(t)
	fetch := func(encoding string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/devices", nil)
		if err != nil {
			t.Fatal(err)
		}
		if encoding != "" {
			// Set by hand, so the client doesn't unpack the answer itself.
			req.Header.Set("Accept-Encoding", encoding)
		}
		res, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	plain := fetch("")
	if plain.Header.Get("Content-Encoding") != "" || !strings.Contains(readAll(t, plain), "error") {
		t.Fatalf("unasked: encoding %q", plain.Header.Get("Content-Encoding"))
	}
	packed := fetch("gzip")
	if packed.Header.Get("Content-Encoding") != "gzip" || !strings.Contains(packed.Header.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("asked: encoding %q, vary %q", packed.Header.Get("Content-Encoding"), packed.Header.Get("Vary"))
	}
	unpacked, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(unpacked)
	if err != nil || !strings.Contains(string(body), "error") {
		t.Fatalf("unpacked body %q: %v", body, err)
	}
}

func TestDeviceAPIRequiresAuth(t *testing.T) {
	srv := testServer(t)
	if res := get(t, srv.URL+"/api/v1/devices"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("devices without session: %d", res.StatusCode)
	}
}

func TestAddDeviceTestsConnectionAndHidesSecrets(t *testing.T) {
	srv := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "s3cret-community", Name: "sw1", Ports: 2})
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginAs(t, srv.URL, "admin")
	port := itoa(sim.Port())

	wrong := post(t, srv.URL+"/api/v1/devices", `{"host":"127.0.0.1","port":`+port+`,"snmp":{"version":"2c","community":"wrong"}}`, nil, cookie)
	if wrong.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("wrong community: %d", wrong.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/devices", `{"host":"bad host!","snmp":{"version":"2c","community":"x"}}`, nil, cookie); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad host: %d", res.StatusCode)
	}

	body := `{"host":"127.0.0.1","port":` + port + `,"display_name":"Core","snmp":{"version":"2c","community":"s3cret-community"}}`
	res := post(t, srv.URL+"/api/v1/devices", body, nil, cookie)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d %s", res.StatusCode, readAll(t, res))
	}
	text := readAll(t, res)
	if strings.Contains(text, "s3cret") {
		t.Fatalf("response leaks the community: %s", text)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &created); err != nil {
		t.Fatal(err)
	}
	if res := post(t, srv.URL+"/api/v1/devices", body, nil, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate: %d", res.StatusCode)
	}
	list := get(t, srv.URL+"/api/v1/devices", cookie)
	if text := readAll(t, list); strings.Contains(text, "s3cret") || !strings.Contains(text, created.ID) {
		t.Fatalf("bad list: %s", text)
	}

	pool, err := db.Connect(context.Background(), os.Getenv("NOCONE_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var stored []byte
	if err := pool.QueryRow(context.Background(), `SELECT set_config('app.system','on',false)`).Scan(new(string)); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(context.Background(), `SELECT set_config('app.system','on',false)`); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(context.Background(), `SELECT snmp_secret FROM devices WHERE id = $1`, created.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "s3cret") {
		t.Fatal("community stored in plain text")
	}
}

func TestTenantsCantSeeEachOthersDevices(t *testing.T) {
	srv := testServer(t)
	addUser(t, "Beta", "beta", "admin")
	acme := loginAs(t, srv.URL, "admin")
	beta := loginAs(t, srv.URL, "beta")
	res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.1","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, acme)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("add: %d", res.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if res := get(t, srv.URL+"/api/v1/devices/"+created.ID, beta); res.StatusCode != http.StatusNotFound {
		t.Fatalf("other tenant read device: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+"/api/v1/devices/"+created.ID+"/metrics", beta); res.StatusCode != http.StatusNotFound {
		t.Fatalf("other tenant read metrics: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/devices/"+created.ID+"/poll", "", nil, beta); res.StatusCode != http.StatusNotFound {
		t.Fatalf("other tenant polled device: %d", res.StatusCode)
	}
	list := get(t, srv.URL+"/api/v1/devices", beta)
	if text := readAll(t, list); strings.TrimSpace(text) != "[]" {
		t.Fatalf("other tenant listed devices: %s", text)
	}
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/devices/"+created.ID, nil)
	req.AddCookie(beta)
	del, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	del.Body.Close()
	if del.StatusCode != http.StatusNotFound {
		t.Fatalf("other tenant deleted device: %d", del.StatusCode)
	}
}

func patch(t *testing.T, url, body string, cookie *http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPatch, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestEditDeviceKeepsOrReplacesCredentials(t *testing.T) {
	srv := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "first", Name: "sw", Ports: 1})
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginAs(t, srv.URL, "admin")
	port := itoa(sim.Port())
	res := post(t, srv.URL+"/api/v1/devices", `{"host":"127.0.0.1","port":`+port+`,"snmp":{"version":"2c","community":"first"}}`, nil, cookie)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/api/v1/devices/" + created.ID

	if res := patch(t, url, `{"host":"127.0.0.1","port":`+port+`,"display_name":"Renamed","poll_interval_s":30}`, cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("rename keeping credentials: %d", res.StatusCode)
	}
	if res := patch(t, url, `{"host":"127.0.0.1","port":`+port+`,"poll_interval_s":30,"snmp":{"version":"2c","community":"wrong"}}`, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("wrong new credentials: %d", res.StatusCode)
	}
	res = patch(t, url, `{"host":"127.0.0.1","port":`+port+`,"display_name":"Renamed","poll_interval_s":45,"force":true,"snmp":{"version":"2c","community":"second"}}`, cookie)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("forced edit: %d", res.StatusCode)
	}
	if text := readAll(t, res); strings.Contains(text, "second") || !strings.Contains(text, `"poll_interval_s":45`) || !strings.Contains(text, "Renamed") {
		t.Fatalf("response: %s", text)
	}
	if res := patch(t, srv.URL+"/api/v1/devices/00000000-0000-0000-0000-000000000000", `{"host":"192.0.2.1","poll_interval_s":30}`, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown device: %d", res.StatusCode)
	}
}

func TestDiscoveryFindsDevicesAndSearchAndMapFindThem(t *testing.T) {
	srv := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "scan-me", Name: "found-switch", Ports: 2})
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginAs(t, srv.URL, "admin")
	if res := post(t, srv.URL+"/api/v1/discovery", `{"target":"10.0.0.0/8","credentials":[{"version":"2c","community":"x"}]}`, nil, cookie); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("huge range: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/discovery", `{"target":"127.0.0.1","credentials":[]}`, nil, cookie); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("no credentials: %d", res.StatusCode)
	}
	body := `{"target":"127.0.0.1","port":` + itoa(sim.Port()) + `,"poll_interval_s":60,"credentials":[{"version":"2c","community":"wrong"},{"version":"2c","community":"scan-me"}]}`
	if res := post(t, srv.URL+"/api/v1/discovery", body, nil, cookie); res.StatusCode != http.StatusAccepted {
		t.Fatalf("start: %d %s", res.StatusCode, readAll(t, res))
	}
	var job []struct {
		Status string `json:"status"`
		Found  int    `json:"found"`
		Added  int    `json:"added"`
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if err := json.NewDecoder(get(t, srv.URL+"/api/v1/discovery", cookie).Body).Decode(&job); err != nil {
			t.Fatal(err)
		}
		if len(job) > 0 && job[0].Status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job didn't finish: %+v", job)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if job[0].Found != 1 || job[0].Added != 1 {
		t.Fatalf("job %+v", job[0])
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/devices", cookie)); !strings.Contains(text, `"host":"127.0.0.1"`) {
		t.Fatalf("not added: %s", text)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/search?q=127.0.0", cookie)); !strings.Contains(text, `"type":"device"`) {
		t.Fatalf("search: %s", text)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/search?q=%25", cookie)); strings.Contains(text, `"type":"device"`) {
		t.Fatalf("a percent sign acted as a wildcard: %s", text)
	}
	if res := get(t, srv.URL+"/api/v1/topology", cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("topology: %d", res.StatusCode)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/profiles", cookie)); !strings.Contains(text, `"id":"mikrotik"`) {
		t.Fatalf("profiles: %s", text)
	}
}

func TestDeviceGroupsLimitWhatUsersSee(t *testing.T) {
	srv := testServer(t)
	addUser(t, "Acme", "limited", "operator")
	admin := loginAs(t, srv.URL, "admin")
	add := func(host string) string {
		t.Helper()
		res := post(t, srv.URL+"/api/v1/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, admin)
		var d struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(res.Body).Decode(&d); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	inside, outside := add("192.0.2.31"), add("192.0.2.32")
	if res := post(t, srv.URL+"/api/v1/groups", `{"name":"Branch","devices":["`+inside+`"]}`, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("create group: %d", res.StatusCode)
	}
	var groups []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(get(t, srv.URL+"/api/v1/groups", admin).Body).Decode(&groups); err != nil || len(groups) != 1 {
		t.Fatalf("groups %+v %v", groups, err)
	}
	var users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	if err := json.NewDecoder(get(t, srv.URL+"/api/v1/users", admin).Body).Decode(&users); err != nil {
		t.Fatal(err)
	}
	var limitedID, adminID string
	for _, u := range users {
		if u.Username == "limited" {
			limitedID = u.ID
		}
		if u.Username == "admin" {
			adminID = u.ID
		}
	}
	put := func(url, body string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
		req.AddCookie(admin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := put(srv.URL+"/api/v1/users/"+adminID+"/scope", `{"scoped":true,"groups":[]}`); code != http.StatusBadRequest {
		t.Fatalf("scoped an admin: %d", code)
	}
	if code := put(srv.URL+"/api/v1/users/"+limitedID+"/scope", `{"scoped":true,"groups":["`+groups[0].ID+`"]}`); code != http.StatusNoContent {
		t.Fatalf("set scope: %d", code)
	}
	limited := loginAs(t, srv.URL, "limited")
	text := readAll(t, get(t, srv.URL+"/api/v1/devices", limited))
	if !strings.Contains(text, inside) || strings.Contains(text, outside) {
		t.Fatalf("scoped list: %s", text)
	}
	if res := get(t, srv.URL+"/api/v1/devices/"+outside, limited); res.StatusCode != http.StatusNotFound {
		t.Fatalf("read outside scope: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/devices/"+outside+"/poll", "", nil, limited); res.StatusCode != http.StatusNotFound {
		t.Fatalf("poll outside scope: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.33","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, limited); res.StatusCode != http.StatusForbidden {
		t.Fatalf("scoped user added a device: %d", res.StatusCode)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/overview", limited)); !strings.Contains(text, `"devices_total":1,`) {
		t.Fatalf("overview counts outside scope: %s", text)
	}
	if res := get(t, srv.URL+"/api/v1/overview/traffic?range=1h", limited); res.StatusCode != http.StatusOK {
		t.Fatalf("scoped traffic: %d", res.StatusCode)
	}
	// With no groups at all, a scoped user sees nothing.
	if code := put(srv.URL+"/api/v1/users/"+limitedID+"/scope", `{"scoped":true,"groups":[]}`); code != http.StatusNoContent {
		t.Fatalf("clear groups: %d", code)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/devices", limited)); strings.TrimSpace(text) != "[]" {
		t.Fatalf("no groups should mean nothing visible: %s", text)
	}
}

func TestAPITokensOverHTTP(t *testing.T) {
	srv := testServer(t)
	admin := loginAs(t, srv.URL, "admin")
	create := func(body string) string {
		t.Helper()
		res := post(t, srv.URL+"/api/v1/account/tokens", body, nil, admin)
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("create: %d", res.StatusCode)
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Token
	}
	do := func(method, path, token, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	reader := create(`{"name":"read","read_only":true}`)
	if code := do(http.MethodGet, "/api/v1/devices", reader, ""); code != http.StatusOK {
		t.Fatalf("read with token: %d", code)
	}
	device := `{"host":"192.0.2.40","force":true,"snmp":{"version":"2c","community":"x"}}`
	if code := do(http.MethodPost, "/api/v1/devices", reader, device); code != http.StatusForbidden {
		t.Fatalf("read-only token wrote: %d", code)
	}
	if code := do(http.MethodGet, "/api/v1/users", reader, ""); code != http.StatusForbidden {
		t.Fatalf("read-only token reached admin route: %d", code)
	}
	writer := create(`{"name":"write","read_only":false}`)
	if code := do(http.MethodPost, "/api/v1/devices", writer, device); code != http.StatusCreated {
		t.Fatalf("write with token: %d", code)
	}
	if code := do(http.MethodPost, "/api/v1/account/tokens", writer, `{"name":"x"}`); code != http.StatusForbidden {
		t.Fatalf("token made a token: %d", code)
	}
	if code := do(http.MethodGet, "/api/v1/devices", "noc_bad", ""); code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", code)
	}
	res := get(t, srv.URL+"/api/v1/devices?limit=0", admin)
	if res.Header.Get("X-Total-Count") != "1" || strings.TrimSpace(readAll(t, res)) != "[]" {
		t.Fatalf("pagination: %v", res.Header)
	}
}

func TestRateLimiter(t *testing.T) {
	limiter := newRateLimiter(1, 3)
	h := limiter.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	call := func(addr string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range 3 {
		if code := call("192.0.2.1:1"); code != http.StatusNoContent {
			t.Fatalf("call %d: %d", i, code)
		}
	}
	if code := call("192.0.2.1:1"); code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d", code)
	}
	if code := call("192.0.2.2:1"); code != http.StatusNoContent {
		t.Fatalf("another client was limited: %d", code)
	}
}

func TestAgentReportAndCSVSafety(t *testing.T) {
	srv := testServer(t)
	admin := loginAs(t, srv.URL, "admin")
	res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.60","display_name":"=HYPERLINK(1)","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, admin)
	var d struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&d); err != nil {
		t.Fatal(err)
	}
	report := `{"items":[{"kind":"memory","key":"mem","name":"Memory","value":42,"unit":"%"},{"kind":"service","key":"svc:ssh","name":"ssh","attrs":{"state":"running"}}]}`
	if res := post(t, srv.URL+"/api/v1/devices/"+d.ID+"/agent", report, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("report: %d", res.StatusCode)
	}
	text := readAll(t, get(t, srv.URL+"/api/v1/devices/"+d.ID+"/entities", admin))
	if !strings.Contains(text, `"name":"Memory"`) || !strings.Contains(text, `"state":"running"`) {
		t.Fatalf("entities %s", text)
	}
	// The next report replaces the last, so something the agent stopped reporting goes away.
	if res := post(t, srv.URL+"/api/v1/devices/"+d.ID+"/agent", `{"items":[{"kind":"memory","key":"mem","name":"Memory","value":43,"unit":"%"}]}`, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("second report: %d", res.StatusCode)
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/devices/"+d.ID+"/entities", admin)); strings.Contains(text, "ssh") {
		t.Fatalf("stale item kept: %s", text)
	}
	csvBody := readAll(t, get(t, srv.URL+"/api/v1/reports/availability?format=csv", admin))
	if strings.Contains(csvBody, "\n=HYPERLINK") || !strings.Contains(csvBody, "'=HYPERLINK") {
		t.Fatalf("spreadsheet formula not neutralised: %s", csvBody)
	}
	for _, path := range []string{"capacity", "billing"} {
		if res := get(t, srv.URL+"/api/v1/reports/"+path, admin); res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
	if text := readAll(t, get(t, srv.URL+"/api/v1/audit/export", admin)); !strings.Contains(text, `"action":"device.create"`) {
		t.Fatalf("audit export: %s", text)
	}
	addUser(t, "Acme", "report-viewer", "viewer")
	viewer := loginAs(t, srv.URL, "report-viewer")
	if res := get(t, srv.URL+"/api/v1/audit/export", viewer); res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer exported the audit log: %d", res.StatusCode)
	}
}

func TestViewerCannotChangeDevices(t *testing.T) {
	srv := testServer(t)
	addUser(t, "Acme", "viewer", "viewer")
	cookie := loginAs(t, srv.URL, "viewer")
	if res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.2","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer added device: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+"/api/v1/devices", cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("viewer can't read: %d", res.StatusCode)
	}
}

func TestMetricQueriesRejectInjection(t *testing.T) {
	srv := testServer(t)
	cookie := loginAs(t, srv.URL, "admin")
	res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.3","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, cookie)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if res := get(t, srv.URL+`/api/v1/devices/`+created.ID+`/metrics?port=x"}or{tenant!="`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("injected port: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+`/api/v1/devices/`+created.ID+`/metrics?range=999y`, cookie); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad range: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+`/api/v1/devices/not-a-uuid`, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("bad id: %d", res.StatusCode)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// A site with no collector would leave a device waiting forever for a poll that can't come.
func TestADeviceCantWaitForACollectorThatDoesntExist(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.151","force":true,"collector_site":"admin","snmp":{"version":"none"}}`, admin)
	if status != http.StatusBadRequest || !strings.Contains(body, "no remote collector at admin") {
		t.Fatalf("unknown site on adding: %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.151","force":true,"snmp":{"version":"none"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("no site: %d %s", status, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	status, body = call(t, http.MethodPatch, base+"/devices/"+created.ID, `{"host":"192.0.2.151","port":161,"poll_interval_s":60,"force":true,"collector_site":"admin"}`, admin)
	if status != http.StatusBadRequest {
		t.Fatalf("unknown site on editing: %d %s", status, body)
	}
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO collectors (tenant_id, name, site, token_hash) VALUES ($1, 'site-test', 'branch', decode(md5(random()::text), 'hex'))`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM collectors WHERE name = 'site-test'`)
			return err
		})
	})
	status, body = call(t, http.MethodGet, base+"/collector-sites", "", admin)
	if status != 200 || !strings.Contains(body, "branch") {
		t.Fatalf("sites: %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.152","collector_site":"branch","snmp":{"version":"none"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("real site: %d %s", status, body)
	}
}

func TestGroupsByRuleFollowTheirDevices(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	addUser(t, "Acme", "limited", "operator")
	admin := loginAs(t, srv.URL, "admin")
	add := func(host, name string) string {
		t.Helper()
		res := post(t, srv.URL+"/api/v1/devices", `{"host":"`+host+`","display_name":"`+name+`","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, admin)
		var d struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(res.Body).Decode(&d); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	igw1, igw2, sw := add("192.0.2.41", "igw-anix-1"), add("192.0.2.42", "IGW-anix-2"), add("192.0.2.43", "sw-morin-1")
	ids := func(body string) []string {
		t.Helper()
		var out struct {
			Devices []string `json:"devices"`
		}
		res := post(t, srv.URL+"/api/v1/groups/preview", body, nil, admin)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("preview %s: %d %s", body, res.StatusCode, readAll(t, res))
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		sort.Strings(out.Devices)
		return out.Devices
	}
	want := func(list ...string) []string { sort.Strings(list); return list }
	// Starts with ignores case, and a % or _ in what's typed is taken literally.
	if got := ids(`{"rules":[{"field":"name","op":"starts","value":"igw-"}]}`); !slices.Equal(got, want(igw1, igw2)) {
		t.Fatalf("starts: %v", got)
	}
	if got := ids(`{"rules":[{"field":"name","op":"contains","value":"%"}]}`); len(got) != 0 {
		t.Fatalf("a %% matched everything: %v", got)
	}
	if got := ids(`{"rules":[{"field":"name","op":"starts","value":"igw-"},{"field":"host","op":"ends","value":".42"}]}`); !slices.Equal(got, want(igw2)) {
		t.Fatalf("all: %v", got)
	}
	if got := ids(`{"match_any":true,"rules":[{"field":"name","op":"regex","value":"^sw-"},{"field":"host","op":"equals","value":"192.0.2.41"}]}`); !slices.Equal(got, want(igw1, sw)) {
		t.Fatalf("any: %v", got)
	}
	for _, bad := range []string{`{"rules":[]}`, `{"rules":[{"field":"password","op":"equals","value":"x"}]}`, `{"rules":[{"field":"name","op":"regex","value":"("}]}`, `{"rules":[{"field":"name","op":"like","value":"x"}]}`} {
		if res := post(t, srv.URL+"/api/v1/groups/preview", bad, nil, admin); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, res.StatusCode)
		}
	}

	if res := post(t, srv.URL+"/api/v1/groups", `{"name":"Gateways","rules":[{"field":"name","op":"starts","value":"igw-"}]}`, nil, admin); res.StatusCode != http.StatusNoContent {
		t.Fatalf("save: %d %s", res.StatusCode, readAll(t, res))
	}
	members := func() []string {
		t.Helper()
		var groups []struct {
			Name    string   `json:"name"`
			Devices []string `json:"devices"`
			Rules   []struct {
				Value string `json:"value"`
			} `json:"rules"`
		}
		if err := json.NewDecoder(get(t, srv.URL+"/api/v1/groups", admin).Body).Decode(&groups); err != nil || len(groups) != 1 || len(groups[0].Rules) != 1 {
			t.Fatalf("groups %+v %v", groups, err)
		}
		sort.Strings(groups[0].Devices)
		return groups[0].Devices
	}
	if got := members(); !slices.Equal(got, want(igw1, igw2)) {
		t.Fatalf("members: %v", got)
	}
	// A device renamed into the rules joins on the next refresh, and one renamed out leaves.
	refresh := func() {
		t.Helper()
		if err := db.AsSystem(context.Background(), pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(context.Background(), `UPDATE devices SET display_name = CASE WHEN id = $1 THEN 'igw-morin-1' WHEN id = $2 THEN 'old-gw' ELSE display_name END`, sw, igw2); err != nil {
				return err
			}
			_, err := device.RefreshRuleGroups(context.Background(), tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if got := members(); !slices.Equal(got, want(igw1, sw)) {
		t.Fatalf("after renames: %v", got)
	}
	// Switching back to choosing by hand keeps exactly what's chosen.
	var groups []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(get(t, srv.URL+"/api/v1/groups", admin).Body).Decode(&groups); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/groups/"+groups[0].ID, strings.NewReader(`{"name":"Gateways","devices":["`+igw2+`"]}`))
	req.AddCookie(admin)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("by hand: %v %v", res, err)
	}
	refresh()
	var after []struct {
		Devices []string `json:"devices"`
		Rules   []any    `json:"rules"`
	}
	if err := json.NewDecoder(get(t, srv.URL+"/api/v1/groups", admin).Body).Decode(&after); err != nil || len(after[0].Rules) != 0 || !slices.Equal(after[0].Devices, []string{igw2}) {
		t.Fatalf("by hand, after a refresh: %+v %v", after, err)
	}
}

func TestDowntimeCalendarSplitsOutagesIntoLocalDays(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	admin := loginAs(t, srv.URL, "admin")
	res := post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.51","display_name":"igw-test","force":true,"snmp":{"version":"2c","community":"x"}}`, nil, admin)
	var d struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&d); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		var tenant, portID, ruleID string
		// Monitored since the middle of February.
		if err := tx.QueryRow(ctx, `UPDATE devices SET created_at = '2026-02-15Z' WHERE id = $1 RETURNING tenant_id::text`, d.ID).Scan(&tenant); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps, admin_up, oper_up) VALUES ($1, $2, 1, 'ether1', 'Cust: Bank', 1000000000, true, true) RETURNING id::text`, tenant, d.ID).Scan(&portID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity) VALUES ($1, 'Described port down', 'port_down', 60, 'serious') RETURNING id::text`, tenant).Scan(&ruleID); err != nil {
			return err
		}
		// Down from 23:30 to 00:45 Tirana time (UTC+1 in March before the clocks change), across
		// midnight, then another 10 minutes later that day. One spell in February only touches March.
		_, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at, resolved_at) VALUES
			($1, $2, $3, $4, 'resolved', 'serious', 'x', '2026-03-09 22:30Z', '2026-03-09 22:31Z', '2026-03-09 23:45Z'),
			($1, $2, $3, $4, 'resolved', 'serious', 'x', '2026-03-10 10:00Z', '2026-03-10 10:01Z', '2026-03-10 10:10Z'),
			($1, $2, $3, $4, 'resolved', 'serious', 'x', '2026-02-28 22:00Z', '2026-02-28 22:01Z', '2026-02-28 23:30Z')`, tenant, ruleID, d.ID, portID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var cal struct {
		Days  []string `json:"days"`
		Links []struct {
			Name        string  `json:"name"`
			Detail      string  `json:"detail"`
			DownMinutes float64 `json:"down_minutes"`
			Outages     int     `json:"outages"`
			Days        []struct {
				DownMinutes float64 `json:"down_minutes"`
			} `json:"days"`
		} `json:"links"`
		Devices []struct {
			Name string `json:"name"`
		} `json:"devices"`
		LinksWatched int `json:"links_watched"`
	}
	res = get(t, srv.URL+"/api/v1/reports/downtime?month=2026-03&tz=Europe/Tirane", admin)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("calendar: %d %s", res.StatusCode, readAll(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&cal); err != nil {
		t.Fatal(err)
	}
	if len(cal.Days) != 31 || cal.Days[0] != "2026-03-01" || len(cal.Devices) != 1 || cal.LinksWatched != 1 {
		t.Fatalf("shape: %d days from %v, %d devices, %d watched", len(cal.Days), cal.Days[0], len(cal.Devices), cal.LinksWatched)
	}
	if len(cal.Links) != 1 {
		t.Fatalf("links: %+v", cal.Links)
	}
	link := cal.Links[0]
	near := func(a, b float64) bool { return a > b-0.01 && a < b+0.01 }
	// 1 March gets the 30 minutes after midnight of the February spell; 9 March 30 minutes, 10 March 45 + 10.
	if !near(link.Days[0].DownMinutes, 30) || !near(link.Days[8].DownMinutes, 30) || !near(link.Days[9].DownMinutes, 55) || !near(link.DownMinutes, 115) || link.Outages != 3 {
		t.Fatalf("days: 1st %v, 9th %v, 10th %v, total %v, outages %d", link.Days[0].DownMinutes, link.Days[8].DownMinutes, link.Days[9].DownMinutes, link.DownMinutes, link.Outages)
	}
	if !strings.Contains(link.Name, "igw-test ether1") || link.Detail != "Cust: Bank" {
		t.Errorf("names: %q %q", link.Name, link.Detail)
	}
	// Before its device was added, a link has no data rather than being up.
	res = get(t, srv.URL+"/api/v1/reports/downtime?month=2026-02&tz=Europe/Tirane", admin)
	var feb struct {
		Links []struct {
			Days []struct {
				Availability *float64 `json:"availability"`
			} `json:"days"`
		} `json:"links"`
	}
	if err := json.NewDecoder(res.Body).Decode(&feb); err != nil || len(feb.Links) != 1 {
		t.Fatalf("february: %+v %v", feb, err)
	}
	if feb.Links[0].Days[0].Availability != nil || feb.Links[0].Days[20].Availability == nil {
		t.Errorf("february days: 1st %v, 21st %v", feb.Links[0].Days[0].Availability, feb.Links[0].Days[20].Availability)
	}
	for _, bad := range []string{"2026-13", "nonsense", "2999-01"} {
		if res := get(t, srv.URL+"/api/v1/reports/downtime?month="+bad, admin); res.StatusCode != http.StatusBadRequest {
			t.Errorf("month %s: %d", bad, res.StatusCode)
		}
	}
}

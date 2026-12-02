package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/gnmi"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/secret"
)

func TestGNMISettingsStayWithAdminsAndHideThePassword(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		s.UseGNMI(gnmi.NewStore(p, box))
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.60","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	url := base + "/devices/" + id + "/gnmi"
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusNotFound {
		t.Fatalf("before setup: %d", status)
	}
	for _, bad := range []string{`{"address":"no-port","username":"u","password":"p"}`, `{"address":"r:9339","username":"u"}`, `{"address":"r:9339","username":"u","password":"p","paths":["not-a-path"]}`} {
		if status, _ := call(t, http.MethodPut, url, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if status, body := call(t, http.MethodPut, url, `{"address":"r:9339","username":"telemetry","password":"top-secret"}`, admin); status != http.StatusNoContent {
		t.Fatalf("save %d %s", status, body)
	}
	status, body = call(t, http.MethodGet, url, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"username":"telemetry"`) || !strings.Contains(body, gnmi.DefaultPath) || !strings.Contains(body, `"status":"waiting"`) {
		t.Fatalf("get %d %s", status, body)
	}
	if strings.Contains(body, "top-secret") {
		t.Fatalf("the password came back: %s", body)
	}
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status, _ := call(t, method, url, "", other); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	if status, _ := call(t, http.MethodPut, url, `{"address":"evil:9339","username":"u","password":"p"}`, other); status != http.StatusNotFound {
		t.Errorf("save across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, url, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
}

func TestTelemetryShowsStreamedValuesAndStaysInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.61","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	status, body = call(t, http.MethodGet, base+"/auth/me", "", admin)
	if status != http.StatusOK {
		t.Fatalf("me %d %s", status, body)
	}
	var me struct {
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal([]byte(body), &me); err != nil {
		t.Fatal(err)
	}
	// A quote and a backslash, because a path comes from the device and goes into a query.
	path := `/interfaces/interface[name="Eth1\\0"]/state/counters/in-octets`
	now := time.Now()
	sample := metrics.Sample{Name: "nocone_gnmi_value", Labels: map[string]string{"tenant": me.TenantID, "device": created.ID, "path": path}, Value: 42, At: now.Add(-time.Minute)}
	if err := metrics.New(os.Getenv("NOCONE_VM_URL")).Write(context.Background(), []metrics.Sample{sample}); err != nil {
		t.Fatal(err)
	}
	listURL := base + "/devices/" + created.ID + "/telemetry"
	var rows []TelemetryValue
	for range 60 {
		status, body = call(t, http.MethodGet, listURL, "", admin)
		if status != http.StatusOK {
			t.Fatalf("list %d %s", status, body)
		}
		if err := json.Unmarshal([]byte(body), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if len(rows) != 1 || rows[0].Path != path || rows[0].Value != 42 {
		t.Fatalf("rows %+v, body %s", rows, body)
	}
	graph := base + "/devices/" + created.ID + "/metrics?kind=gnmi&range=1h&path=" + neturl.QueryEscape(path)
	status, body = call(t, http.MethodGet, graph, "", admin)
	if status != http.StatusOK || !strings.Contains(body, "42") {
		t.Fatalf("graph %d %s", status, body)
	}
	// An attempt to break out of the path mustn't reach another tenant's numbers.
	escape := base + "/devices/" + created.ID + "/metrics?kind=gnmi&range=1h&path=" + neturl.QueryEscape(`x"} or nocone_gnmi_value{path=~".+`)
	status, body = call(t, http.MethodGet, escape, "", admin)
	if status != http.StatusOK || strings.Contains(body, "42") {
		t.Fatalf("escape %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/devices/"+created.ID+"/metrics?kind=gnmi&range=1h", "", admin); status != http.StatusBadRequest {
		t.Errorf("no path: %d", status)
	}
	if err := auth.CreateUser(context.Background(), pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	if status, _ := call(t, http.MethodGet, listURL, "", other); status != http.StatusNotFound {
		t.Errorf("list across tenants: %d", status)
	}
}

func TestFleetFlowsAddUpDevicesAndStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if err := auth.CreateUser(ctx, pool, "Other", "flow-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "flow-other", "correct horse battery")
	add := func(session *http.Cookie, host string) (id, tenant string) {
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, session)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		_, me := call(t, http.MethodGet, base+"/auth/me", "", session)
		var u struct {
			TenantID string `json:"tenant_id"`
		}
		if err := json.Unmarshal([]byte(me), &u); err != nil {
			t.Fatal(err)
		}
		return d.ID, u.TenantID
	}
	first, tenant := add(admin, "192.0.2.70")
	second, _ := add(admin, "192.0.2.71")
	foreign, foreignTenant := add(other, "192.0.2.72")
	insert := func(tenantID, device string, bytes int64) {
		err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO flow_minutes (tenant_id, device_id, minute, src, dst, protocol, dst_port, bytes, packets) VALUES ($1, $2, date_trunc('minute', now()), '10.0.0.1', '10.0.0.2', 6, 443, $3, 1)`, tenantID, device, bytes)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(tenant, first, 100)
	insert(tenant, second, 50)
	insert(foreignTenant, foreign, 7000)
	status, body := call(t, http.MethodGet, base+"/flows?hours=1", "", admin)
	if status != http.StatusOK {
		t.Fatalf("flows %d %s", status, body)
	}
	var rows []struct {
		Bytes int64 `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(body), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Bytes != 150 {
		t.Fatalf("expected one row of 150 bytes, without the other tenant's: %s", body)
	}
}

func TestAlertHistoryCountsBySeverityAndStaysInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if err := auth.CreateUser(ctx, pool, "Other", "history-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "history-other", "correct horse battery")
	var tenant, otherTenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'history-other'`).Scan(&otherTenant); err != nil {
		t.Fatal(err)
	}
	add := func(session *http.Cookie, host, tenantID, severity string, age time.Duration, key string) {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, session)
		if status != http.StatusCreated && status != http.StatusConflict {
			t.Fatalf("device %d %s", status, body)
		}
		err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
			var rule, device string
			if err := tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, severity) VALUES ($1, $2, 'device_down', $3) RETURNING id::text`, tenantID, "history "+key, severity).Scan(&rule); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT id::text FROM devices WHERE host = $1`, host).Scan(&device); err != nil {
				return err
			}
			at := time.Now().Add(-age)
			_, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at, resolved_at) VALUES ($1, $2, $3, $4, 'resolved', $5, 'x', $6, $6, $6)`, tenantID, rule, device, key, severity, at)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add(admin, "192.0.2.93", tenant, "critical", 0, "a")
	add(admin, "192.0.2.93", tenant, "warning", 0, "b")
	add(admin, "192.0.2.93", tenant, "serious", 0, "c")
	add(admin, "192.0.2.93", tenant, "critical", 40*time.Hour, "too-old")
	add(other, "192.0.2.94", otherTenant, "critical", 0, "d")

	status, body := call(t, http.MethodGet, base+"/overview/alert-history", "", admin)
	if status != http.StatusOK {
		t.Fatalf("%d %s", status, body)
	}
	var buckets []AlertBucket
	if err := json.Unmarshal([]byte(body), &buckets); err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 12 {
		t.Fatalf("buckets: %d", len(buckets))
	}
	total := AlertBucket{}
	for _, b := range buckets {
		total.Critical += b.Critical
		total.Serious += b.Serious
		total.Warning += b.Warning
	}
	if total.Critical != 1 || total.Serious != 1 || total.Warning != 1 {
		t.Fatalf("totals %+v from %s", total, body)
	}
	// The same alerts over any period, for the graph's own page.
	raised := func(query string, session *http.Cookie) map[string]float64 {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/overview/alerts-raised?"+query, "", session)
		if status != http.StatusOK {
			t.Fatalf("alerts raised %s: %d %s", query, status, body)
		}
		var result metrics.RangeResult
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		totals := map[string]float64{}
		for _, series := range result.Series {
			if len(series.Values) != len(result.Times) {
				t.Fatalf("%s: %d values for %d times", series.Name, len(series.Values), len(result.Times))
			}
			for _, v := range series.Values {
				totals[series.Name] += *v
			}
		}
		return totals
	}
	long, short := raised("range=30d", admin), raised("range=24h", admin)
	if long["Critical"] < short["Critical"] || short["Critical"] < 1 {
		t.Errorf("alerts raised: 30d %v, 24h %v", long, short)
	}
	future := time.Now().Add(-24 * time.Hour)
	if got := raised(fmt.Sprintf("from=%d&to=%d", future.Add(-time.Hour).Unix(), future.Unix()), admin); got["Critical"] > short["Critical"] {
		t.Errorf("a past hour: %v", got)
	}
	if status, _ := call(t, http.MethodGet, base+"/overview/alerts-raised?range=nonsense", "", admin); status != http.StatusBadRequest {
		t.Errorf("a bad range: %d", status)
	}
	if last := buckets[11]; last.Critical != 1 || !last.At.Add(2*time.Hour).After(time.Now()) {
		t.Fatalf("the newest period: %+v", last)
	}
}

func TestDeviceGraphsAreForThisDeviceOnly(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	add := func(host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		id := body[strings.Index(body, `"id":"`)+6:]
		return id[:strings.Index(id, `"`)]
	}
	device, otherDevice := add("192.0.2.97"), add("192.0.2.98")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	entity := func(deviceID, name string) string {
		t.Helper()
		var id string
		err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, state, state_text, attrs) VALUES ($1, $2, 'sensor', $3, $3, 40, '°C', '', '', '{}') RETURNING id::text`, tenant, deviceID, name).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second, foreign := entity(device, "Sensor one"), entity(device, "Sensor two"), entity(otherDevice, "Elsewhere")
	const port1, port2 = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2"
	now := time.Now()
	var samples []metrics.Sample
	labels := func(extra ...string) map[string]string {
		out := map[string]string{"tenant": tenant, "device": device}
		for i := 0; i+1 < len(extra); i += 2 {
			out[extra[i]] = extra[i+1]
		}
		return out
	}
	for i := range 20 {
		at := now.Add(time.Duration(i-20) * time.Minute)
		samples = append(samples,
			metrics.Sample{Name: "nocone_device_up", Labels: labels(), Value: 1, At: at},
			metrics.Sample{Name: "nocone_device_uptime_seconds", Labels: labels(), Value: 86400 + float64(i)*60, At: at},
			metrics.Sample{Name: "nocone_device_poll_seconds", Labels: labels(), Value: 0.5, At: at},
			metrics.Sample{Name: "nocone_entity_value", Labels: labels("entity", first), Value: 40, At: at},
			metrics.Sample{Name: "nocone_entity_value", Labels: labels("entity", second), Value: 50, At: at},
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: labels("port", port1), Value: float64(i) * 60 * 1000, At: at},
			metrics.Sample{Name: "nocone_port_in_packets_total", Labels: labels("port", port1), Value: float64(i) * 60 * 100, At: at},
			metrics.Sample{Name: "nocone_port_in_ucast_total", Labels: labels("port", port1), Value: float64(i) * 60 * 90, At: at},
			metrics.Sample{Name: "nocone_port_in_bcast_total", Labels: labels("port", port1), Value: float64(i) * 60 * 10, At: at},
			metrics.Sample{Name: "nocone_port_in_discards_total", Labels: labels("port", port1), Value: float64(i) * 60 * 3, At: at},
			metrics.Sample{Name: "nocone_port_in_ipv6_octets_total", Labels: labels("port", port1), Value: float64(i) * 60 * 100, At: at},
			metrics.Sample{Name: "nocone_port_fdb_entries", Labels: labels("port", port1), Value: 4, At: at},
			metrics.Sample{Name: "nocone_port_ethernet_errors_total", Labels: labels("port", port1, "kind", "fcs"), Value: float64(i) * 60 * 5, At: at},
			metrics.Sample{Name: "nocone_port_ethernet_errors_total", Labels: labels("port", port1, "kind", "carrier"), Value: 3, At: at},
			metrics.Sample{Name: "nocone_port_out_packets_total", Labels: labels("port", port1), Value: float64(i) * 60 * 40, At: at},
			metrics.Sample{Name: "nocone_port_in_errors_total", Labels: labels("port", port1), Value: float64(i) * 60 * 2, At: at},
			metrics.Sample{Name: "nocone_port_out_errors_total", Labels: labels("port", port2), Value: float64(i) * 60 * 9, At: at},
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: labels("port", port1), Value: float64(i) * 60 * 2000, At: at},
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: labels("port", port2), Value: float64(i) * 60 * 500, At: at},
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: labels("port", port2), Value: float64(i) * 60 * 500, At: at},
		)
	}
	if err := metrics.New(os.Getenv("NOCONE_VM_URL")).Write(ctx, samples); err != nil {
		t.Fatal(err)
	}
	url := base + "/devices/" + device
	lastValue := func(body string, series int) float64 {
		t.Helper()
		var parsed struct {
			Series []struct {
				Name   string     `json:"name"`
				Values []*float64 `json:"values"`
			} `json:"series"`
		}
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			t.Fatal(err)
		}
		if series >= len(parsed.Series) {
			return -1
		}
		for i := len(parsed.Series[series].Values) - 1; i >= 0; i-- {
			if v := parsed.Series[series].Values[i]; v != nil {
				return *v
			}
		}
		return -1
	}
	wait := func(path string, series int, ok func(float64) bool) string {
		t.Helper()
		var body string
		for range 80 {
			var status int
			status, body = call(t, http.MethodGet, url+path, "", admin)
			if status != http.StatusOK {
				t.Fatalf("%s: %d %s", path, status, body)
			}
			if ok(lastValue(body, series)) {
				return body
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("%s never settled: %s", path, body)
		return ""
	}
	wait("/metrics?kind=availability&range=1h", 0, func(v float64) bool { return v == 100 })
	wait("/metrics?kind=uptime&range=1h", 0, func(v float64) bool { return v > 1 && v < 1.1 })
	wait("/metrics?kind=poll&range=1h", 0, func(v float64) bool { return v == 0.5 })
	body := wait("/metrics?kind=entities&range=1h&ids="+first+","+second, 1, func(v float64) bool { return v == 50 })
	if !strings.Contains(body, "Sensor one") || !strings.Contains(body, "Sensor two") {
		t.Errorf("series should carry their names: %s", body)
	}
	for name, ids := range map[string]string{"another device's item": foreign, "nonsense": `x"} or vector(1) or {a="`, "too many": strings.Repeat(first+",", 12) + first} {
		status, _ := call(t, http.MethodGet, url+"/metrics?kind=entities&range=1h&ids="+neturl.QueryEscape(ids), "", admin)
		if status != http.StatusNotFound && status != http.StatusBadRequest {
			t.Errorf("%s: %d", name, status)
		}
	}

	// 100 and 40 packets a second, and 2 errors a second on this port. The 9 belong to the other port.
	near := func(want float64) func(float64) bool {
		return func(v float64) bool { return v > want*0.9 && v < want*1.1 }
	}
	wait("/metrics?kind=packets&range=1h&port="+port1, 0, near(100))
	wait("/metrics?kind=unicast&range=1h&port="+port1, 0, near(90))
	// The graph of every port, for each thing it can show.
	for _, metric := range []string{"traffic", "unicast", "nonunicast", "discards", "errors"} {
		status, body := call(t, http.MethodGet, base+"/devices/"+device+"/ports/graphs?range=1h&metric="+metric, "", admin)
		if status != http.StatusOK || !strings.Contains(body, `"ports"`) {
			t.Errorf("%s: %d %s", metric, status, body)
		}
	}
	if status, _ := call(t, http.MethodGet, base+"/devices/"+device+"/ports/graphs?range=1h&metric=x", "", admin); status != http.StatusBadRequest {
		t.Errorf("unknown graph: %d", status)
	}
	wait("/metrics?kind=nonunicast&range=1h&port="+port1, 2, near(10))
	wait("/metrics?kind=discards&range=1h&port="+port1, 0, near(3))
	wait("/metrics?kind=ipv6&range=1h&port="+port1, 0, near(800))
	wait("/metrics?kind=fdb&range=1h&port="+port1, 0, near(4))
	// 1000 bytes and 100 packets a second are 10 bytes each.
	wait("/metrics?kind=pktsize&range=1h&port="+port1, 0, near(10))
	body = wait("/metrics?kind=ethernet&range=1h&port="+port1, 0, near(5))
	if !strings.Contains(body, `"name":"FCS"`) || strings.Contains(body, "Carrier") {
		t.Errorf("Ethernet errors should name what happened, and only that: %s", body)
	}
	wait("/metrics?kind=packets&range=1h&port="+port1, 1, near(40))
	wait("/metrics?kind=errors&range=1h&port="+port1, 0, near(2))
	if _, body := call(t, http.MethodGet, url+"/metrics?kind=errors&range=1h&port="+port1, "", admin); lastValue(body, 1) != -1 && lastValue(body, 1) > 0 {
		t.Errorf("another port's errors showed up: %s", body)
	}
	for _, bad := range []string{"", "not-a-port", neturl.QueryEscape(`x"} or vector(1)`)} {
		if status, _ := call(t, http.MethodGet, url+"/metrics?kind=packets&range=1h&port="+bad, "", admin); status != http.StatusBadRequest {
			t.Errorf("port %q: %d", bad, status)
		}
	}

	var graphs PortGraphs
	for range 80 {
		status, body := call(t, http.MethodGet, url+"/ports/graphs?range=1h", "", admin)
		if status != http.StatusOK {
			t.Fatalf("port graphs %d %s", status, body)
		}
		if err := json.Unmarshal([]byte(body), &graphs); err != nil {
			t.Fatal(err)
		}
		if len(graphs.Ports) == 2 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(graphs.Ports) != 2 || len(graphs.Times) == 0 {
		t.Fatalf("graphs: %+v", graphs)
	}
	latest := func(values []*float64) float64 {
		for i := len(values) - 1; i >= 0; i-- {
			if values[i] != nil {
				return *values[i]
			}
		}
		return -1
	}
	// 1000 and 2000 bytes a second are 8 and 16 kilobits.
	if got := latest(graphs.Ports[port1].In); got < 7000 || got > 9000 {
		t.Errorf("port 1 in: %f", got)
	}
	if got := latest(graphs.Ports[port1].Out); got < 14000 || got > 18000 {
		t.Errorf("port 1 out: %f", got)
	}
	if status, body := call(t, http.MethodGet, base+"/devices/"+otherDevice+"/ports/graphs?range=1h", "", admin); status != http.StatusOK || strings.Contains(body, port1) {
		t.Errorf("another device's ports: %d %s", status, body)
	}
	if err := auth.CreateUser(ctx, pool, "Graph other", "graph-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "graph-other", "correct horse battery")
	if status, _ := call(t, http.MethodGet, url+"/ports/graphs?range=1h", "", other); status != http.StatusNotFound {
		t.Errorf("across tenants: %d", status)
	}
}

type countingReader struct {
	mu    sync.Mutex
	reads int
	fail  bool
	block chan struct{}
}

func (c *countingReader) ReadPort(_ context.Context, _ string, ifIndex int) (poller.PortCounters, error) {
	if c.block != nil {
		<-c.block
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	if c.fail {
		return poller.PortCounters{}, errors.New("no answer")
	}
	return poller.PortCounters{InOctets: uint64(1000 * c.reads), OutOctets: uint64(ifIndex), OperUp: true, AdminUp: true}, nil
}

func TestLivePortReadsAreSharedAndStayOnTheDevice(t *testing.T) {
	var pool *pgxpool.Pool
	reader := &countingReader{}
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		s.UsePortReader(reader)
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	add := func(host string, port int) (string, string) {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		id := body[strings.Index(body, `"id":"`)+6:]
		id = id[:strings.Index(id, `"`)]
		var tenant, portID string
		if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
			t.Fatal(err)
		}
		err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, if_type, speed_bps, admin_up, oper_up) VALUES ($1, $2, $3, 'ether1', '', 6, 1000000000, true, true) RETURNING id::text`, tenant, id, port).Scan(&portID)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id, portID
	}
	device, port := add("192.0.2.101", 7)
	otherDevice, otherPort := add("192.0.2.102", 9)
	url := base + "/devices/" + device + "/ports/" + port + "/live"

	status, body := call(t, http.MethodGet, url, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"out_octets":7`) {
		t.Fatalf("live %d %s", status, body)
	}
	// Asking again straight away, as a second viewer would, doesn't reach the device.
	for range 5 {
		if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusOK {
			t.Fatalf("again: %d", status)
		}
	}
	if reader.reads != 1 {
		t.Errorf("the device was asked %d times", reader.reads)
	}
	time.Sleep(liveMinInterval + 50*time.Millisecond)
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusOK || reader.reads != 2 {
		t.Errorf("after the interval: %d, %d reads", status, reader.reads)
	}

	// A port of another device, another tenant, and a device polled from a remote site are all refused.
	if status, _ := call(t, http.MethodGet, base+"/devices/"+device+"/ports/"+otherPort+"/live", "", admin); status != http.StatusNotFound {
		t.Errorf("another device's port: %d", status)
	}
	if err := auth.CreateUser(ctx, pool, "Live other", "live-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "live-other", "correct horse battery")
	if status, _ := call(t, http.MethodGet, url, "", other); status != http.StatusNotFound {
		t.Errorf("across tenants: %d", status)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET collector_site = 'branch' WHERE id = $1`, otherDevice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if status, _ := call(t, http.MethodGet, base+"/devices/"+otherDevice+"/ports/"+otherPort+"/live", "", admin); status != http.StatusConflict {
		t.Errorf("remote site: %d", status)
	}

	// A device that stops answering is reported, and isn't asked again any faster.
	reader.mu.Lock()
	reader.fail = true
	before := reader.reads
	reader.mu.Unlock()
	time.Sleep(liveMinInterval + 50*time.Millisecond)
	for range 3 {
		if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusBadGateway {
			t.Errorf("no answer: %d", status)
		}
	}
	if got := reader.reads - before; got != 1 {
		t.Errorf("a silent device was asked %d times", got)
	}
}

func TestConnectionsAndNotesStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.103","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	for i, alias := range []string{"Cust: Acme [100M] {C-1}", "Uplink to rack 1", "Transit: Upstream [10G]"} {
		err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps, admin_up, oper_up, in_bps) VALUES ($1, $2, $3, $4, $5, 1000000000, true, true, 5000)`, tenant, id, i+1, "ether"+strconv.Itoa(i+1), alias)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	status, body = call(t, http.MethodGet, base+"/connections", "", admin)
	if status != http.StatusOK {
		t.Fatalf("connections %d %s", status, body)
	}
	var list []device.Connection
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Role != "customer" || list[0].Name != "Acme" || list[0].ContractBps != 100_000_000 || list[0].Circuit != "C-1" || list[1].Role != "transit" {
		t.Fatalf("connections: %+v", list)
	}
	if err := auth.CreateUser(ctx, pool, "Notes other", "notes-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "notes-other", "correct horse battery")
	if status, body := call(t, http.MethodGet, base+"/connections", "", other); status != http.StatusOK || strings.Contains(body, "Acme") {
		t.Errorf("another tenant's connections: %d %s", status, body)
	}

	notes := base + "/devices/" + id + "/notes"
	if status, body := call(t, http.MethodGet, notes, "", admin); status != http.StatusOK || !strings.Contains(body, `"notes":""`) {
		t.Fatalf("empty notes %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPut, notes, `{"notes":"Spare PSU in rack 4"}`, admin); status != http.StatusNoContent {
		t.Fatalf("save %d", status)
	}
	if status, body := call(t, http.MethodGet, notes, "", admin); status != http.StatusOK || !strings.Contains(body, "Spare PSU") {
		t.Errorf("read %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPut, notes, `{"notes":"`+strings.Repeat("x", 20001)+`"}`, admin); status != http.StatusBadRequest {
		t.Errorf("too long: %d", status)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if status, _ := call(t, method, notes, `{"notes":"taken over"}`, other); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	if status, _ := call(t, http.MethodPost, base+"/users", `{"username":"notes-viewer","role":"viewer","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'notes-viewer'`); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "notes-viewer", "correct horse battery")
	if status, _ := call(t, http.MethodGet, notes, "", viewer); status != http.StatusOK {
		t.Errorf("a viewer should read notes: %d", status)
	}
	if status, _ := call(t, http.MethodPut, notes, `{"notes":"x"}`, viewer); status != http.StatusForbidden {
		t.Errorf("a viewer changed notes: %d", status)
	}
}

func TestDeletedPortsCanBeListedAndForgotten(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.104","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant, portID string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO deleted_ports (id, tenant_id, device_id, if_index, name) VALUES (gen_random_uuid(), $1, $2, 5, 'gone1') RETURNING id::text`, tenant, id).Scan(&portID)
	})
	if err != nil {
		t.Fatal(err)
	}
	url := base + "/devices/" + id + "/ports/deleted"
	if status, body := call(t, http.MethodGet, url, "", admin); status != http.StatusOK || !strings.Contains(body, "gone1") {
		t.Fatalf("list %d %s", status, body)
	}
	if err := auth.CreateUser(ctx, pool, "Ports other", "ports-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "ports-other", "correct horse battery")
	if status, _ := call(t, http.MethodGet, url, "", other); status != http.StatusNotFound {
		t.Errorf("list across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, url+"/"+portID, "", other); status != http.StatusNotFound {
		t.Errorf("forget across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/users", `{"username":"ports-viewer","role":"viewer","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'ports-viewer'`); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "ports-viewer", "correct horse battery")
	if status, _ := call(t, http.MethodDelete, url+"/"+portID, "", viewer); status != http.StatusForbidden {
		t.Errorf("a viewer forgot a port: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, url+"/"+portID, "", admin); status != http.StatusNoContent {
		t.Fatalf("forget: %d", status)
	}
	if status, body := call(t, http.MethodGet, url, "", admin); status != http.StatusOK || strings.Contains(body, "gone1") {
		t.Errorf("after forgetting %d %s", status, body)
	}
}

func TestMaintenanceWindowsHoldTheirDevices(t *testing.T) {
	var pool *pgxpool.Pool
	var store *device.Store
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		store = s.devices
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	add := func(session *http.Cookie, host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"c"}}`, session)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		id := body[strings.Index(body, `"id":"`)+6:]
		return id[:strings.Index(id, `"`)]
	}
	one, two, three := add(admin, "192.0.2.105"), add(admin, "192.0.2.106"), add(admin, "192.0.2.107")
	if err := auth.CreateUser(ctx, pool, "Windows other", "windows-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "windows-other", "correct horse battery")
	foreign := add(other, "192.0.2.108")
	held := func(id string, session *http.Cookie) bool {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/devices/"+id, "", session)
		if status != http.StatusOK {
			t.Fatalf("device %d", status)
		}
		return !strings.Contains(body, `"maintenance_until":null`)
	}
	window := func(session *http.Cookie, name string, from, to time.Duration, extra string) (int, string) {
		t.Helper()
		now := time.Now().UTC()
		return call(t, http.MethodPost, base+"/maintenance-windows", fmt.Sprintf(`{"name":%q,"starts_at":%q,"ends_at":%q%s}`, name, now.Add(from).Format(time.RFC3339), now.Add(to).Format(time.RFC3339), extra), session)
	}

	// In the future, nothing is held yet.
	status, body := window(admin, "Later", time.Hour, 2*time.Hour, `,"device_id":"`+one+`"`)
	if status != http.StatusCreated {
		t.Fatalf("later %d %s", status, body)
	}
	if held(one, admin) {
		t.Error("a future window held its device")
	}
	if err := store.ApplyWindows(ctx, time.Now().Add(90*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !held(one, admin) || held(two, admin) {
		t.Errorf("when it comes due: one %v, two %v", held(one, admin), held(two, admin))
	}

	// Under way already: it applies at once, to a group's members only.
	status, body = call(t, http.MethodPost, base+"/groups", `{"name":"Site B","devices":["`+two+`"]}`, admin)
	if status >= 300 {
		t.Fatalf("group %d %s", status, body)
	}
	status, body = call(t, http.MethodGet, base+"/groups", "", admin)
	var groups []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &groups); err != nil || status != http.StatusOK || len(groups) != 1 {
		t.Fatalf("groups %d %s %v", status, body, err)
	}
	status, body = window(admin, "Now", -time.Minute, time.Hour, `,"group_id":"`+groups[0].ID+`"`)
	if status != http.StatusCreated {
		t.Fatalf("now %d %s", status, body)
	}
	var made struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &made); err != nil {
		t.Fatal(err)
	}
	if !held(two, admin) || held(three, admin) {
		t.Errorf("group window: two %v, three %v", held(two, admin), held(three, admin))
	}
	status, body = call(t, http.MethodGet, base+"/maintenance-windows", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"status":"active"`) || !strings.Contains(body, `"target_name":"Site B"`) {
		t.Errorf("list %d %s", status, body)
	}

	// Removing it releases the device.
	if status, _ := call(t, http.MethodDelete, base+"/maintenance-windows/"+made.ID, "", other); status != http.StatusNotFound {
		t.Errorf("delete across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/maintenance-windows/"+made.ID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if held(two, admin) {
		t.Error("removing a window should release its devices")
	}

	// One with no target covers this tenant only, and a longer hold by hand isn't cut short.
	longer := time.Now().Add(48 * time.Hour)
	if status, body := call(t, http.MethodPost, base+"/devices/"+three+"/maintenance", `{"minutes":2880}`, admin); status >= 300 {
		t.Fatalf("by hand %d %s", status, body)
	}
	if status, body := window(admin, "Everything", -time.Minute, time.Hour, ""); status != http.StatusCreated {
		t.Fatalf("everything %d %s", status, body)
	}
	if !held(two, admin) || held(foreign, other) {
		t.Errorf("everything: two %v, another tenant's %v", held(two, admin), held(foreign, other))
	}
	var until time.Time
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT maintenance_until FROM devices WHERE id = $1`, three).Scan(&until)
	}); err != nil {
		t.Fatal(err)
	}
	if until.Before(longer.Add(-time.Minute)) {
		t.Errorf("a longer hold was cut short: %v", until)
	}

	// Another tenant's device or group can't be named, nor can bad input get through.
	for name, extra := range map[string]string{"device": `,"device_id":"` + foreign + `"`, "group": `,"group_id":"` + foreign + `"`, "nonsense": `,"device_id":"x' OR 1=1"`} {
		if status, _ := window(admin, "Bad", time.Hour, 2*time.Hour, extra); status != http.StatusBadRequest {
			t.Errorf("%s: %d", name, status)
		}
	}
	if status, _ := window(admin, "Backwards", 2*time.Hour, time.Hour, ""); status != http.StatusBadRequest {
		t.Errorf("backwards: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/users", `{"username":"windows-viewer","role":"viewer","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'windows-viewer'`); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "windows-viewer", "correct horse battery")
	if status, _ := window(viewer, "Viewer", time.Hour, 2*time.Hour, ""); status != http.StatusForbidden {
		t.Errorf("a viewer planned a window: %d", status)
	}
}

func TestLogsSearchPageAndStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.109","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.110","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	otherDevice := body[strings.Index(body, `"id":"`)+6:]
	otherDevice = otherDevice[:strings.Index(otherDevice, `"`)]
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		// Only the events below: adding the devices logged a line each.
		if _, err := tx.Exec(ctx, `DELETE FROM device_events`); err != nil {
			return err
		}
		for i, e := range []struct {
			device, severity, message string
			age                       time.Duration
		}{
			{id, "warning", "Port ether1 speed changed from 1000 Mb/s to 100 Mb/s", time.Minute},
			{id, "critical", "Device stopped responding", 2 * time.Minute},
			{id, "warning", "MAC changed: 10.0.0.5: aa to bb", 3 * time.Minute},
			{id, "good", "Device is back up", 48 * time.Hour},
			{id, "warning", "Use is 100% now", 4 * time.Minute},
			{otherDevice, "warning", "Port on another device changed", time.Minute},
		} {
			if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, $3, $4, $5)`, tenant, e.device, e.severity, e.message, now.Add(-e.age).Add(time.Duration(i)*time.Millisecond)); err != nil {
				return err
			}
		}
		var rule string
		if err := tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, severity) VALUES ($1, 'Log test', 'device_down', 'critical') RETURNING id::text`, tenant).Scan(&rule); err != nil {
			return err
		}
		for i, state := range []string{"firing", "resolved", "pending"} {
			at := now.Add(-time.Duration(i+1) * time.Hour)
			var resolved *time.Time
			if state == "resolved" {
				resolved = &now
			}
			if _, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at, resolved_at) VALUES ($1, $2, $3, $4, $5, 'critical', $6, $7, $7, $8)`, tenant, rule, id, state, state, "alert "+state, at, resolved); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	type page struct {
		Total int `json:"total"`
		Items []struct {
			Message  string `json:"message"`
			Category string `json:"category"`
		} `json:"items"`
	}
	get := func(session *http.Cookie, path string) page {
		t.Helper()
		status, body := call(t, http.MethodGet, base+path, "", session)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, status, body)
		}
		var out page
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	deviceFilter := "&device=" + id
	if got := get(admin, "/logs/events?limit=2"+deviceFilter); got.Total != 5 || len(got.Items) != 2 || got.Items[0].Message != "Port ether1 speed changed from 1000 Mb/s to 100 Mb/s" || got.Items[0].Category != "port" {
		t.Errorf("first page: %+v", got)
	}
	if got := get(admin, "/logs/events?limit=2&offset=2"+deviceFilter); got.Total != 5 || len(got.Items) != 2 || got.Items[0].Message != "MAC changed: 10.0.0.5: aa to bb" || got.Items[0].Category != "network" {
		t.Errorf("second page: %+v", got)
	}
	if got := get(admin, "/logs/events?category=availability"+deviceFilter); got.Total != 2 {
		t.Errorf("category: %+v", got)
	}
	if got := get(admin, "/logs/events?severity=critical"+deviceFilter); got.Total != 1 {
		t.Errorf("severity: %+v", got)
	}
	if got := get(admin, "/logs/events?q=SPEED"+deviceFilter); got.Total != 1 {
		t.Errorf("search: %+v", got)
	}
	// A percent sign is looked for as itself, not as a wildcard.
	if got := get(admin, "/logs/events?q="+neturl.QueryEscape("100%")+deviceFilter); got.Total != 1 || got.Items[0].Message != "Use is 100% now" {
		t.Errorf("literal percent: %+v", got)
	}
	from := now.Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	if got := get(admin, "/logs/events?from="+from+deviceFilter); got.Total != 4 {
		t.Errorf("from: %+v", got)
	}
	if got := get(admin, "/logs/events?to="+from+deviceFilter); got.Total != 1 {
		t.Errorf("to: %+v", got)
	}
	if got := get(admin, "/logs/events?limit=100"); got.Total != 6 {
		t.Errorf("every device: %+v", got)
	}
	if got := get(admin, "/logs/alerts?limit=100"+deviceFilter); got.Total != 2 {
		t.Errorf("alerts without pending ones: %+v", got)
	}
	if got := get(admin, "/logs/alerts?state=resolved"+deviceFilter); got.Total != 1 || got.Items[0].Message != "alert resolved" {
		t.Errorf("alert state: %+v", got)
	}
	if got := get(admin, "/logs/alerts?q="+neturl.QueryEscape("50%")+deviceFilter); got.Total != 0 {
		t.Errorf("alert literal percent: %+v", got)
	}
	if got := get(admin, "/logs/syslog?limit=10"+deviceFilter); got.Total != 0 {
		t.Errorf("syslog: %+v", got)
	}
	for _, bad := range []string{"/logs/events?severity=x", "/logs/events?category=x", "/logs/events?device=x", "/logs/events?from=yesterday", "/logs/alerts?state=x", "/logs/syslog?device=x"} {
		if status, _ := call(t, http.MethodGet, base+bad, "", admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if err := auth.CreateUser(ctx, pool, "Logs other", "logs-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "logs-other", "correct horse battery")
	for _, path := range []string{"/logs/events?limit=100", "/logs/events?device=" + id, "/logs/alerts?device=" + id, "/logs/syslog?device=" + id} {
		if got := get(other, path); got.Total != 0 {
			t.Errorf("%s across tenants: %+v", path, got)
		}
	}

	// Settings: keeping syslog is each tenant's choice, and listening on a port is the installation's.
	if status, body := call(t, http.MethodPut, base+"/settings", `{"default_poll_interval_s":60,"syslog_retention_days":14,"syslog_keep_severity":5}`, admin); status != http.StatusOK || !strings.Contains(body, `"syslog_retention_days":14`) {
		t.Errorf("tenant settings %d %s", status, body)
	}
	for _, bad := range []string{`{"default_poll_interval_s":60,"syslog_retention_days":0}`, `{"default_poll_interval_s":60,"syslog_keep_severity":9}`} {
		if status, _ := call(t, http.MethodPut, base+"/settings", bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if status, _ := call(t, http.MethodPut, base+"/settings", `{"default_poll_interval_s":60}`, admin); status != http.StatusOK {
		t.Errorf("reset: %d", status)
	}
	listeners := `{"udp_enabled":true,"udp_port":1514,"tcp_enabled":false,"tcp_port":1514}`
	if status, _ := call(t, http.MethodPut, base+"/platform/syslog", listeners, admin); status != http.StatusForbidden {
		t.Errorf("a tenant's administrator changed listeners: %d", status)
	}
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, http.MethodPut, base+"/platform/syslog", `{"udp_port":0,"tcp_port":514}`, admin); status != http.StatusBadRequest {
		t.Errorf("bad port: %d %s", status, body)
	}
	if status, body := call(t, http.MethodPut, base+"/platform/syslog", listeners, admin); status != http.StatusNoContent {
		t.Errorf("listeners: %d %s", status, body)
	}
	if status, body := call(t, http.MethodGet, base+"/platform/syslog", "", admin); status != http.StatusOK || !strings.Contains(body, `"udp_port":1514`) {
		t.Errorf("read listeners %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPut, base+"/platform/syslog", `{"udp_port":514,"tcp_port":514}`, admin); status != http.StatusNoContent {
		t.Errorf("reset listeners: %d", status)
	}
}

func TestPortFiltersFindTheRightPortsAndStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.105","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		name                 string
		ifType               int
		speed                int64
		duplex               string
		inErrors, inDiscards int64
	}{
		{"fibre1", 6, 10_000_000_000, "full", 0, 0},
		{"copper1", 6, 1_000_000_000, "half", 3, 0},
		{"copper2", 6, 1_000_000_000, "full", 0, 4},
		{"pppoe1", 23, 0, "", 0, 0},
	}
	for i, r := range rows {
		err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, if_type, speed_bps, duplex, in_errors, in_discards, admin_up, oper_up) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, true, true)`,
				tenant, id, i+1, r.name, r.ifType, r.speed, r.duplex, r.inErrors, r.inDiscards)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		query string
		want  []string
	}{
		{"", []string{"fibre1", "copper1", "copper2", "pppoe1"}},
		{"kind=physical", []string{"fibre1", "copper1", "copper2"}},
		{"kind=virtual", []string{"pppoe1"}},
		{"duplex=half", []string{"copper1"}},
		{"speed=10000000000", []string{"fibre1"}},
		{"speed=1000000000&duplex=full", []string{"copper2"}},
		{"problems=1", []string{"copper1", "copper2"}},
		{"kind=virtual&problems=1", nil},
	}
	for _, c := range cases {
		status, body := call(t, http.MethodGet, base+"/ports?"+c.query, "", admin)
		if status != http.StatusOK {
			t.Errorf("%q: %d %s", c.query, status, body)
			continue
		}
		for _, r := range rows {
			found := strings.Contains(body, `"`+r.name+`"`)
			if found != slices.Contains(c.want, r.name) {
				t.Errorf("%q: %s found=%v in %s", c.query, r.name, found, body)
			}
		}
	}
	for _, bad := range []string{"kind=x", "duplex=x"} {
		if status, _ := call(t, http.MethodGet, base+"/ports?"+bad, "", admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ports SET trunk = true, pvid = 10 WHERE name = 'fibre1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The list has to carry the same details as the port's own page.
	if _, body := call(t, http.MethodGet, base+"/ports?speed=10000000000", "", admin); !strings.Contains(body, `"trunk":true`) || !strings.Contains(body, `"pvid":10`) {
		t.Errorf("trunk and VLAN missing from the list: %s", body)
	}
	if err := auth.CreateUser(ctx, pool, "Filters other", "filters-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "filters-other", "correct horse battery")
	if status, body := call(t, http.MethodGet, base+"/ports?kind=physical", "", other); status != http.StatusOK || strings.Contains(body, "copper1") {
		t.Errorf("another tenant's ports: %d %s", status, body)
	}
}

func TestVersionIsShownOnlyAfterSignIn(t *testing.T) {
	srv := testServerWith(t, func(_ *Server, _ *pgxpool.Pool) {})
	base := srv.URL + "/api/v1/version"
	if status, _ := call(t, http.MethodGet, base, "", nil); status != http.StatusUnauthorized {
		t.Errorf("signed out: %d", status)
	}
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, body := call(t, http.MethodGet, base, "", admin); status != http.StatusOK || !strings.Contains(body, `"version":"dev"`) {
		t.Errorf("signed in: %d %s", status, body)
	}
}

func TestIgnoredPortsAndCollectionStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.106","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant, portID string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name) VALUES ($1, $2, 1, 'eth1') RETURNING id::text`, tenant, id).Scan(&portID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name) VALUES ($1, $2, 'process', 'p:1', 'init'), ($1, $2, 'arp', 'a:1', '192.0.2.1')`, tenant, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ignored := base + "/devices/" + id + "/ports/" + portID + "/ignored"
	if status, body := call(t, http.MethodPut, ignored, `{"ignored":true}`, admin); status != http.StatusNoContent {
		t.Fatalf("ignore %d %s", status, body)
	}
	if _, body := call(t, http.MethodGet, base+"/devices/"+id+"/ports", "", admin); !strings.Contains(body, `"ignored":true`) {
		t.Errorf("not ignored: %s", body)
	}
	collection := base + "/devices/" + id + "/collection"
	if status, body := call(t, http.MethodPut, collection, `{"disabled_kinds":["process"]}`, admin); status != http.StatusNoContent {
		t.Fatalf("collection %d %s", status, body)
	}
	if _, body := call(t, http.MethodGet, base+"/devices/"+id, "", admin); !strings.Contains(body, `"disabled_kinds":["process"]`) {
		t.Errorf("not saved: %s", body)
	}
	_, body = call(t, http.MethodGet, base+"/devices/"+id+"/entities", "", admin)
	if strings.Contains(body, `"init"`) || !strings.Contains(body, "192.0.2.1") {
		t.Errorf("should remove only what was turned off: %s", body)
	}
	// One table by itself: only its rows go, and it's listed as off.
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name) SELECT tenant_id, id, 'status', k, k FROM devices, unnest(ARRAY['sml-drive:1', 'sml-drive-cleaning:1', 'sml-library']) k WHERE id = $1`, id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE devices SET poll_parts = '{"sml-drive": {"k": "status", "n": 1}, "sml-library": {"k": "status", "n": 1}, "ups-battery": {"k": "power", "n": 0}, "hr-process": {"k": "process", "n": 9}}' WHERE id = $1`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, http.MethodPut, collection, `{"disabled_kinds":["process","table:sml-drive"]}`, admin); status != http.StatusNoContent {
		t.Fatalf("table off %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base+"/devices/"+id+"/entities", "", admin)
	if strings.Contains(body, `"sml-drive:1"`) || !strings.Contains(body, "sml-drive-cleaning:1") || !strings.Contains(body, `"sml-library"`) {
		t.Errorf("one table off removed the wrong rows: %s", body)
	}
	if _, body := call(t, http.MethodGet, collection, "", admin); body != `[{"id":"sml-drive","kind":"status","rows":1,"off":true},{"id":"sml-library","kind":"status","rows":1,"off":false}]`+"\n" {
		t.Errorf("tables: %s", body)
	}
	if status, _ := call(t, http.MethodPut, collection, `{"disabled_kinds":["../x"]}`, admin); status != http.StatusBadRequest {
		t.Errorf("bad kind: %d", status)
	}
	if err := auth.CreateUser(ctx, pool, "Ignore other", "ignore-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "ignore-other", "correct horse battery")
	if status, _ := call(t, http.MethodPut, ignored, `{"ignored":false}`, other); status != http.StatusNotFound {
		t.Errorf("another tenant's port: %d", status)
	}
	if status, _ := call(t, http.MethodPut, collection, `{"disabled_kinds":[]}`, other); status != http.StatusNotFound {
		t.Errorf("another tenant's device: %d", status)
	}
	if _, body := call(t, http.MethodGet, base+"/devices/"+id+"/ports", "", admin); !strings.Contains(body, `"ignored":true`) {
		t.Errorf("another tenant changed it: %s", body)
	}
}

func TestCheckersOverTheAPIStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.107","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant, entity string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE devices SET status = 'up' WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, speed_bps, admin_up, oper_up, in_bps) VALUES ($1, $2, 1, 'busy1', 1000, true, true, 950), ($1, $2, 2, 'calm1', 1000, true, true, 10)`, tenant, id); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, value) VALUES ($1, $2, 'sensor', 'k', 'Inlet', 50) RETURNING id::text`, tenant, id).Scan(&entity)
	})
	if err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, http.MethodGet, base+"/alert-rules/catalog", "", admin); status != http.StatusOK || !strings.Contains(body, `"in_use_percent"`) || !strings.Contains(body, `"device_fields"`) {
		t.Errorf("catalog %d %s", status, body)
	}
	checker := `{"name":"Busy","kind":"checker","entity_type":"port","severity":"warning","for_seconds":0,"enabled":true,"match_all":true,"send_recovery":true,"conditions":[{"metric":"in_use_percent","op":"gt","value":"90"}]}`
	status, body = call(t, http.MethodPost, base+"/alert-rules/test", checker, admin)
	if status != http.StatusOK || !strings.Contains(body, `"matched":2`) || !strings.Contains(body, `"failing":1`) {
		t.Errorf("test %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPost, base+"/alert-rules/test", `{"entity_type":"port","severity":"warning","conditions":[{"metric":"nonsense","op":"gt","value":"1"}]}`, admin); status != http.StatusBadRequest {
		t.Errorf("unknown metric: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/alert-rules", checker, admin); status >= 300 {
		t.Fatalf("create %d %s", status, body)
	}
	_, list := call(t, http.MethodGet, base+"/alert-rules", "", admin)
	found := regexp.MustCompile(`"id":"([0-9a-f-]+)","name":"Busy"`).FindStringSubmatch(list)
	if found == nil {
		t.Fatalf("not listed: %s", list)
	}
	entries := base + "/alert-rules/" + found[1] + "/entries"
	if status, body := call(t, http.MethodGet, entries, "", admin); status != http.StatusOK || !strings.Contains(body, "busy1") || !strings.Contains(body, `"status":"failing"`) {
		t.Errorf("entries %d %s", status, body)
	}
	// Saving an older kind of rule keeps its recovery notifications on.
	_, plain := call(t, http.MethodGet, base+"/alert-rules", "", admin)
	if strings.Contains(plain, `"send_recovery":false`) {
		t.Errorf("a rule lost its recovery notifications: %s", plain)
	}
	limits := base + "/devices/" + id + "/entities/" + entity + "/limits"
	if status, body := call(t, http.MethodPut, limits, `{"limit_low":10,"limit_high":40}`, admin); status != http.StatusNoContent {
		t.Errorf("limits %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPut, limits, `{"limit_low":40,"limit_warn_high":50,"limit_high":45}`, admin); status != http.StatusBadRequest {
		t.Errorf("low above high: %d", status)
	}
	if _, body := call(t, http.MethodGet, base+"/devices/"+id+"/entities", "", admin); !strings.Contains(body, `"limit_high":40`) {
		t.Errorf("limit not saved: %s", body)
	}
	if err := auth.CreateUser(ctx, pool, "Checker other", "checker-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "checker-other", "correct horse battery")
	if status, _ := call(t, http.MethodGet, entries, "", other); status != http.StatusNotFound {
		t.Errorf("another tenant's entries: %d", status)
	}
	if status, _ := call(t, http.MethodPut, limits, `{"limit_high":1}`, other); status != http.StatusNotFound {
		t.Errorf("another tenant's limits: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/alert-rules/test", checker, other); status != http.StatusOK || strings.Contains(body, "busy1") {
		t.Errorf("another tenant's ports in a test: %d %s", status, body)
	}
}

func TestBillsOverTheAPIStayInTenant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.108","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	var tenant, port string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM bills`); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name) VALUES ($1, $2, 1, 'bill1') RETURNING id::text`, tenant, id).Scan(&port)
	})
	if err != nil {
		t.Fatal(err)
	}
	input := `{"name":"Acme","kind":"cdr","commit_bps":100000000,"billing_day":1,"customer_id":"C-1","port_ids":["` + port + `"]}`
	if status, _ := call(t, http.MethodPost, base+"/bills", `{"name":"","kind":"cdr","commit_bps":1,"billing_day":1,"port_ids":["`+port+`"]}`, admin); status != http.StatusBadRequest {
		t.Errorf("no name: %d", status)
	}
	status, body = call(t, http.MethodPost, base+"/bills", input, admin)
	if status != http.StatusCreated {
		t.Fatalf("create %d %s", status, body)
	}
	bill := body[strings.Index(body, `"id":"`)+6:]
	bill = bill[:strings.Index(bill, `"`)]
	if status, body := call(t, http.MethodGet, base+"/bills", "", admin); status != http.StatusOK || !strings.Contains(body, `"Acme"`) || !strings.Contains(body, `"period_start"`) {
		t.Errorf("list %d %s", status, body)
	}
	if status, body := call(t, http.MethodGet, base+"/bills/"+bill, "", admin); status != http.StatusOK || !strings.Contains(body, `"bill1"`) || !strings.Contains(body, `"periods":[]`) {
		t.Errorf("get %d %s", status, body)
	}
	if status, body := call(t, http.MethodGet, base+"/bills/"+bill+"/samples", "", admin); status != http.StatusOK || !strings.Contains(body, `"95th in"`) {
		t.Errorf("samples %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/bills/"+bill+"/samples?at=nonsense", "", admin); status != http.StatusBadRequest {
		t.Errorf("bad time: %d", status)
	}
	if err := auth.CreateUser(ctx, pool, "Bills other", "bills-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "bills-other", "correct horse battery")
	if _, body := call(t, http.MethodGet, base+"/bills", "", other); strings.Contains(body, "Acme") {
		t.Errorf("another tenant's bills: %s", body)
	}
	for method, url := range map[string]string{http.MethodGet: base + "/bills/" + bill, http.MethodDelete: base + "/bills/" + bill} {
		if status, _ := call(t, method, url, "", other); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	if status, _ := call(t, http.MethodPut, base+"/bills/"+bill, input, other); status == http.StatusNoContent {
		t.Error("changed another tenant's bill")
	}
	if status, _ := call(t, http.MethodPost, base+"/bills", input, other); status != http.StatusBadRequest {
		t.Errorf("put another tenant's port on a bill: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/bills/"+bill, "", admin); status != http.StatusNoContent {
		t.Errorf("delete: %d", status)
	}
}

func TestDashboardsBelongToTheirOwnersAndShareOnPurpose(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1/dashboards"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	create := func(body string, who *http.Cookie) string {
		t.Helper()
		status, out := call(t, http.MethodPost, base, body, who)
		if status != http.StatusCreated {
			t.Fatalf("create %d %s", status, out)
		}
		id := out[strings.Index(out, `"id":"`)+6:]
		return id[:strings.Index(id, `"`)]
	}
	layout := `[{"id":"a","widget":"graph","x":0,"y":0,"w":6,"h":8,"config":{"device":"x","range":"24h"}}]`
	private := create(`{"name":"Private","layout":`+layout+`}`, admin)
	shared := create(`{"name":"Wall","shared":true,"layout":`+layout+`}`, admin)
	status, body := call(t, http.MethodGet, base, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"range":"24h"`) || !strings.Contains(body, `"device":"x"`) || !strings.Contains(body, `"can_edit":true`) {
		t.Errorf("settings should come back as saved: %d %s", status, body)
	}
	for name, bad := range map[string]string{
		"no name":        `{"name":" "}`,
		"long name":      `{"name":"` + strings.Repeat("x", 81) + `"}`,
		"off the grid":   `{"name":"x","layout":[{"id":"a","widget":"g","x":50,"y":0,"w":6,"h":8}]}`,
		"too wide":       `{"name":"x","layout":[{"id":"a","widget":"g","x":0,"y":0,"w":13,"h":8}]}`,
		"same id twice":  `{"name":"x","layout":[{"id":"a","widget":"g","x":0,"y":0,"w":1,"h":1},{"id":"a","widget":"g","x":0,"y":0,"w":1,"h":1}]}`,
		"settings shape": `{"name":"x","layout":[{"id":"a","widget":"g","x":0,"y":0,"w":1,"h":1,"config":[1]}]}`,
	} {
		if status, _ := call(t, http.MethodPost, base, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", name, status)
		}
	}
	// A colleague sees what's shared but can only copy it, and can't see the private one.
	addUser(t, "Acme", "dash-viewer", "viewer")
	colleague := signIn(t, srv.URL, "dash-viewer", "correct horse battery")
	_, body = call(t, http.MethodGet, base, "", colleague)
	if !strings.Contains(body, `"Wall"`) || strings.Contains(body, "Private") || strings.Contains(body, `"can_edit":true`) {
		t.Errorf("colleague sees: %s", body)
	}
	for _, id := range []string{shared, private} {
		if status, _ := call(t, http.MethodPut, base+"/"+id, `{"name":"Taken"}`, colleague); status != http.StatusNotFound {
			t.Errorf("colleague changed %s: %d", id, status)
		}
		if status, _ := call(t, http.MethodDelete, base+"/"+id, "", colleague); status != http.StatusNotFound {
			t.Errorf("colleague deleted %s: %d", id, status)
		}
	}
	mine := create(`{"name":"Colleague's"}`, colleague)
	// An administrator can look after what's shared, but not someone's private dashboard.
	if status, _ := call(t, http.MethodPut, base+"/"+mine, `{"name":"Mine now"}`, admin); status != http.StatusNotFound {
		t.Errorf("admin changed a private dashboard: %d", status)
	}
	// Another tenant sees nothing, shared or not.
	if err := auth.CreateUser(ctx, pool, "Dash other", "dash-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "dash-other", "correct horse battery")
	if _, body := call(t, http.MethodGet, base, "", other); strings.Contains(body, "Wall") {
		t.Errorf("another tenant's dashboards: %s", body)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+shared, "", other); status != http.StatusNotFound {
		t.Errorf("across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+shared, "", admin); status != http.StatusNoContent {
		t.Errorf("own delete: %d", status)
	}
}

// Someone's arrangement of the overview page is theirs alone, and can go back to the standard one.
func TestOverviewLayoutIsEachPersonsOwn(t *testing.T) {
	srv := testServerWith(t, nil)
	base := srv.URL + "/api/v1/overview/layout"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, body := call(t, http.MethodGet, base, "", admin); status != http.StatusOK || !strings.Contains(body, `"layout":null`) {
		t.Fatalf("before any change: %d %s", status, body)
	}
	layout := `{"layout":[{"id":"a","widget":"network_summary","x":0,"y":0,"w":4,"h":3}]}`
	if status, body := call(t, http.MethodPut, base, layout, admin); status != http.StatusNoContent {
		t.Fatalf("save: %d %s", status, body)
	}
	if _, body := call(t, http.MethodGet, base, "", admin); !strings.Contains(body, "network_summary") {
		t.Errorf("after saving: %s", body)
	}
	addUser(t, "Acme", "view-only", "viewer")
	viewer := signIn(t, srv.URL, "view-only", "correct horse battery")
	if _, body := call(t, http.MethodGet, base, "", viewer); !strings.Contains(body, `"layout":null`) {
		t.Errorf("someone else sees it: %s", body)
	}
	if status, body := call(t, http.MethodPut, base, `{"layout":[{"id":"v","widget":"clock","x":0,"y":0,"w":3,"h":4}]}`, viewer); status != http.StatusNoContent {
		t.Errorf("a viewer arranges their own page: %d %s", status, body)
	}
	if _, body := call(t, http.MethodGet, base, "", admin); strings.Contains(body, "clock") {
		t.Errorf("a viewer's arrangement reached the admin: %s", body)
	}
	// Removing everything is a choice, and isn't the same as never having arranged it.
	if status, _ := call(t, http.MethodPut, base, `{"layout":[]}`, admin); status != http.StatusNoContent {
		t.Errorf("empty: %d", status)
	}
	if _, body := call(t, http.MethodGet, base, "", admin); !strings.Contains(body, `"layout":[]`) {
		t.Errorf("after emptying: %s", body)
	}
	for _, bad := range []string{
		`{"layout":[{"id":"a","widget":"x","x":99,"y":0,"w":4,"h":3}]}`,
		`{"layout":[{"id":"a","widget":"x","x":0,"y":0,"w":4,"h":3},{"id":"a","widget":"x","x":4,"y":0,"w":4,"h":3}]}`,
	} {
		if status, _ := call(t, http.MethodPut, base, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if status, _ := call(t, http.MethodPut, base, layout, admin); status != http.StatusNoContent {
		t.Errorf("save again: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base, "", admin); status != http.StatusNoContent {
		t.Errorf("reset: %d", status)
	}
	if _, body := call(t, http.MethodGet, base, "", admin); !strings.Contains(body, `"layout":null`) {
		t.Errorf("after reset: %s", body)
	}
}

// A graph can be read for any period, and a period that makes no sense is refused.
func TestGraphWindows(t *testing.T) {
	read := func(query string) (time.Time, time.Time, time.Duration, bool) {
		r := httptest.NewRequest(http.MethodGet, "/x?"+query, nil)
		start, end, step, _, ok := window(r)
		return start, end, step, ok
	}
	now := time.Now()
	for _, name := range []string{"6h", "2d", "90d", "1y", "3y"} {
		if _, _, _, ok := read("range=" + name); !ok {
			t.Errorf("range %s refused", name)
		}
	}
	from, to := now.Add(-48*time.Hour).Unix(), now.Add(-24*time.Hour).Unix()
	start, end, step, ok := read(fmt.Sprintf("from=%d&to=%d&points=720", from, to))
	if !ok || start.Unix() != from || end.Unix() != to || step != 2*time.Minute {
		t.Errorf("a period: %v %v %v %v", start, end, step, ok)
	}
	// Asking about the future stops at now.
	if _, end, _, ok := read(fmt.Sprintf("from=%d&to=%d", from, now.Add(time.Hour).Unix())); !ok || end.After(time.Now()) {
		t.Errorf("into the future: %v %v", end, ok)
	}
	if _, _, step, _ := read(fmt.Sprintf("from=%d&to=%d&points=999999", from, to)); step < 24*time.Hour/maxGraphPoints {
		t.Errorf("too many points: %v", step)
	}
	for _, bad := range []string{
		"range=nonsense", "from=abc&to=5", "from=5", "to=5",
		fmt.Sprintf("from=%d&to=%d", to, from), fmt.Sprintf("from=%d&to=%d", now.Add(time.Hour).Unix(), now.Add(2*time.Hour).Unix()), "from=1&to=9999999999",
	} {
		if _, _, _, ok := read(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestHistoryStartsWhenMonitoringBegan(t *testing.T) {
	srv := testServerWith(t, nil)
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodGet, srv.URL+"/api/v1/history/start", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"start":null`) {
		t.Errorf("no devices yet: %d %s", status, body)
	}
}

// Those who look after the installation are told before graphs stop recording.
func TestLowDiskIsNoticedFromTheMetricStore(t *testing.T) {
	free := "2e+09"
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "vm_other 1\nvm_free_disk_space_bytes{path=\"/x\"} %s\nvm_free_disk_space_limit_bytes{path=\"/x\"} 1000000000\n", free)
	}))
	defer store.Close()
	s := &Server{metrics: metrics.New(store.URL)}
	got := s.lowDisk(context.Background())
	if got == nil || got.FreeBytes != 2_000_000_000 || got.LimitBytes != 1_000_000_000 {
		t.Fatalf("low: %+v", got)
	}
	// Plenty left, once the last reading is old enough to read again.
	free = "20000000000"
	if s.lowDisk(context.Background()) == nil {
		t.Error("read again straight away")
	}
	s.diskCheckedAt = time.Now().Add(-2 * diskCheckEvery)
	if got := s.lowDisk(context.Background()); got != nil {
		t.Errorf("plenty left: %+v", got)
	}
	// A store that can't say leaves the last answer alone rather than raising an alarm.
	store.Close()
	s.diskCheckedAt = time.Time{}
	if got := s.lowDisk(context.Background()); got != nil {
		t.Errorf("store away: %+v", got)
	}
}

func TestOnlyPlatformAdminsSeeDiskWarnings(t *testing.T) {
	srv := testServerWith(t, nil)
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if _, body := call(t, http.MethodGet, srv.URL+"/api/v1/overview", "", admin); strings.Contains(body, "disk_low") {
		t.Errorf("an ordinary administrator: %s", body[:min(len(body), 200)])
	}
}

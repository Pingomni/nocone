package api

import (
	"context"
	"encoding/json"
	"net/http"
	neturl "net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/gnmi"
	"github.com/Pingomni/nocone/internal/metrics"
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
	if last := buckets[11]; last.Critical != 1 || !last.At.Add(2*time.Hour).After(time.Now()) {
		t.Fatalf("the newest period: %+v", last)
	}
}

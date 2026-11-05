package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/problem"
)

func TestProblemsOpenClearAndReturn(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM problems`)
			return err
		})
	})
	add := func(host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	a, b := add("192.0.2.121"), add("192.0.2.122")
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	store := problem.NewStore(pool)
	start := time.Now()
	scan := func(device string, after time.Duration) problem.ScanResult {
		t.Helper()
		result, err := store.Scan(ctx, tenant, device, start.Add(after))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	list := func(query string) []problem.Problem {
		t.Helper()
		status, body := call(t, http.MethodGet, base+query, "", admin)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", query, status, body)
		}
		var out []problem.Problem
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	events := func(device, like string) int {
		t.Helper()
		n := 0
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message LIKE $2`, device, like).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	set(`UPDATE devices SET status = 'up'`)
	set(`UPDATE devices SET status = 'down', status_reason = 'timeout' WHERE id = $1`, a)

	// A look at the healthy device neither finds nor touches anything.
	if got := scan(b, 0); got.Devices != 1 || got.Open != 0 || got.Watching != 0 {
		t.Fatalf("one healthy device: %+v", got)
	}
	// Seen, but not yet for long enough.
	if got := scan("", 0); got.Devices != 2 || got.Watching != 1 || got.Opened != 0 {
		t.Fatalf("first look: %+v", got)
	}
	if got := list("/problems"); len(got) != 0 {
		t.Fatalf("listed too soon: %+v", got)
	}
	if got := scan("", 3*time.Minute); got.Opened != 1 || got.Open != 1 {
		t.Fatalf("after holding: %+v", got)
	}
	open := list("/problems")
	if len(open) != 1 || open[0].Kind != "unreachable" || open[0].DeviceID == nil || *open[0].DeviceID != a || open[0].Severity != "critical" || open[0].DeviceName == "" || !strings.Contains(strings.Join(open[0].Evidence, " "), "timeout") {
		t.Fatalf("opened: %+v", open)
	}
	if events(a, "Problem found: %") != 1 {
		t.Fatal("not in the device's event log")
	}
	if got := list("/devices/" + b + "/problems"); len(got) != 0 {
		t.Fatalf("on the other device: %+v", got)
	}
	if got := list("/devices/" + a + "/problems"); len(got) != 1 {
		t.Fatalf("on its own device: %+v", got)
	}
	// Scanning stays quiet about what it already knows.
	if got := scan("", 4*time.Minute); got.Opened != 0 || got.Open != 1 || events(a, "Problem found: %") != 1 {
		t.Fatalf("again: %+v", got)
	}

	// Someone takes it on, through the API.
	status, body := call(t, http.MethodPost, base+"/problems/"+open[0].ID+"/ack", "", admin)
	if status != http.StatusNoContent {
		t.Fatalf("ack %d %s", status, body)
	}
	if got := list("/problems"); got[0].AckedBy != "admin" || got[0].AckedAt == nil {
		t.Fatalf("after ack: %+v", got[0])
	}

	// Closed while still happening, it leaves the list and comes back at the next scan, needing attention again.
	status, body = call(t, http.MethodPost, base+"/problems/"+open[0].ID+"/close", "", admin)
	if status != http.StatusNoContent {
		t.Fatalf("close %d %s", status, body)
	}
	if got := list("/problems"); len(got) != 0 {
		t.Fatalf("still listed after closing: %+v", got)
	}
	if got := list("/problems?state=resolved"); len(got) != 1 || got[0].ClosedBy != "admin" || got[0].ClosedAt == nil {
		t.Fatalf("closed: %+v", got)
	}
	if got := list("/problems?state=resolved&to=2000-01-01T00:00:00Z"); len(got) != 0 {
		t.Fatalf("closed long before it happened: %+v", got)
	}
	if got := list("/problems?state=resolved&from=2000-01-01T00:00:00Z"); len(got) != 1 {
		t.Fatalf("since long ago: %+v", got)
	}
	if status, _ := call(t, http.MethodGet, base+"/problems?state=resolved&from=nonsense", "", admin); status != http.StatusBadRequest {
		t.Errorf("a bad date: %d", status)
	}
	if status, _ = call(t, http.MethodPost, base+"/problems/"+open[0].ID+"/close", "", admin); status != http.StatusNotFound {
		t.Errorf("closed twice: %d", status)
	}
	if got := scan("", 5*time.Minute); got.Opened != 1 || got.Open != 1 {
		t.Fatalf("still there after closing: %+v", got)
	}
	if got := list("/problems"); len(got) != 1 || got[0].ID != open[0].ID || got[0].ClosedAt != nil || got[0].ClosedBy != "" || got[0].AckedAt != nil {
		t.Fatalf("opened again: %+v", got)
	}
	if events(a, "Problem closed but still there, opened again: %") != 1 {
		t.Fatal("reopening isn't in the event log")
	}
	if status, _ = call(t, http.MethodPost, base+"/problems/"+open[0].ID+"/ack", "", admin); status != http.StatusNoContent {
		t.Fatalf("ack again: %d", status)
	}

	// A look at another device much later doesn't clear this one.
	scan(b, time.Hour)
	if got := list("/problems"); len(got) != 1 {
		t.Fatalf("cleared by looking elsewhere: %+v", got)
	}

	// Fixed: it waits to be sure, then clears.
	set(`UPDATE devices SET status = 'up' WHERE id = $1`, a)
	if got := scan("", 10*time.Minute); got.Resolved != 0 || got.Open != 1 {
		t.Fatalf("cleared too soon: %+v", got)
	}
	if got := scan("", 20*time.Minute); got.Resolved != 1 || got.Open != 0 {
		t.Fatalf("should clear: %+v", got)
	}
	if got := list("/problems?state=resolved"); len(got) != 1 || got[0].ResolvedAt == nil {
		t.Fatalf("resolved: %+v", got)
	}
	if events(a, "Problem cleared: %") != 1 {
		t.Fatal("clearing not logged")
	}

	// Back soon after: the same problem, at once, needing attention again.
	set(`UPDATE devices SET status = 'down' WHERE id = $1`, a)
	if got := scan("", 25*time.Minute); got.Opened != 1 || got.Open != 1 {
		t.Fatalf("return: %+v", got)
	}
	again := list("/problems")
	if len(again) != 1 || again[0].ID != open[0].ID || again[0].Occurrences != 3 || again[0].AckedAt != nil || again[0].ResolvedAt != nil {
		t.Fatalf("returned: %+v", again)
	}
	if len(list("/problems?state=resolved")) != 0 {
		t.Fatal("still listed as resolved")
	}
	set(`UPDATE devices SET status = 'up' WHERE id = $1`, a)
	scan("", 45*time.Minute)

	// A short spike leaves nothing behind.
	set(`UPDATE devices SET cpu_percent = 95 WHERE id = $1`, b)
	if got := scan("", 46*time.Minute); got.Watching != 1 {
		t.Fatalf("spike: %+v", got)
	}
	set(`UPDATE devices SET cpu_percent = 10 WHERE id = $1`, b)
	if got := scan("", 47*time.Minute); got.Watching != 0 || got.Open != 0 {
		t.Fatalf("after spike: %+v", got)
	}

	// Maintenance means it's expected.
	set(`UPDATE devices SET status = 'down', maintenance_until = $2 WHERE id = $1`, b, start.Add(24*time.Hour))
	if got := scan("", 48*time.Minute); got.Watching != 0 {
		t.Fatalf("in maintenance: %+v", got)
	}
	set(`UPDATE devices SET status = 'up', maintenance_until = NULL WHERE id = $1`, b)

	// Devices failing together: one problem, for the whole network.
	set(`UPDATE devices SET status = 'down'`)
	set(`INSERT INTO device_events (tenant_id, device_id, severity, message, at) SELECT tenant_id, id, 'critical', 'Device stopped responding', $1 FROM devices`, start.Add(49*time.Minute))
	scan("", 50*time.Minute)
	scan("", 53*time.Minute)
	shared := list("/problems")
	if len(shared) != 1 || shared[0].Kind != "devices_together" || shared[0].DeviceID != nil {
		t.Fatalf("together: %+v", shared)
	}

	// Someone limited to device groups can't see a problem that names other devices, or check everything.
	scoped := db.WithDeviceScope(ctx, []string{"00000000-0000-0000-0000-000000000001"})
	if got, err := store.List(scoped, tenant, "", false, nil, nil); err != nil || len(got) != 0 {
		t.Fatalf("scoped: %v %+v", err, got)
	}
	if _, err := store.Scan(scoped, tenant, a, start.Add(54*time.Minute)); err != problem.ErrNotFound {
		t.Fatalf("scoped scan of a hidden device: %v", err)
	}
	status, _ = call(t, http.MethodPost, base+"/devices/00000000-0000-4000-8000-000000000001/problems/scan", "", admin)
	if status != http.StatusNotFound {
		t.Fatalf("missing device: %d", status)
	}

	// Another customer sees none of it.
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	status, body = call(t, http.MethodGet, base+"/problems", "", other)
	if status != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Fatalf("other tenant: %d %s", status, body)
	}
	status, _ = call(t, http.MethodPost, base+"/problems/"+shared[0].ID+"/ack", "", other)
	if status != http.StatusNotFound {
		t.Fatalf("other tenant's ack: %d", status)
	}
	status, body = call(t, http.MethodPost, base+"/problems/scan", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"devices":2`) {
		t.Fatalf("scan: %d %s", status, body)
	}
}

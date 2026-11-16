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

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/problem"
	"github.com/Pingomni/nocone/internal/trace"
)

// One acknowledgement covers a problem and the alerts shown under it; an attack names the customer
// it is aimed at; a path's trouble belongs to the device it leaves the network through.
func TestThingsThatBelongTogetherAreLinked(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	_ = pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant)
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM problems; DELETE FROM alerts; DELETE FROM ddos_events; DELETE FROM trace_targets;
				DELETE FROM ipam_addresses; DELETE FROM ipam_subnets; DELETE FROM ipam_sections; DELETE FROM ipam_clients; DELETE FROM alert_rules WHERE name = 'Down' AND kind = 'device_down'`)
			return err
		})
	})
	add := func(host, name string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","display_name":"`+name+`","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	edge, core := add("192.0.2.201", "edge-1"), add("192.0.2.202", "core-1")
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	value := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&v) }); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// A serious problem on edge-1, with a warning alert under it and a critical one beside it.
	var rule string
	rule = value(`INSERT INTO alert_rules (tenant_id, name, kind, severity) VALUES ($1, 'Down', 'device_down', 'critical') RETURNING id::text`, tenant)
	prob := value(`INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, first_seen, last_seen, opened_at)
		VALUES ($1, $2, 'p1', 'test', 'serious', 'open', 'Edge is struggling', now(), now(), now()) RETURNING id::text`, tenant, edge)
	under := value(`INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at)
		VALUES ($1, $2, $3, 'a', 'firing', 'warning', 'under', now(), now()) RETURNING id::text`, tenant, rule, edge)
	beside := value(`INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at)
		VALUES ($1, $2, $3, 'b', 'firing', 'critical', 'beside', now(), now()) RETURNING id::text`, tenant, rule, edge)
	if status, body := call(t, http.MethodPost, base+"/problems/"+prob+"/ack", "", admin); status >= 300 {
		t.Fatalf("ack problem %d %s", status, body)
	}
	if value(`SELECT acked_by FROM alerts WHERE id = $1`, under) != "admin" || value(`SELECT acked_by FROM alerts WHERE id = $1`, beside) != "" {
		t.Fatal("acknowledging the problem didn't take exactly the alert shown under it")
	}
	// The other way: acknowledging an alert under core-1's problem takes the problem on too.
	prob2 := value(`INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, first_seen, last_seen, opened_at)
		VALUES ($1, $2, 'p2', 'test', 'warning', 'open', 'Core is warm', now(), now(), now()) RETURNING id::text`, tenant, core)
	alert2 := value(`INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at)
		VALUES ($1, $2, $3, 'c', 'firing', 'warning', 'warm', now(), now()) RETURNING id::text`, tenant, rule, core)
	if status, body := call(t, http.MethodPost, base+"/alerts/"+alert2+"/ack", "", admin); status >= 300 {
		t.Fatalf("ack alert %d %s", status, body)
	}
	if value(`SELECT acked_by FROM problems WHERE id = $1`, prob2) != "admin" {
		t.Fatal("acknowledging the alert left its problem waiting")
	}

	// An attack on an address in a customer's subnet names the customer.
	client := value(`INSERT INTO ipam_clients (tenant_id, name) VALUES ($1, 'Acme Hosting') RETURNING id::text`, tenant)
	section := value(`INSERT INTO ipam_sections (tenant_id, name) VALUES ($1, 'Customers') RETURNING id::text`, tenant)
	exec(`INSERT INTO ipam_subnets (tenant_id, section_id, cidr, client_id) VALUES ($1, $2, '203.0.113.0/28', $3)`, tenant, section, client)
	exec(`INSERT INTO ddos_events (tenant_id, source, target, vector, summary, started_at, last_seen_at) VALUES ($1, 'flow', '203.0.113.5', 'UDP flood', 'x', now(), now())`, tenant)
	if status, body := call(t, http.MethodGet, base+"/ddos", "", admin); status != http.StatusOK || !strings.Contains(body, `"client":"Acme Hosting"`) {
		t.Fatalf("ddos %d %s", status, body)
	}

	// A path out through core-1 that is losing packets is core-1's problem.
	target := value(`INSERT INTO trace_targets (tenant_id, name, host, state, diagnosis, final_loss, enabled) VALUES ($1, 'Upstream', '198.51.100.1', 'loss', 'Loss starts past your network.', 30, true) RETURNING id::text`, tenant)
	exec(`INSERT INTO trace_hops (target_id, tenant_id, hop, ip) VALUES ($1, $2, 1, '192.0.2.201'), ($1, $2, 2, '10.9.9.9'), ($1, $2, 3, '198.51.100.1')`, target, tenant)
	exec(`INSERT INTO entities (tenant_id, device_id, kind, key, name) VALUES ($1, $2, 'ip_address', 'ip:10.9.9.9', '10.9.9.9')`, tenant, core)
	list, err := trace.NewStore(pool).List(ctx, tenant)
	if err != nil || len(list) != 1 || list[0].ExitName != "core-1" {
		t.Fatalf("paths %+v %v", list, err)
	}
	now := time.Now()
	for i := 0; i < 2; i++ { // seen, then held long enough to open
		if _, err := problem.NewStore(pool).Scan(ctx, tenant, "", now.Add(time.Duration(i)*10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if got := value(`SELECT COALESCE(device_id::text, '') FROM problems WHERE key = 'path:' || $1`, target); got != core {
		t.Fatalf("the path's problem is on %q, want core-1", got)
	}
	// A scan of core-1 alone doesn't look at paths, so it mustn't close that problem.
	if _, err := problem.NewStore(pool).Scan(ctx, tenant, core, now.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if value(`SELECT state FROM problems WHERE key = 'path:' || $1`, target) == "resolved" {
		t.Fatal("scanning the device closed the path's problem")
	}
	// Under maintenance, the path's trouble is expected.
	exec(`UPDATE devices SET maintenance_until = now() + interval '1 hour' WHERE id = $1`, core)
	if _, err := problem.NewStore(pool).Scan(ctx, tenant, "", now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if value(`SELECT state FROM problems WHERE key = 'path:' || $1`, target) != "resolved" {
		t.Fatal("a path through a device in maintenance stayed a problem")
	}
}

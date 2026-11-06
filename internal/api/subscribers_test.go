package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

func TestSubscribersPage(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.151","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	var d struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, value, state, state_text, attrs) VALUES
		($1, $2, 'sessions', 'ppp-sessions', 'PPP sessions', 2, 'critical', 'Down from about 60', '{"role":"subscribers","usual":"58.5"}'),
		($1, $2, 'sessions', 'mikrotik-dhcp-leases', 'DHCP leases', 140, '', '', '{}')`, tenant, d.ID)
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, if_type, admin_up, oper_up, in_bps, out_bps) VALUES
		($1, $2, 100, '<pppoe-alice>', 23, true, true, 1000, 50000000), ($1, $2, 101, '<pppoe-bob>', 23, true, true, 10, 2000), ($1, $2, 1, 'ether1', 6, true, true, 9e9, 9e9)`, tenant, d.ID)
	set(`INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES
		($1, $2, 'warning', 'Port <pppoe-carol> session ended', now()), ($1, $2, 'good', 'Port <pppoe-bob> session started', now()), ($1, $2, 'warning', 'Port <pppoe-old> session ended', $3)`, tenant, d.ID, time.Now().Add(-2*time.Hour))

	status, body = call(t, http.MethodGet, base+"/subscribers", "", admin)
	var list []device.Concentrator
	if err := json.Unmarshal([]byte(body), &list); status != http.StatusOK || err != nil {
		t.Fatalf("%d %s", status, body)
	}
	if len(list) != 1 {
		t.Fatalf("%s", body)
	}
	c := list[0]
	if *c.Sessions != 2 || *c.Usual != 58.5 || c.State != "critical" || *c.Leases != 140 || c.LeasesID == "" || c.StartedLastHour != 1 || c.EndedLastHour != 1 || c.OutBps != 50002000 {
		t.Errorf("%+v", c)
	}
	if len(c.Busiest) != 2 || c.Busiest[0].Name != "<pppoe-alice>" {
		t.Errorf("busiest %+v", c.Busiest)
	}
}

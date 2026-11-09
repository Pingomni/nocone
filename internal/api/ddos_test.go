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

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/db"
)

func TestDDoSPageSettingsAndAlert(t *testing.T) {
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
			_, err := tx.Exec(ctx, `DELETE FROM ddos_events; DELETE FROM ddos_settings; DELETE FROM alert_rules WHERE name = 'DDoS test'`)
			return err
		})
	})

	// Defaults until changed.
	status, body := call(t, http.MethodGet, base+"/ddos", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"min_pps":50000`) || !strings.Contains(body, `"events":[]`) {
		t.Fatalf("ddos %d %s", status, body)
	}
	for _, bad := range []string{
		`{"enabled":true,"min_pps":5,"min_mbps":500,"factor":4,"networks":""}`,
		`{"enabled":true,"min_pps":50000,"min_mbps":500,"factor":1,"networks":""}`,
		`{"enabled":true,"min_pps":50000,"min_mbps":500,"factor":4,"networks":"not a network"}`,
	} {
		if status, body := call(t, http.MethodPut, base+"/ddos/settings", bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	if status, body := call(t, http.MethodPut, base+"/ddos/settings", `{"enabled":true,"min_pps":20000,"min_mbps":200,"factor":3,"networks":"203.0.113.0/24"}`, admin); status != http.StatusOK {
		t.Fatalf("save %d %s", status, body)
	}
	var tenantName string
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM tenants WHERE id = $1`, tenant).Scan(&tenantName)
	}); err != nil {
		t.Fatal(err)
	}
	addUser(t, tenantName, "ddos-viewer", "viewer")
	viewer := loginAs(t, srv.URL, "ddos-viewer")
	if status, body := call(t, http.MethodGet, base+"/ddos", "", viewer); status != http.StatusOK {
		t.Fatalf("a viewer can read attacks: %d %s", status, body)
	}
	if status, body := call(t, http.MethodPut, base+"/ddos/settings", `{"enabled":false,"min_pps":20000,"min_mbps":200,"factor":3,"networks":""}`, viewer); status != http.StatusForbidden || strings.Contains(body, "password") {
		t.Fatalf("a viewer changed detection: %d %s", status, body)
	}

	// An attack shows on the page and raises an alert at once.
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO ddos_events (tenant_id, source, target, vector, summary, peak_pps, peak_bps)
			VALUES ($1, 'flow', '203.0.113.9', 'NTP amplification', 'Possible DDoS on 203.0.113.9: NTP amplification, 1.2 Mpps, 4.8 Gbps', 1.2e6, 4.8e9)`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	status, body = call(t, http.MethodGet, base+"/ddos", "", viewer)
	if status != http.StatusOK || !strings.Contains(body, `"target":"203.0.113.9"`) || !strings.Contains(body, `"min_pps":20000`) {
		t.Fatalf("ddos %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, base+"/alert-rules", `{"name":"DDoS test","kind":"ddos","for_seconds":0,"severity":"critical","enabled":true}`, admin); status != http.StatusCreated {
		t.Fatalf("rule %d %s", status, body)
	}
	engine := alert.NewEngine(pool)
	found := ""
	for try := 0; try < 50 && found == ""; try++ {
		if err := engine.Evaluate(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		var alerts []struct {
			Rule    string `json:"rule_name"`
			State   string `json:"state"`
			Message string `json:"message"`
		}
		_, body := call(t, http.MethodGet, base+"/alerts", "", admin)
		if err := json.Unmarshal([]byte(body), &alerts); err != nil {
			t.Fatal(err)
		}
		for _, a := range alerts {
			if a.Rule == "DDoS test" && a.State == "firing" {
				found = a.Message
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.HasPrefix(found, "Possible DDoS on 203.0.113.9: NTP amplification") {
		t.Fatalf("alert %q", found)
	}
}

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/sources"
)

// A web API's JSON becomes a device's own measures, which alert rules can then test, with a limit
// each device can set for itself.
func TestCustomMetricsAndPerDeviceLimits(t *testing.T) {
	var pool *pgxpool.Pool
	var store *sources.Store
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		box, _ := secret.New(make([]byte, 32))
		store = sources.NewStore(p, box, nil)
		s.UseSources(store)
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM metric_sources; DELETE FROM alert_variables`)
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
	ups1, ups2 := add("192.0.2.171", "ups-1"), add("192.0.2.172", "ups-2")
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`UPDATE devices SET status = 'up'`)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"battery":{"charge":"61","minutes":42},"state":"on battery"}`))
	}))
	defer api.Close()
	source := func(device, name string) string {
		return `{"device_id":"` + device + `","name":"` + name + `","kind":"json","url":"` + api.URL + `/status","headers":"X-Api-Key: s3cret","interval_s":60,"enabled":true,
			"items":[{"name":"Charge","path":"battery.charge","unit":"%"},{"name":"Runtime","path":"battery.minutes","unit":"min"},{"name":"State","path":"state"}]}`
	}
	// Trying it shows what it would read, without keeping anything.
	status, body := call(t, http.MethodPost, base+"/metric-sources/try", source(ups1, "UPS 1"), admin)
	if status != http.StatusOK || !strings.Contains(body, `"name":"Charge","value":61`) || !strings.Contains(body, `"text":"on battery"`) {
		t.Fatalf("try %d %s", status, body)
	}
	for _, d := range [][2]string{{ups1, "UPS 1"}, {ups2, "UPS 2"}} {
		if status, body := call(t, http.MethodPost, base+"/metric-sources", source(d[0], d[1]), admin); status != http.StatusOK {
			t.Fatalf("save %d %s", status, body)
		}
	}
	if status, body := call(t, http.MethodPost, base+"/metric-sources", source(ups1, "UPS 1"), admin); status != http.StatusBadRequest {
		t.Fatalf("a second source with the same name: %d %s", status, body)
	}
	if err := store.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	status, body = call(t, http.MethodGet, base+"/metric-sources", "", admin)
	if status != http.StatusOK || strings.Contains(body, "s3cret") || !strings.Contains(body, `"has_headers":true`) || !strings.Contains(body, `"last_count":3`) {
		t.Fatalf("list %d %s", status, body)
	}
	var stored int
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM entities WHERE kind = 'custom' AND key LIKE 'src:%' AND value IS NOT NULL`).Scan(&stored)
	})
	if stored != 4 {
		t.Fatalf("%d readings kept as measures, want 4", stored)
	}

	// One rule, two limits: ups-2 has its own field, ups-1 takes the organization's default.
	if status, body := call(t, http.MethodPost, base+"/alert-variables", `{"name":"{$charge_low}","value":"50","description":"Battery charge to worry about"}`, admin); status != http.StatusOK {
		t.Fatalf("variable %d %s", status, body)
	}
	var field string
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO device_fields (tenant_id, name, kind) VALUES ($1, 'CHARGE_LOW', 'number') RETURNING id::text`, tenant).Scan(&field)
	})
	set(`UPDATE devices SET custom = jsonb_build_object($1::text, '70') WHERE id = $2`, field, ups2)
	rule := `{"name":"Battery low","kind":"checker","entity_type":"custom","severity":"warning","for_seconds":0,"enabled":true,"match_all":true,"send_recovery":true,
		"conditions":[{"metric":"value","op":"lt","value":"{$CHARGE_LOW}"}],"ruleset":{"condition":"AND","rules":[{"scope":"entity","metric":"name","op":"match","value":"*Charge"}]}}`
	status, body = call(t, http.MethodPost, base+"/alert-rules/test", rule, admin)
	if status != http.StatusOK || !strings.Contains(body, `"matched":2`) || !strings.Contains(body, `"failing":1`) {
		t.Fatalf("test %d %s", status, body)
	}
	var tested struct {
		Entries []struct {
			Device string            `json:"device"`
			Status string            `json:"status"`
			Values map[string]string `json:"values"`
		} `json:"entries"`
	}
	_ = json.Unmarshal([]byte(body), &tested)
	for _, e := range tested.Entries {
		want := map[string]string{"ups-1": "ok", "ups-2": "failing"}[e.Device]
		if e.Status != want {
			t.Fatalf("%s is %s, want %s (%v)", e.Device, e.Status, want, e.Values)
		}
	}
	if status, body := call(t, http.MethodGet, base+"/alert-variables", "", admin); status != http.StatusOK || !strings.Contains(body, `"devices":1`) {
		t.Fatalf("variables %d %s", status, body)
	}

	// Removing a source removes what it read.
	var id string
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM metric_sources WHERE name = 'UPS 1'`).Scan(&id)
	})
	if status, _ := call(t, http.MethodDelete, base+"/metric-sources/"+id, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM entities WHERE device_id = $1 AND key LIKE 'src:%'`, ups1).Scan(&stored)
	})
	if stored != 0 {
		t.Fatalf("%d readings left after the source was removed", stored)
	}
}

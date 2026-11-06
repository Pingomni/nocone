package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

func TestSetupRules(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	addDevice := func(host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"none"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("add %s: %d %s", host, status, body)
		}
		var d struct{ ID string }
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	old := addDevice("192.0.2.20")

	for _, bad := range []string{
		`{"label":"x","rules":[{"field":"host","op":"in_subnet","value":"nonsense"}],"poll_interval_s":30}`,
		`{"label":"x","rules":[{"field":"name","op":"in_subnet","value":"192.0.2.0/24"}],"poll_interval_s":30}`,
		`{"label":"x","rules":[{"field":"host","op":"in_subnet","value":"192.0.2.0/24"}]}`,
		`{"label":"x","rules":[{"field":"host","op":"in_subnet","value":"192.0.2.0/24"}],"poll_interval_s":2}`,
	} {
		if status, body := call(t, http.MethodPost, base+"/setup-rules", bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	status, body := call(t, http.MethodPost, base+"/setup-rules/preview", `{"rules":[{"field":"host","op":"in_subnet","value":"192.0.2.0/24"}]}`, admin)
	if status != http.StatusOK || !strings.Contains(body, "192.0.2.20") {
		t.Fatalf("preview: %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base+"/setup-rules", `{"label":"Branch","rules":[{"field":"host","op":"in_subnet","value":"192.0.2.9/24"}],"poll_interval_s":30,"notes":"Branch office","maintenance_hours":2,"existing":true}`, admin)
	if status != http.StatusCreated || !strings.Contains(body, `"applied":1`) {
		t.Fatalf("add: %d %s", status, body)
	}

	// A new device in the subnet is set up after its first poll, and only once.
	fresh := addDevice("192.0.2.21")
	other := addDevice("198.51.100.7")
	inTenant := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		var tenant string
		if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
			t.Fatal(err)
		}
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE devices SET last_polled_at = now()`); err != nil {
				return err
			}
			for _, id := range []string{fresh, other} {
				if err := device.SetUpNewDevice(ctx, tx, tenant, id); err != nil {
					return err
				}
				if err := device.SetUpNewDevice(ctx, tx, tenant, id); err != nil { // again: nothing
					return err
				}
			}
			return fn(tx)
		}); err != nil {
			t.Fatal(err)
		}
	}
	inTenant(func(tx pgx.Tx) error {
		check := func(id string, interval int, notes string, inMaintenance bool) {
			t.Helper()
			var gotInterval int
			var gotNotes string
			var maint bool
			if err := tx.QueryRow(ctx, `SELECT poll_interval_s, notes, COALESCE(maintenance_until > now(), false) FROM devices WHERE id = $1`, id).Scan(&gotInterval, &gotNotes, &maint); err != nil {
				t.Fatal(err)
			}
			if gotInterval != interval || gotNotes != notes || maint != inMaintenance {
				t.Errorf("%s: interval %d notes %q maintenance %v", id, gotInterval, gotNotes, maint)
			}
		}
		check(old, 30, "Branch office", true)
		check(fresh, 30, "Branch office", true)
		check(other, 60, "", false)
		var events int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message LIKE 'Set up by rule "Branch"%'`, fresh).Scan(&events); err != nil {
			t.Fatal(err)
		}
		if events != 1 {
			t.Errorf("logged %d times", events)
		}
		return nil
	})
	_, body = call(t, http.MethodGet, base+"/setup-rules", "", admin)
	if !strings.Contains(body, `"applied":2`) || !strings.Contains(body, `"value":"192.0.2.0/24"`) {
		t.Fatalf("list: %s", body)
	}
}

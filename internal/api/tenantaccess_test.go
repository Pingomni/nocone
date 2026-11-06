package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTenantAccess(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	addUser(t, "Acme", "visitor", "operator")
	addUser(t, "Beta", "beta-admin", "admin")
	addUser(t, "Gamma", "gamma-admin", "admin")
	if _, err := pool.Exec(ctx, `UPDATE users SET platform_admin = true WHERE username = 'admin'`); err != nil {
		t.Fatal(err)
	}
	tenantOf := func(username string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = $1`, username).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	acme, beta, gamma := tenantOf("visitor"), tenantOf("beta-admin"), tenantOf("gamma-admin")
	addDevice := func(cookie *http.Cookie, host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"none"}}`, cookie)
		if status != http.StatusCreated {
			t.Fatalf("add %s: %d %s", host, status, body)
		}
		var d struct{ ID string }
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	acmeDevice := addDevice(loginAs(t, srv.URL, "admin"), "192.0.2.61")
	betaDevice := addDevice(loginAs(t, srv.URL, "beta-admin"), "192.0.2.62")

	admin := loginAs(t, srv.URL, "admin")
	for _, bad := range []string{`{"username":"nobody","tenant_id":"` + beta + `","role":"viewer"}`, `{"username":"visitor","tenant_id":"` + acme + `","role":"viewer"}`, `{"username":"visitor","tenant_id":"` + beta + `","role":"owner"}`} {
		if status, body := call(t, http.MethodPost, base+"/platform/tenant-access", bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	if status, body := call(t, http.MethodPost, base+"/platform/tenant-access", `{"username":"visitor","tenant_id":"`+beta+`","role":"viewer"}`, admin); status != http.StatusNoContent {
		t.Fatalf("grant: %d %s", status, body)
	}
	// Only a platform administrator can grant it.
	if status, _ := call(t, http.MethodPost, base+"/platform/tenant-access", `{"username":"visitor","tenant_id":"`+gamma+`","role":"admin"}`, loginAs(t, srv.URL, "beta-admin")); status != http.StatusForbidden {
		t.Fatalf("a tenant admin granted access: %d", status)
	}

	visitor := loginAs(t, srv.URL, "visitor")
	_, body := call(t, http.MethodGet, base+"/auth/tenants", "", visitor)
	if strings.Count(body, `"id"`) != 2 || !strings.Contains(body, `"home":true`) || !strings.Contains(body, `"role":"viewer"`) {
		t.Fatalf("tenants: %s", body)
	}
	if status, _ := call(t, http.MethodPost, base+"/auth/tenant", `{"tenant_id":"`+gamma+`"}`, visitor); status != http.StatusForbidden {
		t.Fatalf("switched into a tenant without access: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/auth/tenant", `{"tenant_id":"`+beta+`"}`, visitor); status != http.StatusNoContent {
		t.Fatalf("switch: %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base+"/auth/me", "", visitor)
	if !strings.Contains(body, `"tenant_id":"`+beta+`"`) || !strings.Contains(body, `"home_tenant_id":"`+acme+`"`) || !strings.Contains(body, `"role":"viewer"`) {
		t.Fatalf("me in Beta: %s", body)
	}
	_, body = call(t, http.MethodGet, base+"/devices", "", visitor)
	if !strings.Contains(body, betaDevice) || strings.Contains(body, acmeDevice) {
		t.Fatalf("devices in Beta: %s", body)
	}
	// A viewer there can't change anything, whatever their role at home.
	if status, _ := call(t, http.MethodPut, base+"/devices/"+betaDevice+"/notes", `{"notes":"x"}`, visitor); status != http.StatusForbidden {
		t.Fatalf("a viewer changed a device: %d", status)
	}
	// Their own account stays at home: listing their tokens works in Beta.
	if status, _ := call(t, http.MethodGet, base+"/account/tokens", "", visitor); status != http.StatusOK {
		t.Fatalf("own tokens while away: %d", status)
	}

	// Taking access away sends the session home.
	var visitorID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM users WHERE username = 'visitor'`).Scan(&visitorID)
	_, body = call(t, http.MethodGet, base+"/platform/tenant-access", "", admin)
	if !strings.Contains(body, `"username":"visitor"`) {
		t.Fatalf("grants: %s", body)
	}
	if status, _ := call(t, http.MethodDelete, base+"/platform/tenant-access/"+visitorID+"/"+beta, "", admin); status != http.StatusNoContent {
		t.Fatal("revoke")
	}
	_, body = call(t, http.MethodGet, base+"/auth/me", "", visitor)
	if !strings.Contains(body, `"tenant_id":"`+acme+`"`) || !strings.Contains(body, `"role":"operator"`) {
		t.Fatalf("after revoking: %s", body)
	}
	_, body = call(t, http.MethodGet, base+"/devices", "", visitor)
	if !strings.Contains(body, acmeDevice) || strings.Contains(body, betaDevice) {
		t.Fatalf("devices back home: %s", body)
	}
}

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
)

// A tenant administrator who shares a tenant with an installation administrator must not be able
// to reset that account's password or second factor, change its role or scope, and so take over
// the installation.
func TestTenantAdminCantTakeOverPlatformAdmin(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, body := call(t, http.MethodPost, base+"/users", `{"username":"peer-admin","role":"admin","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("create peer admin: %d %s", status, body)
	}
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := auth.SetPlatformAdmin(ctx, pool, "admin", false); err != nil {
			t.Error(err)
		}
	}()
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'peer-admin'`); err != nil {
		t.Fatal(err)
	}
	peer := signIn(t, srv.URL, "peer-admin", "correct horse battery")
	target := userID(t, pool, "admin")
	attempts := []struct{ method, path, body string }{
		{http.MethodPost, "/users/" + target + "/password", `{"password":"taken over 12345678"}`},
		{http.MethodDelete, "/users/" + target + "/2fa", ""},
		{http.MethodPatch, "/users/" + target, `{"display_name":"x","role":"viewer","disabled":false}`},
		{http.MethodPatch, "/users/" + target, `{"display_name":"x","role":"admin","disabled":true}`},
		{http.MethodPut, "/users/" + target + "/scope", `{"scoped":true,"access":[]}`},
		{http.MethodPut, "/users/" + target + "/custom-role", `{"role_id":""}`},
	}
	for _, a := range attempts {
		if status, body := call(t, a.method, base+a.path, a.body, peer); status < 400 || !strings.Contains(body, "installation administrator") {
			t.Errorf("%s %s: %d %s", a.method, a.path, status, body)
		}
	}
	// The platform administrator still signs in with the old password.
	signIn(t, srv.URL, "admin", "correct horse battery")
	// The platform administrator can still manage the peer.
	if status, body := call(t, http.MethodPost, base+"/users/"+userID(t, pool, "peer-admin")+"/password", `{"password":"another password 123"}`, admin); status != http.StatusNoContent {
		t.Fatalf("platform admin reset a peer: %d %s", status, body)
	}
}

// The limiter keys on the client's address, not on a Bearer value it hasn't proved, so rotating
// made-up tokens doesn't buy a fresh allowance. IPv6 clients share one allowance per /64.
func TestRateLimiterIgnoresUnprovedTokens(t *testing.T) {
	limiter := newRateLimiter(1, 3)
	h := limiter.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	call := func(addr, bearer string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = addr
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	limited := false
	for i := range 10 {
		if call("192.0.2.9:1", strings.Repeat("x", i+1)) == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("rotating Bearer values avoided the limit")
	}
	if len(limiter.clients) != 1 {
		t.Fatalf("one entry per made-up token: %d", len(limiter.clients))
	}
	limited = false
	for i := range 10 {
		if call("[2001:db8::"+string(rune('1'+i))+"]:1", "") == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("addresses in one /64 each got their own allowance")
	}
}

// Routes that take more than the usual body still have a limit, set where the body is read.
func TestLargeBodyRoutesAreLimited(t *testing.T) {
	srv := testServer(t)
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	big := `{"layout":[{"id":"a","widget":"b","config":"` + strings.Repeat("A", 3<<20) + `"}]}`
	if status, _ := call(t, http.MethodPut, srv.URL+"/api/v1/overview/layout", big, admin); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("overview layout: %d", status)
	}
	if status, _ := call(t, http.MethodPost, srv.URL+"/api/v1/dashboards", big, admin); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("dashboard: %d", status)
	}
}

// Alert rules cover the whole tenant, so a user limited to some devices can read them but not
// change them, like maintenance windows and checks.
func TestScopedUsersCantChangeAlertRules(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, body := call(t, http.MethodPost, base+"/users", `{"username":"scoped-op","role":"operator","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("create %d %s", status, body)
	}
	if status, body := call(t, http.MethodPut, base+"/users/"+userID(t, pool, "scoped-op")+"/scope", `{"scoped":true,"access":[]}`, admin); status != http.StatusNoContent {
		t.Fatalf("scope %d %s", status, body)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE users SET must_change_password = false WHERE username = 'scoped-op'`); err != nil {
		t.Fatal(err)
	}
	op := signIn(t, srv.URL, "scoped-op", "correct horse battery")
	if status, body := call(t, http.MethodPost, base+"/alert-rules", `{"name":"Network loop","kind":"loop_detected","for_seconds":0,"severity":"critical","enabled":true}`, admin); status != http.StatusCreated {
		t.Fatalf("admin creates a rule: %d %s", status, body)
	}
	status, body := call(t, http.MethodGet, base+"/alert-rules", "", op)
	if status != http.StatusOK {
		t.Fatalf("read rules %d %s", status, body)
	}
	var rule string
	if i := strings.Index(body, `"id":"`); i >= 0 {
		rule = body[i+6 : i+6+36]
	} else {
		t.Fatalf("no rule to try: %s", body)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/alert-rules", `{"name":"x","kind":"device_down","severity":"warning","enabled":true}`},
		{http.MethodPatch, "/alert-rules/" + rule, `{"enabled":false}`},
		{http.MethodDelete, "/alert-rules/" + rule, ""},
	} {
		if status, body := call(t, c.method, base+c.path, c.body, op); status != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c.method, c.path, status, body)
		}
	}
}

// A tenant that isn't allowed internal addresses can't add a device on this server's loopback,
// even with the reachability test skipped. The operator's own tenant still can.
func TestDevicesHonourTheTenantsAddressPolicy(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	defer netguard.SetAllowLoopback(false)()
	netguard.SetInternalLookup(db.InternalTargets(pool))
	defer netguard.SetInternalLookup(nil)
	var tenant string
	if err := pool.QueryRow(ctx, `UPDATE tenants SET internal_targets = false WHERE id = (SELECT tenant_id FROM users WHERE username = 'admin') RETURNING id::text`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	netguard.Forget(tenant)
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	add := `{"host":"127.0.0.1","force":true,"snmp":{"version":"2c","community":"c"}}`
	if status, body := call(t, http.MethodPost, srv.URL+"/api/v1/devices", add, admin); status != http.StatusBadRequest {
		t.Fatalf("a customer tenant added a loopback device: %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, srv.URL+"/api/v1/discovery", `{"target":"127.0.0.1/32","credentials":[{"version":"2c","community":"public"}]}`, admin); status >= 300 && status != http.StatusBadRequest {
		t.Fatalf("discovery %d %s", status, body)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET internal_targets = true WHERE id = $1`, tenant); err != nil {
		t.Fatal(err)
	}
	netguard.Forget(tenant)
	if status, body := call(t, http.MethodPost, srv.URL+"/api/v1/devices", add, admin); status != http.StatusCreated {
		t.Fatalf("the operator's tenant couldn't add a loopback device: %d %s", status, body)
	}
}

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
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
		if status, body := call(t, a.method, base+a.path, a.body, peer); status < 400 {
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

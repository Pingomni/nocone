package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/checks"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/discovery"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
)

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	return testServerWith(t, nil)
}

func testServerWith(t *testing.T, configure func(*Server, *pgxpool.Pool)) *httptest.Server {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("NOCONE_TEST_DATABASE_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	ctx := context.Background()
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, device_groups, collectors, roles, scim_groups, notification_channels, report_schedules, device_fields, port_rules, syslog_filters, device_setup_rules, discovery_schedules, user_tenant_access, signin_access_rules CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	ui := fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}, "assets/a.js": {Data: []byte("x")}}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(pool, box, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	devices := device.NewStore(pool, box)
	server := New(svc, devices, metrics.New(os.Getenv("NOCONE_VM_URL")), alert.NewStore(pool, box, alert.NewSender()), false, ui)
	discoveryCtx, stop := context.WithCancel(ctx)
	disc := discovery.New(discoveryCtx, pool, devices, poller.Addresses)
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	disc.UseSecrets(box)
	server.UseDiscovery(disc, lib)
	server.UseChecks(checks.NewService(pool))
	server.ExposeMetrics("", pool)
	t.Cleanup(func() {
		stop()
		disc.Wait()
	})
	if configure != nil {
		configure(server, pool)
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, body string, headers map[string]string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func get(t *testing.T, url string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

const goodLogin = `{"username":"admin","password":"correct horse battery"}`

func TestLoginFlowOverHTTP(t *testing.T) {
	srv := testServer(t)
	if res := get(t, srv.URL+"/api/v1/auth/me"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me without session: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/auth/login", `{"username":"admin","password":"nope"}`, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad password: %d", res.StatusCode)
	}
	res := post(t, srv.URL+"/api/v1/auth/login", goodLogin, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login: %d", res.StatusCode)
	}
	cookies := res.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("unsafe cookie: %+v", cookies)
	}
	if res := get(t, srv.URL+"/api/v1/auth/me", cookies[0]); res.StatusCode != http.StatusOK {
		t.Fatalf("me with session: %d", res.StatusCode)
	}
	if res := post(t, srv.URL+"/api/v1/auth/logout", "", nil, cookies[0]); res.StatusCode != http.StatusNoContent {
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+"/api/v1/auth/me", cookies[0]); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout: %d", res.StatusCode)
	}
}

func TestLockoutOverHTTP(t *testing.T) {
	srv := testServer(t)
	for range 5 {
		post(t, srv.URL+"/api/v1/auth/login", `{"username":"admin","password":"nope"}`, nil)
	}
	res := post(t, srv.URL+"/api/v1/auth/login", goodLogin, nil)
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
		t.Fatalf("expected lockout, got %d", res.StatusCode)
	}
}

func TestCrossSiteRequestsAreBlocked(t *testing.T) {
	srv := testServer(t)
	res := post(t, srv.URL+"/api/v1/auth/login", goodLogin, map[string]string{"Origin": "https://evil.example"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin login: %d", res.StatusCode)
	}
	res = post(t, srv.URL+"/api/v1/auth/login", goodLogin, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site login: %d", res.StatusCode)
	}
	res = post(t, srv.URL+"/api/v1/auth/login", goodLogin, map[string]string{"Origin": srv.URL})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("same-origin login: %d", res.StatusCode)
	}
}

func TestSecurityHeadersAndSPA(t *testing.T) {
	srv := testServer(t)
	res := get(t, srv.URL+"/devices/123")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("client route: %d", res.StatusCode)
	}
	if res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing headers: %v", res.Header)
	}
	if res := get(t, srv.URL+"/assets/missing.js"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing asset: %d", res.StatusCode)
	}
	if res := get(t, srv.URL+"/api/v1/unknown"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown API route: %d", res.StatusCode)
	}
}

func TestForwardedAddressIsOnlyTrustedFromProxies(t *testing.T) {
	s := &Server{proxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	var seen string
	h := s.realClient(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = clientOf(r).IP }))
	cases := []struct{ remote, header, want string }{
		{"203.0.113.5:1000", "198.51.100.1", "203.0.113.5"},         // not a proxy, so the header is ignored
		{"10.0.0.1:1000", "198.51.100.1", "198.51.100.1"},           // a trusted proxy
		{"10.0.0.1:1000", "6.6.6.6, 198.51.100.1", "198.51.100.1"},  // a client can't forge past the proxy's entry
		{"10.0.0.1:1000", "198.51.100.1, 10.0.0.2", "198.51.100.1"}, // proxies chained
		{"10.0.0.1:1000", "not-an-ip", "10.0.0.1"},
		{"10.0.0.1:1000", "", "10.0.0.1"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = c.remote
		if c.header != "" {
			req.Header.Set("X-Forwarded-For", c.header)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if seen != c.want {
			t.Fatalf("%+v: got %s", c, seen)
		}
	}
}

func TestOversizedAndMalformedBodies(t *testing.T) {
	srv := testServer(t)
	if res := post(t, srv.URL+"/api/v1/auth/login", "not json", nil); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed: %d", res.StatusCode)
	}
	big := `{"username":"` + strings.Repeat("a", maxBodyBytes) + `"}`
	if res := post(t, srv.URL+"/api/v1/auth/login", big, nil); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized: %d", res.StatusCode)
	}
}

package checks

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

func TestHTTPCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/broken":
			w.WriteHeader(http.StatusInternalServerError)
		case "/moved":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL + "/"}); !r.OK {
		t.Fatalf("healthy: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL + "/broken"}); r.OK || r.Detail != "Status 500" {
		t.Fatalf("broken: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL + "/moved"}); !r.OK || r.Detail != "Status 302" {
		t.Fatalf("redirect shouldn't be followed: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL + "/", Expect: "204"}); r.OK {
		t.Fatalf("expected status: %+v", r)
	}
}

func TestTCPAndTLSChecks(t *testing.T) {
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if r := Run(ctx, Check{Kind: "tcp", Target: addr}); !r.OK {
		t.Fatalf("open port: %+v", r)
	}
	listener.Close()
	if r := Run(ctx, Check{Kind: "tcp", Target: addr}); r.OK {
		t.Fatalf("closed port: %+v", r)
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	r := Run(ctx, Check{Kind: "tls", Target: strings.TrimPrefix(srv.URL, "https://")})
	if r.OK || !strings.Contains(r.Detail, "self-signed") {
		t.Fatalf("untrusted certificate: %+v", r)
	}
}

func TestDNSCheck(t *testing.T) {
	ctx := context.Background()
	if r := Run(ctx, Check{Kind: "dns", Target: "localhost"}); !r.OK {
		t.Fatalf("localhost: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "dns", Target: "localhost", Expect: "192.0.2.1"}); r.OK {
		t.Fatalf("expected address: %+v", r)
	}
}

func TestScheduledChecksRunAndStoreResults(t *testing.T) {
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
	defer pool.Close()
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	var user auth.User
	if err := pool.QueryRow(ctx, `SELECT id::text, tenant_id::text, username FROM users`).Scan(&user.ID, &user.TenantID, &user.Username); err != nil {
		t.Fatal(err)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM service_checks`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	svc := NewService(pool)
	if err := svc.Create(ctx, user, "", Check{Name: "Web", Kind: "http", Target: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Create(ctx, user, "", Check{Name: "bad", Kind: "smtp", Target: "x"}); err == nil {
		t.Fatal("invalid check saved")
	}
	if err := svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(ctx, user.TenantID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v %v", list, err)
	}
	if list[0].Status != "failed" || list[0].Detail != "Status 404" || list[0].LatencyMs == nil || list[0].LastRunAt == nil {
		t.Fatalf("result %+v", list[0])
	}
	// It isn't due again until its interval has passed.
	first := *list[0].LastRunAt
	if err := svc.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	list, err = svc.List(ctx, user.TenantID)
	if err != nil || !list[0].LastRunAt.Equal(first) {
		t.Fatalf("ran again too soon: %+v %v", list, err)
	}
	if err := svc.Delete(ctx, user, "", list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, user, "", list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestValidate(t *testing.T) {
	bad := []Check{
		{Name: "", Kind: "tcp", Target: "a:1"},
		{Name: "n", Kind: "http", Target: "ftp://x"},
		{Name: "n", Kind: "http", Target: "file:///etc/passwd"},
		{Name: "n", Kind: "tcp", Target: "no-port"},
		{Name: "n", Kind: "dns", Target: "a b"},
		{Name: "n", Kind: "smtp", Target: "x"},
		{Name: "n", Kind: "tcp", Target: "a:1", IntervalS: 1},
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestHTTPCheckLooksForTextAndAcceptsAPrivateCertificate(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<h1>Sign In</h1>")) }))
	defer srv.Close()
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL}); r.OK || !strings.Contains(r.Detail, "self-signed") {
		t.Fatalf("a private certificate must be chosen: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL, Insecure: true, Contains: "sign in"}); !r.OK || !strings.HasPrefix(r.Detail, "Status 200, certificate valid for ") || r.CertExpires == nil {
		t.Fatalf("text there: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "http", Target: srv.URL, Insecure: true, Contains: "Welcome"}); r.OK || !strings.Contains(r.Detail, `doesn't contain "Welcome"`) {
		t.Fatalf("text missing: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "tls", Target: strings.TrimPrefix(srv.URL, "https://"), Insecure: true, CertDays: 5}); !r.OK {
		t.Fatalf("private certificate accepted for its dates: %+v", r)
	}
	for _, c := range []Check{
		{Name: "a", Kind: "http", Target: "https://example.com", IntervalS: 30, TimeoutS: 30},
		{Name: "a", Kind: "http", Target: "https://example.com", FailAfter: 11},
		{Name: "a", Kind: "ping", Target: "not a host"},
	} {
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	ok := Check{Name: "a", Kind: "ping", Target: "192.0.2.1", Contains: "x", Insecure: true}
	if err := ok.Validate(); err != nil || ok.Contains != "" || ok.Insecure || ok.FailAfter != 1 || ok.TimeoutS != 10 || ok.CertDays != 21 {
		t.Errorf("ping: %+v %v", ok, err)
	}
}

// One failed run isn't an outage when the check is told to wait for three.
func TestChecksWaitForRepeatedFailuresAndKeepHistory(t *testing.T) {
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	ctx := context.Background()
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	var user auth.User
	if err := pool.QueryRow(ctx, `SELECT id::text, tenant_id::text, username FROM users`).Scan(&user.ID, &user.TenantID, &user.Username); err != nil {
		t.Fatal(err)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, `DELETE FROM service_checks`); return err }); err != nil {
		t.Fatal(err)
	}
	// Other packages' tests share this database, and a check left failing would raise their alerts.
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, `DELETE FROM service_checks`); return err })
	})
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	svc := NewService(pool)
	if err := svc.Create(ctx, user, "", Check{Name: "Web", Kind: "http", Target: srv.URL, FailAfter: 3}); err != nil {
		t.Fatal(err)
	}
	run := func() Check {
		t.Helper()
		if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE service_checks SET next_run_at = now()`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := svc.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
		list, err := svc.List(ctx, user.TenantID)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0]
	}
	if c := run(); c.Status != "ok" || c.Fails != 0 || c.StatusSince == nil {
		t.Fatalf("healthy: %+v", c)
	}
	status = http.StatusBadGateway
	if c := run(); c.Status != "ok" || c.Fails != 1 || c.Detail != "Status 502" {
		t.Fatalf("one failure: %+v", c)
	}
	run()
	c := run()
	if c.Status != "failed" || c.Fails != 3 || c.Uptime == nil || *c.Uptime != 25 {
		t.Fatalf("three failures: %+v", c)
	}
	h, err := svc.History(ctx, user.TenantID, c.ID)
	if err != nil || len(h.Outages) != 1 || h.Outages[0].Runs != 3 || !h.Outages[0].Ongoing || h.Outages[0].Detail != "Status 502" || *h.Uptime["day"] != 25 || len(h.Times) == 0 {
		t.Fatalf("history: %+v %v", h, err)
	}
	status = http.StatusOK
	if c = run(); c.Status != "ok" || c.Fails != 0 {
		t.Fatalf("recovered: %+v", c)
	}
	if h, err = svc.History(ctx, user.TenantID, c.ID); err != nil || h.Outages[0].Ongoing || h.AverageMs == nil {
		t.Fatalf("after recovery: %+v %v", h, err)
	}
	// Paused: it doesn't run, and isn't shown as failing.
	status = http.StatusBadGateway
	if err := svc.SetEnabled(ctx, user, "", c.ID, false); err != nil {
		t.Fatal(err)
	}
	if c = run(); c.Enabled || c.Status != "unknown" || c.Fails != 0 {
		t.Fatalf("paused: %+v", c)
	}
	if err := svc.RunNow(ctx, user.TenantID, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ran a paused check: %v", err)
	}
	// Changing it keeps its history, and it can be tried without saving.
	c.Name, c.FailAfter = "Website", 1
	if err := svc.Update(ctx, user, "", c.ID, c); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetEnabled(ctx, user, "", c.ID, true); err != nil {
		t.Fatal(err)
	}
	if c = run(); c.Name != "Website" || c.Status != "failed" {
		t.Fatalf("updated: %+v", c)
	}
	// One entry for each thing: the same address twice, or a certificate a website check covers.
	if err := svc.Create(ctx, user, "", Check{Name: "Again", Kind: "http", Target: srv.URL + "/"}); err == nil || !strings.Contains(err.Error(), `"Website" already watches this address`) {
		t.Fatalf("same address twice: %v", err)
	}
	if err := svc.Create(ctx, user, "", Check{Name: "Shop", Kind: "http", Target: "https://shop.example.com/cart"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Create(ctx, user, "", Check{Name: "Shop certificate", Kind: "tls", Target: "shop.example.com:443"}); err == nil || !strings.Contains(err.Error(), "already watches this certificate") {
		t.Fatalf("certificate of a site already checked: %v", err)
	}
	if err := svc.Create(ctx, user, "", Check{Name: "Mail certificate", Kind: "tls", Target: "mail.example.com:993"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Create(ctx, user, "", Check{Name: "Mail site", Kind: "http", Target: "https://mail.example.com:993/"}); err == nil || !strings.Contains(err.Error(), `Delete the certificate check "Mail certificate" first`) {
		t.Fatalf("website over a certificate check: %v", err)
	}
	if err := svc.Update(ctx, user, "", c.ID, c); err != nil {
		t.Fatalf("saving a check as it is mustn't count as its own duplicate: %v", err)
	}
	if r, err := svc.Test(ctx, user, Check{Kind: "http", Target: srv.URL}); err != nil || r.OK || r.Detail != "Status 502" {
		t.Fatalf("test: %+v %v", r, err)
	}
	if err := svc.Update(ctx, user, "", "00000000-0000-0000-0000-000000000000", c); !errors.Is(err, ErrNotFound) {
		t.Fatalf("updated nothing: %v", err)
	}
}

// One website check says how the site answered, where the time went, and all about its certificate.
func TestWebsiteCheckInDepth(t *testing.T) {
	ctx := context.Background()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Server", "test/1")
		_, _ = w.Write([]byte("Welcome. No errors here."))
	})
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusMovedPermanently) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) { time.Sleep(120 * time.Millisecond) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	base := Check{Kind: "http", Target: srv.URL, Insecure: true, CertDays: 5}
	r := Run(ctx, base)
	if !r.OK || r.Web == nil || r.Web.Status != 200 || r.Web.Server != "test/1" || r.Web.Address != "127.0.0.1" || r.Web.Protocol == "" || r.Web.TLSMs <= 0 {
		t.Fatalf("what answered: %+v %+v", r, r.Web)
	}
	cert := r.Web.Cert
	if cert == nil || cert.Fingerprint == "" || cert.Trusted || !cert.NameMatches || cert.TLS != "TLS 1.3" || cert.Key == "" || len(cert.Names) == 0 || len(cert.Problems) == 0 {
		t.Fatalf("certificate: %+v", cert)
	}
	// Without the choice to accept it, the private certificate fails the check, and says why.
	strict := base
	strict.Insecure = false
	if r := Run(ctx, strict); r.OK || !strings.Contains(r.Detail, "self-signed") || r.Web.Cert == nil {
		t.Fatalf("strict: %+v", r)
	}
	with := func(change func(*Check)) Result { c := base; change(&c); return Run(ctx, c) }
	if r := with(func(c *Check) { c.Target += "/old" }); !r.OK || !strings.HasPrefix(r.Detail, "Status 301") {
		t.Fatalf("a redirect is an answer: %+v", r)
	}
	if r := with(func(c *Check) { c.Target += "/old"; c.Expect = "200" }); r.OK || !strings.Contains(r.Detail, "doesn't follow") {
		t.Fatalf("redirect when 200 is wanted: %+v", r)
	}
	if r := with(func(c *Check) { c.Target += "/old"; c.Expect = "200"; c.FollowRedirects = true }); !r.OK || !strings.HasPrefix(r.Detail, "Status 200 after 1 redirect") || r.Web.FinalURL != srv.URL+"/" {
		t.Fatalf("followed: %+v %+v", r, r.Web)
	}
	if r := with(func(c *Check) { c.Target += "/loop"; c.FollowRedirects = true }); r.OK || !strings.Contains(r.Detail, "Redirects more than") {
		t.Fatalf("loop: %+v", r)
	}
	if r := with(func(c *Check) { c.NotContains = "ERRORS" }); r.OK || !strings.Contains(r.Detail, `contains "ERRORS"`) {
		t.Fatalf("unwanted text: %+v", r)
	}
	if r := with(func(c *Check) { c.Target += "/slow"; c.SlowMs = 50 }); r.OK || !strings.Contains(r.Detail, "slower than the limit of 50 ms") {
		t.Fatalf("slow: %+v", r)
	}
	if r := with(func(c *Check) { c.Expect = "2xx, 404" }); !r.OK {
		t.Fatalf("status list: %+v", r)
	}
	if r := with(func(c *Check) { c.Expect = "301;404" }); r.OK {
		t.Fatalf("status not in the list: %+v", r)
	}
	// The dates are never forgiven: this certificate has fewer days left than the alert asks for.
	if r := with(func(c *Check) { c.CertDays = 30000 }); r.OK || !strings.Contains(r.Detail, "expires in") {
		t.Fatalf("ends too soon: %+v", r)
	}
	if r := Run(ctx, Check{Kind: "tls", Target: strings.TrimPrefix(srv.URL, "https://"), Insecure: true, CertDays: 5}); !r.OK || r.Web == nil || r.Web.Cert == nil || r.CertExpires == nil {
		t.Fatalf("certificate check: %+v", r)
	}
	if !statusAccepted("", 302) || statusAccepted("", 404) || !statusAccepted("3xx", 302) || !validStatuses("200, 3xx") || validStatuses("ok") || validStatuses("700") {
		t.Fatal("statuses")
	}
	same := func(a, b Check) bool { return sameTarget(a) == sameTarget(b) }
	if !same(Check{Kind: "http", Target: "https://Example.com/"}, Check{Kind: "http", Target: "https://example.com"}) || same(Check{Kind: "http", Target: "https://example.com/a"}, Check{Kind: "http", Target: "https://example.com/b"}) {
		t.Fatal("same address")
	}
	if hostPort(Check{Kind: "http", Target: "https://Example.com/x"}) != "example.com:443" || hostPort(Check{Kind: "tls", Target: "example.com:443"}) != "example.com:443" || hostPort(Check{Kind: "http", Target: "http://example.com"}) != "" {
		t.Fatal("host and port")
	}
}

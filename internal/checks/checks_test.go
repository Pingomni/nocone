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
	if r.OK || !strings.Contains(r.Detail, "trusted") {
		t.Fatalf("untrusted certificate: %+v", r)
	}
	now := time.Now()
	if r := certResult(now.AddDate(0, 0, 10), now); r.OK || !strings.Contains(r.Detail, "expires in") {
		t.Fatalf("soon: %+v", r)
	}
	if r := certResult(now.AddDate(0, 0, 90), now); !r.OK {
		t.Fatalf("fine: %+v", r)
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
	if err := svc.Create(ctx, user, "", Check{Name: "bad", Kind: "ping", Target: "x"}); err == nil {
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
		{Name: "n", Kind: "ping", Target: "x"},
		{Name: "n", Kind: "tcp", Target: "a:1", IntervalS: 1},
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

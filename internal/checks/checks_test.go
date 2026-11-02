package checks

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

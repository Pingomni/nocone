package checks

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Pingomni/nocone/internal/netguard"
)

// Service checks run on this server, so they can't be pointed at its own services.
func TestChecksCantReachThisServer(t *testing.T) {
	defer netguard.SetAllowLoopback(false)()
	for _, c := range []Check{
		{Name: "vm", Kind: "http", Target: "http://127.0.0.1:8429/api/v1/admin/tsdb/delete_series"},
		{Name: "meta", Kind: "http", Target: "http://169.254.169.254/latest/meta-data/"},
		{Name: "pg", Kind: "tcp", Target: "127.0.0.1:5432"},
		{Name: "local", Kind: "tls", Target: "localhost:443"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s was accepted", c.Target)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	if r := Run(context.Background(), Check{Kind: "http", Target: srv.URL}); r.OK {
		t.Fatal("an http check reached a loopback server")
	}
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	if r := Run(context.Background(), Check{Kind: "tcp", Target: "127.0.0.1:" + port}); r.OK {
		t.Fatal("a tcp check reached a loopback port")
	}
}

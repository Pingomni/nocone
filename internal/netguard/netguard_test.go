package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestCheck(t *testing.T) {
	defer SetAllowLoopback(false)()
	for _, blocked := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1", "169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1"} {
		if Check(netip.MustParseAddr(blocked)) == nil {
			t.Errorf("%s was allowed", blocked)
		}
	}
	for _, allowed := range []string{"192.0.2.1", "2001:db8::1", "10.1.2.3", "100.64.0.1"} {
		if err := Check(netip.MustParseAddr(allowed)); err != nil {
			t.Errorf("%s: %v", allowed, err)
		}
	}
	t.Setenv("NOCONE_OUTBOUND_BLOCK_PRIVATE", "true")
	for _, blocked := range []string{"10.1.2.3", "172.16.0.1", "192.168.1.1", "fd00::1", "100.64.0.1"} {
		if Check(netip.MustParseAddr(blocked)) == nil {
			t.Errorf("%s was allowed on a hosted installation", blocked)
		}
	}
	if CheckHost("localhost") == nil || CheckHost("127.0.0.1") == nil || CheckHost("example.com") != nil {
		t.Error("CheckHost")
	}
}

// The check runs when connecting, so it holds for names and redirects, not just typed addresses.
func TestClientRefusesLoopbackAtConnectTime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	restore := SetAllowLoopback(false)
	defer restore()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if res, err := HTTPClient(0, true).Do(req); err == nil {
		res.Body.Close()
		t.Fatal("reached a loopback server")
	}
	if _, err := DialContext(context.Background(), "tcp", srv.Listener.Addr().String()); err == nil {
		t.Fatal("dialled a loopback address")
	}
	SetAllowLoopback(true)
	res, err := HTTPClient(0, true).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
}

func TestTargetFollowsTheTenant(t *testing.T) {
	defer SetAllowLoopback(false)()
	SetInternalLookup(func(_ context.Context, tenant string) (bool, error) { return tenant == "operator", nil })
	defer SetInternalLookup(nil)
	if host, err := Target(context.Background(), "127.0.0.1"); err != nil || host != "127.0.0.1" {
		t.Fatalf("no tenant: %q %v", host, err)
	}
	if _, err := Target(ForTenant(context.Background(), "customer"), "127.0.0.1"); err == nil {
		t.Fatal("a customer reached loopback")
	}
	if _, err := Target(ForTenant(context.Background(), "customer"), "localhost"); err == nil {
		t.Fatal("a customer reached loopback by name")
	}
	if _, err := Target(ForTenant(context.Background(), "operator"), "127.0.0.1"); err != nil {
		t.Fatalf("the operator's tenant: %v", err)
	}
	if host, err := Target(ForTenant(context.Background(), "customer"), "192.0.2.1"); err != nil || host != "192.0.2.1" {
		t.Fatalf("public address: %q %v", host, err)
	}
}

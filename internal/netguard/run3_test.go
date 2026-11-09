package netguard

import (
	"net/netip"
	"testing"
)

// IPv6 forms that carry an IPv4 address are judged by that address.
func TestEmbeddedIPv4IsChecked(t *testing.T) {
	defer SetAllowLoopback(false)()
	for _, blocked := range []string{"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::1", "::7f00:1", "64:ff9b:1::1", "2001:0:4136:e378::1"} {
		if Check(netip.MustParseAddr(blocked)) == nil {
			t.Errorf("%s was allowed", blocked)
		}
	}
	if err := Check(netip.MustParseAddr("64:ff9b::c000:201")); err != nil {
		t.Errorf("NAT64 of a public address: %v", err)
	}
	t.Setenv("NOCONE_OUTBOUND_BLOCK_PRIVATE", "true")
	if Check(netip.MustParseAddr("64:ff9b::a00:1")) == nil {
		t.Error("NAT64 of 10.0.0.1 allowed on a hosted installation")
	}
}

// The installation's own services can't be reached, whichever network they're on.
func TestProtectedServices(t *testing.T) {
	defer SetAllowLoopback(true)()
	Protect("http://10.9.8.7:8428", "postgres://nocone@10.9.8.6:5432/nocone?sslmode=disable", "postgres:///nocone?host=/run/postgresql", "10.9.8.5:8888", "")
	defer func() { protectedMu.Lock(); protected = map[netip.Addr]bool{}; protectedMu.Unlock() }()
	for _, blocked := range []string{"10.9.8.7", "10.9.8.6", "10.9.8.5", "::ffff:10.9.8.7"} {
		if Check(netip.MustParseAddr(blocked)) == nil {
			t.Errorf("%s was allowed", blocked)
		}
	}
	if err := Check(netip.MustParseAddr("10.9.8.4")); err != nil {
		t.Errorf("a neighbour: %v", err)
	}
}

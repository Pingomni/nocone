package checks

import (
	"context"
	"strings"
	"testing"

	"github.com/Pingomni/nocone/internal/netguard"
)

// A DNS check is answered by this server's resolver, so an internal answer is reported without
// the addresses, and a literal internal address can't be saved.
func TestDNSCheckHidesInternalAnswers(t *testing.T) {
	defer netguard.SetAllowLoopback(false)()
	r := Run(context.Background(), Check{Kind: "dns", Target: "localhost"})
	if r.OK || strings.Contains(r.Detail, "127.0.0.1") || strings.Contains(r.Detail, "::1") {
		t.Fatalf("result %+v", r)
	}
	for _, internal := range []string{"127.0.0.1", "169.254.169.254", "localhost"} {
		c := Check{Name: "x", Kind: "dns", Target: internal, IntervalS: 60}
		if c.Validate() == nil {
			t.Errorf("saved a DNS check of %s", internal)
		}
	}
}

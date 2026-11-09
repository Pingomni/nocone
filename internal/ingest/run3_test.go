package ingest

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// Filters run on the shared receiver, so a tenant can't make them costly.
func TestSyslogFiltersAreBounded(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	many := SyslogFilter{Action: FilterDrop, TextPattern: strings.Repeat("*a", maxWildcards+1)}
	if err := many.Validate(); err == nil {
		t.Fatal("accepted a pattern full of wildcards")
	}
	err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		for i := range maxFiltersPerTenant {
			if _, err := AddSyslogFilter(ctx, tx, f.user, "", SyslogFilter{Action: FilterDrop, TextPattern: fmt.Sprintf("noise %d", i)}); err != nil {
				return err
			}
		}
		if _, err := AddSyslogFilter(ctx, tx, f.user, "", SyslogFilter{Action: FilterDrop, TextPattern: "one too many"}); err == nil {
			t.Error("accepted a filter past the limit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Only the start of a long message is looked at.
	tail := SyslogFilter{Action: FilterDrop, TextPattern: "needle"}
	if err := tail.Validate(); err != nil {
		t.Fatal(err)
	}
	if tail.Matches("", Message{Text: strings.Repeat("x", matchPrefix) + "needle"}) {
		t.Error("matched past the prefix")
	}
	if !tail.Matches("", Message{Text: "needle" + strings.Repeat("x", 2*matchPrefix)}) {
		t.Error("missed a match at the start")
	}
}

// Carrier-grade NAT space is reused between networks, like RFC 1918.
func TestSharedAddressSpaceIsAmbiguous(t *testing.T) {
	for _, shared := range []string{"100.64.0.1", "100.127.255.254", "10.0.0.1", "fd00::1", "127.0.0.1"} {
		if !sharedBetweenNetworks(netip.MustParseAddr(shared)) {
			t.Errorf("%s is shared", shared)
		}
	}
	for _, public := range []string{"100.128.0.1", "192.0.2.1", "2001:db8::1"} {
		if sharedBetweenNetworks(netip.MustParseAddr(public)) {
			t.Errorf("%s isn't shared", public)
		}
	}
}

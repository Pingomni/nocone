package ingest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

func TestSyslogFilters(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	notice := 5
	inTenant := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := db.InTenant(ctx, f.pool, f.user.TenantID, fn); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []SyslogFilter{{Action: FilterDrop}, {Action: "nonsense", TextPattern: "x"}, {Action: FilterSeverity, TextPattern: "x"}} {
		inTenant(func(tx pgx.Tx) error {
			if _, err := AddSyslogFilter(ctx, tx, f.user, "", bad); err == nil {
				t.Errorf("accepted %+v", bad)
			}
			return nil
		})
	}
	var dropID string
	inTenant(func(tx pgx.Tx) error {
		var err error
		if dropID, err = AddSyslogFilter(ctx, tx, f.user, "", SyslogFilter{Action: FilterDrop, TextPattern: "dhcp lease"}); err != nil {
			return err
		}
		_, err = AddSyslogFilter(ctx, tx, f.user, "", SyslogFilter{Action: FilterSeverity, Severity: &notice, AppPattern: "noisyd"})
		return err
	})

	s := NewSyslog(f.pool, NewResolver(f.pool))
	if err := refreshFilters(ctx, f.pool, &s.filters); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.accept(ctx, "127.0.0.1", []byte("<14>dhcp: DHCP LEASE renewed for 10.0.0.5"), now)
	s.accept(ctx, "127.0.0.1", []byte("<11>Nov  6 10:00:00 r1 noisyd: something failed"), now) // error, made a notice
	s.accept(ctx, "127.0.0.1", []byte("<11>Nov  6 10:00:00 r1 sshd: something failed"), now)   // left alone
	if len(s.queue) != 2 || s.Filtered.Load() != 1 {
		t.Fatalf("queued %d, filtered %d", len(s.queue), s.Filtered.Load())
	}
	first, second := <-s.queue, <-s.queue
	if first.msg.App != "noisyd" || first.msg.Severity != notice || second.msg.Severity != 3 {
		t.Fatalf("severities: %+v %+v", first.msg, second.msg)
	}

	// What each filter caught is added up at the next refresh.
	if err := refreshFilters(ctx, f.pool, &s.filters); err != nil {
		t.Fatal(err)
	}
	inTenant(func(tx pgx.Tx) error {
		list, err := ListSyslogFilters(ctx, tx)
		if err != nil {
			return err
		}
		// Both were made in one transaction, so their order isn't fixed.
		labels := map[string]bool{}
		for _, item := range list {
			labels[item.Label] = true
			if item.Hits != 1 || item.LastHitAt == nil {
				t.Fatalf("%+v", list)
			}
		}
		if len(list) != 2 || !labels["Messages “dhcp lease”"] {
			t.Fatalf("%+v", list)
		}
		return DeleteSyslogFilter(ctx, tx, f.user, "", dropID)
	})
	if err := refreshFilters(ctx, f.pool, &s.filters); err != nil {
		t.Fatal(err)
	}
	s.accept(ctx, "127.0.0.1", []byte("<14>dhcp lease renewed"), now)
	if len(s.queue) != 1 {
		t.Fatal("a deleted filter still drops")
	}
}

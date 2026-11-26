package ingest

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/logstore"
)

// With a log store, every message is kept there, and the database holds only the ones that
// detection and alert rules read. Runs against the real store; set NOCONE_TEST_LOGS_URL.
func TestSyslogWithALogStore(t *testing.T) {
	url := os.Getenv("NOCONE_TEST_LOGS_URL")
	if url == "" {
		t.Skip("NOCONE_TEST_LOGS_URL is not set")
	}
	f := setup(t)
	ctx := context.Background()
	store := logstore.New(url)
	// The tenant is the same from run to run, so each run looks for its own words.
	run := fmt.Sprintf("run%d", time.Now().UnixNano())
	rules := func(ctx context.Context, sql string, args ...any) error {
		return db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql, args...)
			return err
		})
	}
	if err := rules(ctx, `DELETE FROM alert_rules WHERE kind = 'syslog_match'`); err != nil {
		t.Fatal(err)
	}
	if err := rules(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, severity, pattern) VALUES ($1, 'Watched words', 'syslog_match', 'warning', $2)`,
		f.user.TenantID, "WATCHED-"+run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rules(context.Background(), `DELETE FROM alert_rules WHERE kind = 'syslog_match'`) })

	s := NewSyslog(f.pool, NewResolver(f.pool))
	s.UseLogStore(store, regexp.MustCompile(`(?i)topology[ _-]?change`))
	now := time.Now()
	send := func(text string) {
		t.Helper()
		before := len(s.queue)
		s.accept(ctx, "127.0.0.1", []byte("<134>"+text), now)
		if len(s.queue) != before+1 {
			t.Fatalf("%q wasn't accepted", text)
		}
	}
	flush := func() {
		t.Helper()
		var batch []queued
		for len(s.queue) > 0 {
			batch = append(batch, <-s.queue)
		}
		if err := s.write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	send("sshd: ordinary " + run + " one")
	send("sshd: ordinary " + run + " two")
	send("stp: Topology Change on ge-0/0/1 " + run)
	send("mgd: something watched-" + run + " happened")
	flush()

	// The database has the two that something reads, and nothing else.
	inDatabase, err := SearchLogs(ctx, f.pool, f.user.TenantID, LogFilter{Query: run, MaxSeverity: 7, Limit: 100})
	if err != nil || len(inDatabase) != 2 {
		t.Fatalf("database holds %d of this run's messages, want 2: %v", len(inDatabase), err)
	}
	logs := Logs{Pool: f.pool, Store: store}
	page := func(ctx context.Context, tenant string, search LogSearch, want int) []LogEntry {
		t.Helper()
		search.MaxSeverity, search.Limit = 7, 50
		deadline := time.Now().Add(15 * time.Second)
		for {
			items, total, err := logs.Page(ctx, tenant, search)
			if err != nil {
				t.Fatal(err)
			}
			if total == want && len(items) == want {
				return items
			}
			if time.Now().After(deadline) {
				t.Fatalf("search %+v: %d items of %d, want %d", search, len(items), total, want)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	// The store has all four, and they read as the database's would.
	all := page(ctx, f.user.TenantID, LogSearch{Query: run}, 4)
	ids := map[int64]bool{}
	for _, e := range all {
		ids[e.ID] = true
		if e.DeviceID != f.device.ID || e.DeviceName != "127.0.0.1" || e.Severity != 6 || e.Facility != 16 || e.ID <= 0 || e.ID >= 1<<53 {
			t.Fatalf("entry %+v", e)
		}
	}
	if len(ids) != 4 {
		t.Fatalf("entries share an id: %v", ids)
	}
	page(ctx, f.user.TenantID, LogSearch{Query: "ORDINARY " + run}, 2)
	page(ctx, f.user.TenantID, LogSearch{Query: run, DeviceID: f.device.ID}, 4)
	recent, err := logs.Recent(ctx, f.user.TenantID, LogFilter{Query: run, MaxSeverity: 7, Limit: 3})
	if err != nil || len(recent) != 3 {
		t.Fatalf("recent: %d %v", len(recent), err)
	}
	preview, err := logs.Preview(ctx, f.user.TenantID, SyslogFilter{Label: "Ordinary", Action: FilterDrop, TextPattern: "ordinary " + run}, 200)
	if err != nil || preview.Matched != 2 || preview.Checked < 4 {
		t.Fatalf("preview: %+v %v", preview, err)
	}

	// Another tenant finds none of it, nor does someone whose groups hold no device.
	if err := auth.CreateUser(ctx, f.pool, "Beta", "beta-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	var beta string
	if err := f.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Beta'`).Scan(&beta); err != nil {
		t.Fatal(err)
	}
	page(ctx, beta, LogSearch{Query: run}, 0)
	page(db.WithDeviceScope(ctx, []string{"00000000-0000-0000-0000-000000000001"}), f.user.TenantID, LogSearch{Query: run}, 0)

	// A tenant that keeps one day doesn't see what is older, though the store still has it.
	old := []logstore.Entry{{TenantID: f.user.TenantID, DeviceID: f.device.ID, Severity: 6, App: "sshd", Text: "ordinary " + run + " from last week", At: now.AddDate(0, 0, -3)}}
	if err := store.Write(ctx, old); err != nil {
		t.Fatal(err)
	}
	page(ctx, f.user.TenantID, LogSearch{Query: run}, 5)
	if _, err := f.pool.Exec(ctx, `UPDATE tenants SET syslog_retention_days = 1 WHERE id = $1`, f.user.TenantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `UPDATE tenants SET syslog_retention_days = NULL`) })
	page(ctx, f.user.TenantID, LogSearch{Query: run}, 4)

	// Messages of a device that has since been deleted are still there, and say so.
	gone := []logstore.Entry{{TenantID: f.user.TenantID, DeviceID: "11111111-2222-4333-8444-555555555555", Severity: 6, Text: "ordinary " + run + " orphan", At: now}}
	if err := store.Write(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if got := page(ctx, f.user.TenantID, LogSearch{Query: run + " orphan"}, 1); got[0].DeviceName != removedDevice {
		t.Fatalf("orphan: %+v", got[0])
	}

	// While the store can't be reached, messages wait, and detection still gets its own. When it
	// answers again, what waited is stored.
	s.logs = logstore.New("http://127.0.0.1:1")
	send("sshd: ordinary " + run + " during the outage")
	send("stp: topology-change " + run + " during the outage")
	flush()
	if len(s.backlog) != 2 || s.Dropped.Load() != 0 {
		t.Fatalf("waiting %d, dropped %d", len(s.backlog), s.Dropped.Load())
	}
	if inDatabase, err = SearchLogs(ctx, f.pool, f.user.TenantID, LogFilter{Query: run, MaxSeverity: 7, Limit: 100}); err != nil || len(inDatabase) != 3 {
		t.Fatalf("database holds %d during the outage, want 3: %v", len(inDatabase), err)
	}
	s.logs = store
	send("sshd: ordinary " + run + " after the outage")
	flush()
	if len(s.backlog) != 0 {
		t.Fatalf("%d still waiting", len(s.backlog))
	}
	page(ctx, f.user.TenantID, LogSearch{Query: run + " during the outage"}, 2)
	page(ctx, f.user.TenantID, LogSearch{Query: run + " after the outage"}, 1)
}

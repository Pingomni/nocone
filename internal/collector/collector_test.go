package collector_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/api"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/simulator"
	"github.com/Pingomni/nocone/internal/snmp"
)

type capture struct {
	mu      sync.Mutex
	samples []metrics.Sample
}

func (c *capture) Write(_ context.Context, s []metrics.Sample) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.samples = append(c.samples, s...)
	return nil
}

type env struct {
	pool    *pgxpool.Pool
	user    auth.User
	devices *device.Store
	store   *collector.Store
	writer  *capture
	srv     *httptest.Server
	broken  *atomic.Bool
	lib     *profile.Library
	box     *secret.Box
}

func setup(t *testing.T) env {
	t.Helper()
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
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, collectors CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(pool, box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := svc.Login(ctx, "admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	writer := &capture{}
	devices := device.NewStore(pool, box)
	p := poller.New(pool, box, writer, poller.Options{Library: lib})
	store := collector.NewStore(pool, box, p)
	server := api.New(svc, devices, metrics.New(""), alert.NewStore(pool, box, alert.NewSender()), false, nil)
	server.UseCollectors(store)
	broken := &atomic.Bool{}
	handler := server.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			http.Error(w, "link down", http.StatusBadGateway)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return env{pool, user, devices, store, writer, srv, broken, lib, box}
}

func (e env) simDevice(t *testing.T, ctx context.Context, name, site string) (device.Device, *simulator.Device) {
	t.Helper()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: name, Ports: 2, PeakBps: 1e9})
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.devices.Add(ctx, e.user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 5, DisplayName: name, CollectorSite: site, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	return d, sim
}

func TestCollectorPollsAndReports(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, _ := e.simDevice(t, ctx, "remote", "branch")
	local, _ := e.simDevice(t, ctx, "local", "")
	other, _ := e.simDevice(t, ctx, "other-site", "elsewhere")
	token, err := e.store.Create(ctx, e.user, "", "branch-1", "branch")
	if err != nil {
		t.Fatal(err)
	}
	agent, err := collector.NewAgent(e.srv.URL, token, t.TempDir(), e.lib, nil)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := agent.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].ID != remote.ID || targets[0].SNMP.Community != "public" {
		t.Fatalf("claimed %+v; want only this site's device, not %s or %s", targets, local.ID, other.ID)
	}
	again, err := agent.Claim(ctx)
	if err != nil || len(again) != 0 {
		t.Fatalf("claimed twice: %+v %v", again, err)
	}
	c := poller.NewCollector(0, 0, e.lib)
	result := c.Collect(ctx, targets[0])
	if result.Status != "up" {
		t.Fatalf("collect %+v", result)
	}
	who, err := e.store.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := e.store.ApplyResults(ctx, who, []poller.Result{result})
	if err != nil || applied != 1 {
		t.Fatalf("applied %d %v", applied, err)
	}
	got, err := e.devices.Get(ctx, e.user.TenantID, remote.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "up" || got.SysName != "remote" || got.PortsTotal != 2 {
		t.Fatalf("device %+v", got)
	}
	// A collector can't write results for a device at another site.
	forged := result
	forged.DeviceID = other.ID
	forged.At = time.Now()
	if applied, err := e.store.ApplyResults(ctx, who, []poller.Result{forged}); err != nil || applied != 0 {
		t.Fatalf("wrote another site's data: %d %v", applied, err)
	}
	// A deleted collector's token stops working.
	list, err := e.store.List(ctx, e.user.TenantID)
	if err != nil || len(list) != 1 || list[0].Devices != 1 || list[0].LastSeenAt == nil {
		t.Fatalf("list %+v %v", list, err)
	}
	if err := e.store.Delete(ctx, e.user, "", list[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Claim(ctx); err == nil {
		t.Fatal("a deleted collector was still served")
	}
}

func TestOutageIsBufferedAndReplayedInOrder(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, _ := e.simDevice(t, ctx, "remote", "branch")
	token, err := e.store.Create(ctx, e.user, "", "branch-1", "branch")
	if err != nil {
		t.Fatal(err)
	}
	spool := t.TempDir()
	agent, err := collector.NewAgent(e.srv.URL, token, spool, e.lib, nil)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		agent.Run(runCtx)
	}()
	waitFor(t, 15*time.Second, "first report", func() bool {
		d, err := e.devices.Get(ctx, e.user.TenantID, remote.ID)
		return err == nil && d.Status == "up"
	})

	e.broken.Store(true)
	waitFor(t, 30*time.Second, "results buffered to disk during the outage", func() bool { return agent.Spooled() >= 2 })
	before, err := e.devices.Get(ctx, e.user.TenantID, remote.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.writer.mu.Lock()
	samplesBefore := len(e.writer.samples)
	e.writer.mu.Unlock()

	e.broken.Store(false)
	waitFor(t, 30*time.Second, "the spool to drain", func() bool { return agent.Spooled() == 0 })
	waitFor(t, 15*time.Second, "state to move forward", func() bool {
		d, err := e.devices.Get(ctx, e.user.TenantID, remote.ID)
		return err == nil && d.LastPolledAt.After(*before.LastPolledAt)
	})
	e.writer.mu.Lock()
	samplesAfter := len(e.writer.samples)
	e.writer.mu.Unlock()
	if samplesAfter <= samplesBefore {
		t.Fatalf("no samples arrived from the outage: %d then %d", samplesBefore, samplesAfter)
	}
	stop()
	<-done
}

func TestLateResultsDontOverwriteNewerState(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remote, sim := e.simDevice(t, ctx, "remote", "branch")
	token, err := e.store.Create(ctx, e.user, "", "branch-1", "branch")
	if err != nil {
		t.Fatal(err)
	}
	who, err := e.store.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	c := poller.NewCollector(0, 0, nil)
	target := poller.Target{ID: remote.ID, Host: "127.0.0.1", Port: sim.Port(), Interval: 5, SNMP: snmp.Credentials{Version: "2c", Community: "public"}}
	older := c.Collect(ctx, target)
	time.Sleep(10 * time.Millisecond)
	newer := c.Collect(ctx, target)
	if _, err := e.store.ApplyResults(ctx, who, []poller.Result{newer}); err != nil {
		t.Fatal(err)
	}
	e.writer.mu.Lock()
	first := len(e.writer.samples)
	e.writer.mu.Unlock()
	older.Status, older.Reason = "down", "pretend"
	older.Data = nil
	if _, err := e.store.ApplyResults(ctx, who, []poller.Result{older}); err != nil {
		t.Fatal(err)
	}
	got, err := e.devices.Get(ctx, e.user.TenantID, remote.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "up" {
		t.Fatalf("an older result overwrote newer state: %+v", got.Status)
	}
	// The same result delivered twice is harmless.
	if _, err := e.store.ApplyResults(ctx, who, []poller.Result{newer}); err != nil {
		t.Fatal(err)
	}
	e.writer.mu.Lock()
	defer e.writer.mu.Unlock()
	if len(e.writer.samples) < first {
		t.Fatal("samples lost")
	}
}

func TestTwoCollectorsShareASiteAndCoverForEachOther(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, name := range []string{"a", "b", "c", "d"} {
		e.simDevice(t, ctx, name, "branch")
	}
	tokenA, err := e.store.Create(ctx, e.user, "", "one", "branch")
	if err != nil {
		t.Fatal(err)
	}
	tokenB, err := e.store.Create(ctx, e.user, "", "two", "branch")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := e.store.Authenticate(ctx, tokenA)
	b, _ := e.store.Authenticate(ctx, tokenB)
	first, err := e.store.Claim(ctx, a, 2)
	if err != nil || len(first) != 2 {
		t.Fatalf("a claimed %+v %v", first, err)
	}
	second, err := e.store.Claim(ctx, b, 10)
	if err != nil || len(second) != 2 {
		t.Fatalf("b claimed %+v %v", second, err)
	}
	seen := map[string]bool{}
	for _, tt := range append(first, second...) {
		if seen[tt.ID] {
			t.Fatalf("%s handed out twice", tt.ID)
		}
		seen[tt.ID] = true
	}
	// Collector one has died: when its devices come due, the other picks them up.
	if err := db.AsSystem(ctx, e.pool, resetDue(ctx, first[0].ID, first[1].ID)); err != nil {
		t.Fatal(err)
	}
	took, err := e.store.Claim(ctx, b, 10)
	if err != nil || len(took) != 2 {
		t.Fatalf("takeover %+v %v", took, err)
	}
}

func resetDue(ctx context.Context, ids ...string) func(pgx.Tx) error {
	return func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET next_poll_at = now() - interval '1 second' WHERE id = ANY($1::uuid[])`, ids)
		return err
	}
}

func waitFor(t *testing.T, limit time.Duration, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestSilentCollectorRaisesAnAlert(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	// Other packages share this database, so start from the rules a new tenant gets.
	if _, err := e.pool.Exec(ctx, `TRUNCATE alert_rules CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := db.AsSystem(ctx, e.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tenants SET alert_rules_seeded = false`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	engine := alert.NewEngine(e.pool)
	if _, err := e.store.Create(ctx, e.user, "", "branch-1", "branch"); err != nil {
		t.Fatal(err)
	}
	alerts := alert.NewStore(e.pool, e.box, alert.NewSender())
	now := time.Now()
	if err := engine.Evaluate(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, later := range []time.Duration{2 * time.Minute, 6 * time.Minute} {
		if err := engine.Evaluate(ctx, now.Add(later)); err != nil {
			t.Fatal(err)
		}
	}
	list, err := alerts.Firing(ctx, e.user.TenantID, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range list {
		if a.RuleName == "Collector offline" && a.State == "firing" && a.DeviceName == "Collector" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no alert for a silent collector: %+v", list)
	}
}

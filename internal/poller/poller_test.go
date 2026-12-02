package poller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/simulator"
	"github.com/Pingomni/nocone/internal/snmp"
)

type captureWriter struct {
	mu      sync.Mutex
	samples []metrics.Sample
}

func (c *captureWriter) Write(_ context.Context, s []metrics.Sample) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.samples = append(c.samples, s...)
	return nil
}

func (c *captureWriter) all() []metrics.Sample {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]metrics.Sample(nil), c.samples...)
}

func TestCounterDelta(t *testing.T) {
	cases := []struct {
		name      string
		prev, cur uint64
		bits      int
		rebooted  bool
		want      uint64
		wantOK    bool
	}{
		{"normal growth", 100, 150, 64, false, 50, true},
		{"no change", 100, 100, 64, false, 0, true},
		{"32-bit wrap", 4294967290, 10, 32, false, 16, true},
		{"64-bit drop is a reset", 500, 10, 64, false, 0, false},
		{"reboot gives no rate", 4294967290, 10, 32, true, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := CounterDelta(c.prev, c.cur, c.bits, c.rebooted)
			if got != c.want || ok != c.wantOK {
				t.Fatalf("got %d, %v", got, ok)
			}
		})
	}
}

func setup(t *testing.T) (*pgxpool.Pool, *device.Store, *secret.Box, auth.User) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, custom_oids CASCADE`); err != nil {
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
	return pool, device.NewStore(pool, box), box, user
}

func TestPollFromSimulatorToDatabase(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: "sim-1", Location: "Lab", Ports: 4, DownPorts: []int{4}, PeakBps: 8e9})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	writer := &captureWriter{}
	p := New(pool, box, writer, Options{Timeout: 500 * time.Millisecond, Retries: 1})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}

	got, err := store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "up" || got.SysName != "sim-1" || got.SysLocation != "Lab" || got.PortsTotal != 4 || got.PortsUp != 3 || got.PortsDown != 1 {
		t.Fatalf("device %+v", got)
	}
	if got.CPUPercent == nil {
		t.Fatal("CPU not collected")
	}
	ports, err := store.Ports(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	first := ports[0]
	if first.Name != "Ethernet1" || first.Alias == "" || first.SpeedBps != 10_000_000_000 {
		t.Fatalf("port %+v", first)
	}
	// Port 1 carries half of PeakBps scaled by a 0.2 to 1.0 daily curve.
	if first.InBps < 0.2*4e9*0.9 || first.InBps > 4e9*1.1 {
		t.Fatalf("implausible inbound rate %v", first.InBps)
	}
	if first.OutBps >= first.InBps {
		t.Fatalf("outbound %v should be below inbound %v", first.OutBps, first.InBps)
	}
	if ports[3].OperUp || ports[3].InBps != 0 {
		t.Fatalf("down port %+v", ports[3])
	}
	names := map[string]int{}
	for _, s := range writer.samples {
		names[s.Name]++
	}
	if names["nocone_port_in_octets_total"] != 8 || names["nocone_device_up"] != 2 {
		t.Fatalf("samples %v", names)
	}

	// Going offline is recorded once, and recovery is recorded too.
	sim.SetReachable(false)
	for range 2 {
		if err := p.Poll(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	got, err = store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Localhost still answers probes, so this is "SNMP stopped", not "device down".
	if got.Status != "snmp_down" || got.StatusReason == "" {
		t.Fatalf("offline device %+v", got)
	}
	if strings.Contains(got.StatusReason, "127.0.0.1") || strings.Contains(got.StatusReason, "socket") {
		t.Fatalf("raw network error shown to users: %q", got.StatusReason)
	}
	// Not polled in full, but still answering: availability counts it as reachable.
	var lastUp, lastReachable *float64
	for _, s := range writer.all() {
		v := s.Value
		switch s.Name {
		case "nocone_device_up":
			lastUp = &v
		case "nocone_device_reachable":
			lastReachable = &v
		}
	}
	if lastUp == nil || *lastUp != 0 || lastReachable == nil || *lastReachable != 1 {
		t.Fatalf("SNMP down: up %v, reachable %v", lastUp, lastReachable)
	}
	overview, err := store.GetOverview(ctx, user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	if overview.InBps != 0 || overview.OutBps != 0 || overview.PortsTotal != 0 || len(overview.BusiestPorts) != 0 {
		t.Fatalf("a down device still counts as live: %+v", overview)
	}
	if len(overview.Devices) != 1 || overview.Devices[0].Status == "up" || overview.Devices[0].InBps != 0 || overview.Devices[0].OutBps != 0 {
		t.Fatalf("the live panel shows a down device moving traffic: %+v", overview.Devices)
	}
	sim.SetReachable(true)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(ctx, user.TenantID, d.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 || events[0].Message != "Device is back up" || events[1].Message != "SNMP stopped responding" ||
		events[2].Message != "Device answered its first poll: 4 ports found" || !strings.HasPrefix(events[3].Message, "Device added to monitoring by ") {
		t.Fatalf("events %+v", events)
	}
}

func TestPortKeepsIdentityWhenRenumbered(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: "s", Ports: 3, PeakBps: 1e9})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{Timeout: 500 * time.Millisecond})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	before, err := store.Ports(ctx, user.TenantID, d.ID)
	if err != nil || len(before) != 3 {
		t.Fatalf("ports %+v %v", before, err)
	}
	time.Sleep(1100 * time.Millisecond)
	sim.Renumber(100)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	after, err := store.Ports(ctx, user.TenantID, d.ID)
	if err != nil || len(after) != 3 {
		t.Fatalf("ports after %+v %v", after, err)
	}
	ids := map[string]string{}
	for _, port := range before {
		ids[port.Name] = port.ID
	}
	for _, port := range after {
		if ids[port.Name] != port.ID {
			t.Fatalf("%s changed identity", port.Name)
		}
		if port.IfIndex < 100 {
			t.Fatalf("%s kept old index %d", port.Name, port.IfIndex)
		}
	}
	if after[0].InBps <= 0 {
		t.Fatalf("rate lost across renumbering: %+v", after[0])
	}
}

func pollOnce(t *testing.T, cfg simulator.Config, creds snmp.Credentials) (device.Device, []device.Port, *Poller, string) {
	t.Helper()
	pool, store, box, user := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sim, err := simulator.Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: creds})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{Timeout: 300 * time.Millisecond, Retries: 1})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := store.Ports(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got, ports, p, d.ID
}

func TestSNMPv1Device(t *testing.T) {
	got, ports, _, _ := pollOnce(t, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: "old", Ports: 2}, snmp.Credentials{Version: "1", Community: "public"})
	if got.Status != "up" || len(ports) != 2 {
		t.Fatalf("v1 poll: %+v %+v", got, ports)
	}
}

func TestPoorAgentsAreLearned(t *testing.T) {
	// This agent stays silent on bulk requests above 10, so the walk must shrink them.
	got, ports, p, id := pollOnce(t, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: "small", Ports: 3, BulkLimit: 10}, snmp.Credentials{Version: "2c", Community: "public"})
	if got.Status != "up" || len(ports) != 3 {
		t.Fatalf("limited agent: %+v", got)
	}
	if tune := p.collector.tuning[id]; tune.maxRepetitions > 10 || tune.noBulk {
		t.Fatalf("tuning not learned: %+v", tune)
	}
	// This one ignores bulk completely, so it falls back to single-step walks.
	got, ports, p, id = pollOnce(t, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Name: "nobulk", Ports: 2, BulkLimit: -1}, snmp.Credentials{Version: "2c", Community: "public"})
	if got.Status != "up" || len(ports) != 2 {
		t.Fatalf("no-bulk agent: %+v", got)
	}
	if !p.collector.tuning[id].noBulk {
		t.Fatalf("expected no bulk: %+v", p.collector.tuning[id])
	}
}

func TestProbeTellsAliveFromDead(t *testing.T) {
	up, _ := Probe(context.Background(), "127.0.0.1") // alive: pings, or refuses TCP
	if !up {
		t.Fatal("localhost should be reachable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if up, _ := Probe(ctx, "192.0.2.1"); up { // TEST-NET-1, reserved and unrouted
		t.Fatal("TEST-NET address reported reachable")
	}
}

func TestClaimDueDoesNotRepeatAndRespectsTenantScope(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.50", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	jobs, err := p.claimDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != d.ID {
		t.Fatalf("first claim %+v", jobs)
	}
	if jobs, err = p.claimDue(ctx); err != nil || len(jobs) != 0 {
		t.Fatalf("second claim %+v %v", jobs, err)
	}
	// Outside system scope and without a tenant, row-level security hides everything.
	var n int
	err = db.InTenant(ctx, pool, "", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM devices`).Scan(&n)
	})
	if err != nil || n != 0 {
		t.Fatalf("unscoped query saw %d devices: %v", n, err)
	}
}

func TestMetricsRoundTripThroughVictoriaMetrics(t *testing.T) {
	url := os.Getenv("NOCONE_VM_URL")
	if url == "" {
		t.Fatal("NOCONE_VM_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	ctx := context.Background()
	client := metrics.New(url)
	now := time.Now()
	labels := map[string]string{"test_run": now.Format(time.RFC3339Nano)}
	if err := client.Write(ctx, []metrics.Sample{{Name: "nocone_test_metric", Labels: labels, Value: 42, At: now}}); err != nil {
		t.Fatal(err)
	}
	query := `nocone_test_metric{test_run="` + labels["test_run"] + `"}`
	// A brand-new series takes VictoriaMetrics about 10 seconds to index (measured).
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		res, err := client.QueryRange(ctx, []metrics.NamedQuery{{Name: "x", Query: query}}, now.Add(-time.Minute), now.Add(time.Minute), 15*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range res.Series[0].Values {
			if v != nil && *v == 42 {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatal("written sample never became queryable")
}

func entityMap(t *testing.T, recording string) (device.Device, map[string]entityRow) {
	t.Helper()
	pool, store, box, user := setup(t)
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sim, err := simulator.Start(ctx, simulator.Config{Addr: "127.0.0.1:0", Community: "public", Recording: "../../testdata/snmprec/" + recording})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	writer := &captureWriter{}
	p := New(pool, box, writer, Options{Timeout: 500 * time.Millisecond, Library: lib})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]entityRow{}
	err = db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		list, err := tx.Query(ctx, `SELECT kind, name, value, state, attrs FROM entities WHERE device_id = $1`, d.ID)
		if err != nil {
			return err
		}
		defer list.Close()
		for list.Next() {
			var r entityRow
			if err := list.Scan(&r.Kind, &r.Name, &r.Value, &r.State, &r.Attrs); err != nil {
				return err
			}
			rows[r.Kind+"/"+r.Name] = r
		}
		return list.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return got, rows
}

type entityRow struct {
	Kind, Name, State string
	Value             *float64
	Attrs             map[string]string
}

func wantValue(t *testing.T, rows map[string]entityRow, key string, want float64) {
	t.Helper()
	r, ok := rows[key]
	if !ok {
		t.Fatalf("missing %s in %v", key, rows)
	}
	if r.Value == nil || *r.Value < want-0.001 || *r.Value > want+0.001 {
		t.Fatalf("%s: got %v want %v", key, r.Value, want)
	}
}

func TestMikroTikRecording(t *testing.T) {
	d, rows := entityMap(t, "mikrotik-sample.snmprec")
	if d.ProfileID != "mikrotik" || d.Vendor != "MikroTik" {
		t.Fatalf("identified as %q %q", d.ProfileID, d.Vendor)
	}
	wantValue(t, rows, "sensor/Voltage", 24.1)
	wantValue(t, rows, "sensor/Temperature", 38.5)
	wantValue(t, rows, "processor/Processor 1", 17)
}

func TestCiscoRecording(t *testing.T) {
	d, rows := entityMap(t, "cisco-sample.snmprec")
	if d.ProfileID != "cisco" {
		t.Fatalf("identified as %q", d.ProfileID)
	}
	wantValue(t, rows, "sensor/Inlet", 34)
	wantValue(t, rows, "memory/Processor", 30)
	wantValue(t, rows, "processor/CPU 1", 12)
	if rows["status/PSU 1"].State != "critical" {
		t.Fatalf("PSU state %+v", rows["status/PSU 1"])
	}
	n := rows["neighbour/core-router"]
	if n.Attrs["remote_port"] != "Gi0/1" || n.Attrs["local_port"] != "Gi1/0/1" || n.Attrs["remote_address"] != "192.0.2.9" {
		t.Fatalf("neighbour %+v", n)
	}
}

func TestPollsBuildAPortBaseline(t *testing.T) {
	d, _, p, _ := pollOnce(t, simulator.Config{Name: "base", Ports: 2, PeakBps: 1e9, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		time.Sleep(50 * time.Millisecond)
		if err := p.Poll(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	var samples int
	var mean float64
	err = db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT baseline_samples, baseline_mean FROM ports WHERE if_index = 1 AND device_id = $1`, d.ID).Scan(&samples, &mean)
	})
	if err != nil {
		t.Fatal(err)
	}
	// The first poll has no rate yet, so it adds nothing.
	if samples != 2 || mean <= 0 {
		t.Fatalf("%d samples, mean %f", samples, mean)
	}
	// Polls moments apart count once for the hour of the week, and one slot later counts again.
	hourSamples := func() (int, float64) {
		t.Helper()
		var n int
		var hourMean float64
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT h.samples, h.mean FROM port_baseline_hours h JOIN ports x ON x.id = h.port_id WHERE x.if_index = 1 AND x.device_id = $1`, d.ID).Scan(&n, &hourMean)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n, hourMean
	}
	n, hourMean := hourSamples()
	if n != 1 || hourMean <= 0 {
		t.Fatalf("hour: %d samples, mean %f", n, hourMean)
	}
	err = db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE port_baseline_hours SET updated_at = now() - interval '5 minutes'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n, _ = hourSamples(); n != 2 {
		t.Fatalf("after five minutes: %d samples", n)
	}
	if got := hourOfWeek(time.Date(2026, 11, 2, 9, 30, 0, 0, time.FixedZone("x", 3600))); got != 32 {
		t.Errorf("hour of week: %d", got)
	}
}

func TestSuspendedTenantIsNotPolled(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	if _, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.91", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}}); err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	if _, err := pool.Exec(ctx, `UPDATE tenants SET suspended_at = now() WHERE id = $1`, user.TenantID); err != nil {
		t.Fatal(err)
	}
	jobs, err := p.claimDue(ctx)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("polled a suspended tenant: %d %v", len(jobs), err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET suspended_at = NULL WHERE id = $1`, user.TenantID); err != nil {
		t.Fatal(err)
	}
	if jobs, err = p.claimDue(ctx); err != nil || len(jobs) != 1 {
		t.Fatalf("after resuming: %d %v", len(jobs), err)
	}
}

func TestDeviceChangesAreDescribed(t *testing.T) {
	old := DeviceData{SysName: "core-1", SysDescr: "IOS 15.1", SysLocation: "Rack 1", SysContact: "noc@example.com"}
	if got := deviceChanges(old, old); len(got) != 0 {
		t.Errorf("nothing changed: %v", got)
	}
	// A first answer, or one that left a field out, isn't a change.
	if got := deviceChanges(DeviceData{}, old); len(got) != 0 {
		t.Errorf("first poll: %v", got)
	}
	if got := deviceChanges(old, DeviceData{}); len(got) != 0 {
		t.Errorf("partial answer: %v", got)
	}
	now := old
	now.SysName, now.SysDescr = "core-2", "IOS 15.2"
	got := deviceChanges(old, now)
	if len(got) != 2 || !strings.Contains(got[0], `"core-1" to "core-2"`) || !strings.Contains(got[1], "IOS 15.2") {
		t.Errorf("changes: %v", got)
	}
}

func TestCounterRate(t *testing.T) {
	at := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	raw := 1000.0
	if got := counterRate(nil, nil, 2000, at); got != nil {
		t.Errorf("a first reading has no rate: %v", *got)
	}
	earlier := at.Add(-time.Minute)
	if got := counterRate(&raw, &earlier, 7000, at); got == nil || *got != 100 {
		t.Errorf("rate: %v", got)
	}
	if got := counterRate(&raw, &earlier, 500, at); got != nil {
		t.Errorf("a counter that went backwards has no rate: %v", *got)
	}
	if got := counterRate(&raw, &at, 7000, at); got != nil {
		t.Errorf("no time passed: %v", *got)
	}
}

func TestCountersAreStoredAsRates(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.92", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	spec := profile.Spec{ID: "traffic", Kind: "lb_traffic"}
	start := time.Now().Truncate(time.Second)
	save := func(raw float64, at time.Time) *float64 {
		t.Helper()
		rows := []profile.Entity{{Kind: "lb_traffic", Key: "traffic:web", Name: "web", Value: &raw, Counter: true, Unit: "bit/s", Attrs: map[string]string{}}}
		if _, err := p.storeEntities(ctx, job, spec, rows, at); err != nil {
			t.Fatal(err)
		}
		var stored *float64
		err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT value FROM entities WHERE device_id = $1 AND key = 'traffic:web'`, d.ID).Scan(&stored)
		})
		if err != nil {
			t.Fatal(err)
		}
		if (rows[0].Value == nil) != (stored == nil) {
			t.Fatalf("the graph and the table disagree: %v, %v", rows[0].Value, stored)
		}
		return stored
	}
	if got := save(8000, start); got != nil {
		t.Fatalf("first reading: %v", *got)
	}
	if got := save(68000, start.Add(time.Minute)); got == nil || *got != 1000 {
		t.Fatalf("second reading: %v", got)
	}
	if got := save(100, start.Add(2*time.Minute)); got != nil {
		t.Fatalf("after a restart: %v", *got)
	}
	if got := save(6100, start.Add(3*time.Minute)); got == nil || *got != 100 {
		t.Fatalf("after recovering: %v", got)
	}
}

func TestPortLastChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	if got := portLastChange(0, 1000, now); got != nil {
		t.Errorf("no change since start: %v", got)
	}
	got := portLastChange(90000, 1000, now) // 900 seconds into a 1000-second uptime
	if got == nil || !got.Equal(now.Add(-100*time.Second)) {
		t.Errorf("got %v", got)
	}
	if got := portLastChange(200000, 1000, now); got != nil {
		t.Errorf("a wrapped counter should give nothing: %v", got)
	}
}

func TestMACText(t *testing.T) {
	if got := macText(snmp.Var{Value: []byte{0x0c, 0x97, 0x5f, 0x62, 0xdf, 0x41}}); got != "0c:97:5f:62:df:41" {
		t.Errorf("got %q", got)
	}
	for _, value := range []any{[]byte{}, []byte{1, 2, 3, 4}, uint64(5), nil} {
		if got := macText(snmp.Var{Value: value}); got != "" {
			t.Errorf("%v gave %q", value, got)
		}
	}
}

func TestPollCollectsPortDetails(t *testing.T) {
	d, _, p, _ := pollOnce(t, simulator.Config{Name: "details", Ports: 2, PeakBps: 1e9, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	var mac string
	var mtu int
	var inPps, outPps float64
	var changed *time.Time
	err = db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT mac, mtu, in_pps, out_pps, last_change_at FROM ports WHERE if_index = 1 AND device_id = $1`, d.ID).Scan(&mac, &mtu, &inPps, &outPps, &changed)
	})
	if err != nil {
		t.Fatal(err)
	}
	if mac != "02:00:5e:00:00:01" || mtu != 1500 {
		t.Errorf("mac %q, mtu %d", mac, mtu)
	}
	if inPps <= 0 || outPps <= 0 {
		t.Errorf("packets: %f, %f", inPps, outPps)
	}
	if changed != nil && changed.After(time.Now()) {
		t.Errorf("last change is in the future: %v", changed)
	}
	type row struct {
		descr, duplex                       string
		pvid                                int
		trunk, promiscuous, connector, ipv6 bool
		inDiscards, outDiscards, unknown    int64
	}
	read := func(index int) row {
		t.Helper()
		var r row
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT descr, duplex, pvid, trunk, promiscuous, connector_present, has_ipv6, in_discards, out_discards, in_unknown FROM ports WHERE if_index = $1 AND device_id = $2`, index, d.ID).
				Scan(&r.descr, &r.duplex, &r.pvid, &r.trunk, &r.promiscuous, &r.connector, &r.ipv6, &r.inDiscards, &r.outDiscards, &r.unknown)
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	one, two := read(1), read(2)
	if one.descr != "Ethernet1" || one.duplex != "full" || one.pvid != 10 || one.promiscuous || !one.connector || !one.ipv6 {
		t.Errorf("port 1: %+v", one)
	}
	if one.inDiscards != 7 || one.outDiscards != 9 || one.unknown != 2 {
		t.Errorf("port 1 counters: %+v", one)
	}
	if one.trunk || !two.trunk {
		t.Errorf("port 1 is on one VLAN untagged, and port 2 carries tagged VLANs: %v, %v", one.trunk, two.trunk)
	}
	memberships := func(index int) string {
		t.Helper()
		var out string
		if err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT vlans::text FROM ports WHERE if_index = $1 AND device_id = $2`, index, d.ID).Scan(&out)
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := memberships(1); got != `[{"id": 10, "tagged": false}]` {
		t.Errorf("port 1 VLANs: %s", got)
	}
	if got := memberships(2); got != `[{"id": 10, "tagged": true}, {"id": 20, "tagged": true}]` {
		t.Errorf("port 2 VLANs: %s", got)
	}
	// The detail counters reach the metric store, under the names the graphs ask for.
	writer := p.writer.(*captureWriter)
	names := map[string]bool{}
	for _, sample := range writer.all() {
		names[sample.Name] = true
		if sample.Name == "nocone_port_ethernet_errors_total" && sample.Labels["kind"] != "fcs" {
			t.Errorf("unexpected kind %q", sample.Labels["kind"])
		}
	}
	for _, want := range []string{"nocone_port_in_ucast_total", "nocone_port_in_mcast_total", "nocone_port_out_bcast_total", "nocone_port_in_discards_total", "nocone_port_in_ipv6_octets_total", "nocone_port_out_ipv6_octets_total", "nocone_port_ethernet_errors_total", "nocone_device_uptime_seconds"} {
		if !names[want] {
			t.Errorf("no samples for %s", want)
		}
	}
}

func TestReadPortFromASimulator(t *testing.T) {
	d, ports, p, _ := pollOnce(t, simulator.Config{Name: "live", Ports: 2, PeakBps: 1e9, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	if len(ports) == 0 {
		t.Fatal("no ports")
	}
	first, err := p.ReadPort(ctx, d.ID, ports[0].IfIndex)
	if err != nil {
		t.Fatal(err)
	}
	if !first.AdminUp || !first.OperUp {
		t.Errorf("state: %+v", first)
	}
	time.Sleep(1100 * time.Millisecond)
	second, err := p.ReadPort(ctx, d.ID, ports[0].IfIndex)
	if err != nil {
		t.Fatal(err)
	}
	if second.InOctets <= first.InOctets || second.InPkts <= first.InPkts {
		t.Errorf("counters should grow: %+v then %+v", first, second)
	}
	// A port the device doesn't have gives empty values, not a failure.
	if missing, err := p.ReadPort(ctx, d.ID, 9999); err == nil && (missing.InOctets != 0 || missing.OperUp) {
		t.Errorf("a missing port read as %+v", missing)
	}
}

func TestNetworkStatsAreCollectedAsRates(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sim, err := simulator.Start(ctx, simulator.Config{Name: "netstat", Ports: 1, PeakBps: 1e6, Community: "public", Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{Timeout: time.Second, Retries: 1, Library: lib})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Every table that was asked for is written down with what it gave, a table the device
	// doesn't have included, so a gap can be told from something never asked for.
	var parts map[string]Part
	var tuning Tuning
	err = db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT poll_parts, snmp_tuning FROM devices WHERE id = $1`, d.ID).Scan(&parts, &tuning)
	})
	if err != nil {
		t.Fatal(err)
	}
	var gave, empty int
	for id, part := range parts {
		if part.Kind == "" || part.At == 0 || part.Failure != "" {
			t.Fatalf("part %s: %+v", id, part)
		}
		if part.Rows > 0 {
			gave++
		} else {
			empty++
		}
	}
	if gave == 0 || empty == 0 || tuning.MaxRepetitions == 0 {
		t.Fatalf("%d tables gave rows and %d gave none, tuning %+v: %v", gave, empty, tuning, parts)
	}
	read := func() map[string]*float64 {
		t.Helper()
		out := map[string]*float64{}
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT name, value FROM entities WHERE device_id = $1 AND kind = 'netstat'`, d.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var name string
				var value *float64
				if err := rows.Scan(&name, &value); err != nil {
					return err
				}
				out[name] = value
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := read()
	if len(first) != 11 {
		t.Fatalf("found %d: %v", len(first), first)
	}
	if v := first["TCP connections open"]; v == nil || *v != 12 {
		t.Errorf("a gauge is kept as it is: %v", v)
	}
	if first["IP packets in"] != nil {
		t.Errorf("one reading can't give a rate: %v", *first["IP packets in"])
	}
	// Specs repeat on their own interval, so the next reading is forced for this test.
	err = db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE entities SET counter_raw = counter_raw - 9000, counter_at = counter_at - interval '10 seconds' WHERE device_id = $1 AND name = 'IP packets in'`, d.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	p.forgetSpecs(d.ID)
	time.Sleep(1100 * time.Millisecond)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	if v := read()["IP packets in"]; v == nil || *v < 800 || *v > 1100 {
		t.Errorf("IP packets in: %v", v)
	}
}

// forgetSpecs makes every profile spec due on the next poll.
func (p *Poller) forgetSpecs(deviceID string) {
	p.collector.mu.Lock()
	defer p.collector.mu.Unlock()
	delete(p.collector.lastRun, deviceID)
}

func TestGonePortsKeepTheirIdentity(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.93", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	now := time.Now()
	poll := func(ports ...PortData) {
		t.Helper()
		now = now.Add(time.Minute)
		if err := p.store(ctx, job, DeviceData{SysName: "r", UptimeSec: 1000, Ports: ports}, now, 1); err != nil {
			t.Fatal(err)
		}
	}
	idOf := func(name string) string {
		t.Helper()
		list, err := store.Ports(ctx, user.TenantID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, port := range list {
			if port.Name == name {
				return port.ID
			}
		}
		return ""
	}
	removed := func() map[string]string {
		t.Helper()
		list, err := store.DeletedPorts(ctx, user.TenantID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, port := range list {
			out[port.Name] = port.ID
		}
		return out
	}
	ether := func(index int, name string) PortData {
		return PortData{Index: index, Name: name, Type: 6, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}
	ppp := func(index int, name string) PortData {
		return PortData{Index: index, Name: name, Type: ifTypePPP, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}

	poll(ether(1, "ether1"), ppp(10, "<pppoe-anna>"))
	anna := idOf("<pppoe-anna>")
	if anna == "" || len(removed()) != 0 {
		t.Fatalf("start: %q %v", anna, removed())
	}

	// A session ends, so it moves to the list and keeps its ID.
	poll(ether(1, "ether1"))
	if idOf("<pppoe-anna>") != "" || removed()["<pppoe-anna>"] != anna {
		t.Fatalf("after leaving: %v", removed())
	}

	// It returns on another number, and carries on with its own history.
	poll(ether(1, "ether1"), ppp(22, "<pppoe-anna>"))
	if idOf("<pppoe-anna>") != anna || len(removed()) != 0 {
		t.Fatalf("after returning: %q, want %q, %v", idOf("<pppoe-anna>"), anna, removed())
	}

	// Someone else connects on that number: they get a new history, and Anna's isn't touched.
	poll(ether(1, "ether1"), ppp(22, "<pppoe-bea>"))
	bea := idOf("<pppoe-bea>")
	if bea == "" || bea == anna || removed()["<pppoe-anna>"] != anna {
		t.Fatalf("reused number: bea %q, anna %q, %v", bea, anna, removed())
	}

	// And when they swap, each gets their own back.
	poll(ether(1, "ether1"), ppp(22, "<pppoe-anna>"))
	if idOf("<pppoe-anna>") != anna || removed()["<pppoe-bea>"] != bea {
		t.Fatalf("swap: %q, %v", idOf("<pppoe-anna>"), removed())
	}

	// Renaming a physical port in place is still the same port.
	etherID := idOf("ether1")
	poll(ether(1, "WAN"), ppp(22, "<pppoe-anna>"))
	if idOf("WAN") != etherID || removed()["ether1"] != "" {
		t.Fatalf("rename: %q, want %q, %v", idOf("WAN"), etherID, removed())
	}

	// Two ports swapping numbers stay themselves.
	poll(ether(1, "WAN"), ether(2, "LAN"), ppp(22, "<pppoe-anna>"))
	lan := idOf("LAN")
	poll(ether(2, "WAN"), ether(1, "LAN"), ppp(22, "<pppoe-anna>"))
	if idOf("WAN") != etherID || idOf("LAN") != lan {
		t.Fatalf("swapped numbers: %q %q", idOf("WAN"), idOf("LAN"))
	}
}

func TestSwitchingAnSNMPDeviceToPingOnly(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	writer := &captureWriter{}
	p := New(pool, box, writer, Options{Timeout: 300 * time.Millisecond, Retries: 0})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	now := time.Now()
	port := PortData{Index: 1, Name: "ether1", Type: 6, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	cpu := 50.0
	if err := p.store(ctx, job, DeviceData{SysName: "router-1", UptimeSec: 1000, CPU: &cpu, Ports: []PortData{port}}, now, 1); err != nil {
		t.Fatal(err)
	}
	list, err := store.Ports(ctx, user.TenantID, d.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ports: %v %v", err, list)
	}
	portID := list[0].ID
	if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, state, first_seen, last_seen) VALUES ($1, $2, 'status', 'psu', 'PSU', 'critical', now(), now())`, user.TenantID, d.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A customer's port being down is counted, whatever else is.
	for i, alias := range []string{"Cust: Skrapar [1312]", "Customer - Acme", "Uplink to rack", "custom thing"} {
		customer := PortData{Index: 10 + i, Name: fmt.Sprintf("ge%d", i), Alias: alias, Type: 6, CounterBits: 64, PacketBits: 64, AdminUp: true}
		port2 := []PortData{port, customer}
		if err := p.store(ctx, job, DeviceData{SysName: "router-1", UptimeSec: 1000, Ports: port2}, now.Add(time.Duration(i)*time.Second), 1); err != nil {
			t.Fatal(err)
		}
		overview, err := store.GetOverview(ctx, user.TenantID)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if i >= 2 {
			want = 0
		}
		if overview.CustomerLinksDown != want {
			t.Fatalf("%q: %d customer links down", alias, overview.CustomerLinksDown)
		}
	}
	if err := p.store(ctx, job, DeviceData{SysName: "router-1", UptimeSec: 1000, Ports: []PortData{port}}, now.Add(5*time.Second), 1); err != nil {
		t.Fatal(err)
	}
	version := snmp.Credentials{Version: snmp.VersionNone}
	if _, err := store.Update(ctx, user, "", d.ID, device.DeviceUpdate{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: &version}); err != nil {
		t.Fatal(err)
	}
	// Frozen readings would keep raising alerts, so they go at once.
	var entities int
	if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM entities WHERE device_id = $1`, d.ID).Scan(&entities)
	}); err != nil || entities != 0 {
		t.Fatalf("entities left: %d %v", entities, err)
	}
	got, err := store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SNMPVersion != "none" || got.CPUPercent != nil || got.PortsTotal != 0 {
		t.Fatalf("after switching: %+v", got)
	}
	// A ping poll keeps its name, and records loss.
	loss, low, high, jitter, latency := 20.0, 1.0, 3.0, 0.5, 2.0
	if err := p.store(ctx, job, DeviceData{LatencyMs: &latency, PingLoss: &loss, PingMinMs: &low, PingMaxMs: &high, PingJitterMs: &jitter}, now.Add(time.Minute), 1); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SysName != "router-1" || got.PingLoss == nil || *got.PingLoss != 20 || got.PingLossAvg == nil || *got.PingLossAvg != 20 || got.PingJitterMs == nil {
		t.Fatalf("after a ping: %+v", got)
	}
	// One clean poll eases the running loss rather than wiping it.
	loss = 0
	if err := p.store(ctx, job, DeviceData{LatencyMs: &latency, PingLoss: &loss}, now.Add(2*time.Minute), 1); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *got.PingLoss != 0 || *got.PingLossAvg != 16 {
		t.Fatalf("running loss: %+v %+v", *got.PingLoss, *got.PingLossAvg)
	}
	// An outage counts as all of them lost.
	if err := p.Apply(ctx, job, Result{PingOnly: true, Status: "down", Reason: "x", At: now.Add(3 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *got.PingLoss != 100 || got.Status != "down" || *got.PingLossAvg <= 16 {
		t.Fatalf("outage: %+v", got)
	}
	// Going back to SNMP, the port returns with its ID, and so its graphs.
	version = snmp.Credentials{Version: "2c", Community: "x"}
	if _, err := store.Update(ctx, user, "", d.ID, device.DeviceUpdate{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: &version}); err != nil {
		t.Fatal(err)
	}
	if err := p.store(ctx, job, DeviceData{SysName: "router-1", UptimeSec: 1000, Ports: []PortData{port}}, now.Add(4*time.Minute), 1); err != nil {
		t.Fatal(err)
	}
	list, err = store.Ports(ctx, user.TenantID, d.ID)
	if err != nil || len(list) != 1 || list[0].ID != portID {
		t.Fatalf("port came back as %+v, %v", list, err)
	}
	got, err = store.Get(ctx, user.TenantID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PingLoss != nil || got.PingLossAvg != nil {
		t.Fatalf("still has ping numbers: %+v", got)
	}
}

func TestPingOnlyHosts(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	creds := snmp.Credentials{Version: snmp.VersionNone}
	reachable, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: creds})
	if err != nil {
		t.Fatal(err)
	}
	unreachable, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.94", Port: 161, PollInterval: 60, SNMP: creds})
	if err != nil {
		t.Fatal(err)
	}
	writer := &captureWriter{}
	p := New(pool, box, writer, Options{Timeout: 300 * time.Millisecond, Retries: 0})
	for _, id := range []string{reachable.ID, unreachable.ID} {
		job, err := p.LoadJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Poll(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	up, err := store.Get(ctx, user.TenantID, reachable.ID)
	if err != nil {
		t.Fatal(err)
	}
	if up.Status != "up" || up.LatencyMs == nil || up.SNMPVersion != "none" {
		t.Errorf("reachable: %+v", up)
	}
	// Unless ICMP isn't allowed here at all, a burst to loopback loses nothing.
	if up.PingLoss != nil && *up.PingLoss != 0 {
		t.Errorf("loopback lost pings: %v", *up.PingLoss)
	}
	down, err := store.Get(ctx, user.TenantID, unreachable.ID)
	if err != nil {
		t.Fatal(err)
	}
	if down.Status != "down" {
		t.Errorf("unreachable: %s", down.Status)
	}
	if _, err := Test(ctx, "127.0.0.1", 161, creds); err != nil {
		t.Errorf("test of a reachable host: %v", err)
	}
	if _, err := Test(ctx, "192.0.2.94", 161, creds); err == nil {
		t.Error("test of an unreachable host should fail")
	}
}

func TestARPChangesBecomeEvents(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.95", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	spec := profile.Spec{ID: "arp", Kind: "arp"}
	save := func(mac string) {
		t.Helper()
		rows := []profile.Entity{{Kind: "arp", Key: "arp:10.0.0.5", Name: "10.0.0.5", Attrs: map[string]string{"mac": mac}}}
		if _, err := p.storeEntities(ctx, job, spec, rows, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	events := func() []string {
		t.Helper()
		list, err := store.Events(ctx, user.TenantID, d.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, e := range list {
			if !strings.HasPrefix(e.Message, "Device added to monitoring") {
				out = append(out, e.Message)
			}
		}
		return out
	}
	save("aa:aa:aa:aa:aa:aa")
	save("aa:aa:aa:aa:aa:aa")
	if got := events(); len(got) != 0 {
		t.Fatalf("no change yet: %v", got)
	}
	save("bb:bb:bb:bb:bb:bb")
	if got := events(); len(got) != 1 || got[0] != "MAC changed: 10.0.0.5: aa:aa:aa:aa:aa:aa to bb:bb:bb:bb:bb:bb" {
		t.Fatalf("after a change: %v", got)
	}
	// An entry that lost its address, as incomplete ones do, isn't a change.
	save("")
	if got := events(); len(got) != 1 {
		t.Fatalf("incomplete: %v", got)
	}
}

func TestMembersOf(t *testing.T) {
	got := membersOf([]byte{0x81, 0x40})
	if len(got) != 3 || got[0] != 1 || got[1] != 8 || got[2] != 10 {
		t.Errorf("%v", got)
	}
	if got := membersOf(nil); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

// Junos writes a VLAN's ports as numbers, not as a bit each. Read as bits, "493,4104,4106" names
// ports that don't exist, and the VLAN's real ports are lost.
func TestPortListsWrittenAsNumbers(t *testing.T) {
	text := func(s string) snmp.Var { return snmp.Var{Value: []byte(s)} }
	if !writtenPortLists([]snmp.Var{text("493,4104,4106"), text(""), text("12")}) {
		t.Fatal("a device's written lists weren't recognised")
	}
	// One list of bits among them means the device writes bits.
	if writtenPortLists([]snmp.Var{text("12"), {Value: []byte{0x81, 0x40}}}) {
		t.Fatal("bitmaps were taken for written lists")
	}
	if writtenPortLists([]snmp.Var{text("")}) || writtenPortLists(nil) {
		t.Fatal("empty lists say nothing about the form")
	}
	got := membersWritten([]byte("493, 4104,4106,,x"))
	if len(got) != 3 || got[0] != 493 || got[1] != 4104 || got[2] != 4106 {
		t.Fatalf("members = %v", got)
	}
}

func TestRestartKeepsPortRatesUntilTheNextReading(t *testing.T) {
	d, _, p, _ := pollOnce(t, simulator.Config{Name: "restart", Ports: 2, PeakBps: 1e9, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	read := func() (inBps, inPps float64) {
		t.Helper()
		if err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT in_bps, in_pps FROM ports WHERE if_index = 1 AND device_id = $1`, d.ID).Scan(&inBps, &inPps)
		}); err != nil {
			t.Fatal(err)
		}
		return inBps, inPps
	}
	beforeBps, beforePps := read()
	if beforeBps <= 0 || beforePps <= 0 {
		t.Fatalf("no rates to keep: %f, %f", beforeBps, beforePps)
	}
	// A new poller remembers no counters, as after a restart.
	restarted := New(p.pool, p.box, &captureWriter{}, Options{Timeout: 500 * time.Millisecond, Retries: 1})
	if err := restarted.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	if afterBps, afterPps := read(); afterBps != beforeBps || afterPps != beforePps {
		t.Errorf("rates changed from %f, %f to %f, %f", beforeBps, beforePps, afterBps, afterPps)
	}
}

func TestPollRecordsTimingsAndSkipsDisabledKinds(t *testing.T) {
	d, _, p, _ := pollOnce(t, simulator.Config{Name: "timings", Ports: 2, PeakBps: 1e9, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	var stored map[string]int
	if err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT poll_timings FROM devices WHERE id = $1`, d.ID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["system_and_ports"]; !ok {
		t.Errorf("stored timings: %v", stored)
	}
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	collect := func(id string, disabled []string) Result {
		t.Helper()
		target := Target{ID: id, Host: d.Host, Port: d.Port, Interval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}, DisabledKinds: disabled}
		return NewCollector(500*time.Millisecond, 1, lib).Collect(ctx, target)
	}
	kinds := func(r Result) map[string]bool {
		out := map[string]bool{}
		for _, spec := range r.Specs {
			out[spec.Kind] = true
		}
		return out
	}
	all := collect("everything", nil)
	if !kinds(all)["arp"] || !kinds(all)["sensor"] {
		t.Fatalf("this test needs ARP and sensors from the simulator: %v", kinds(all))
	}
	if len(all.TimingsMs) < 3 {
		t.Errorf("each table should have its own time: %v", all.TimingsMs)
	}
	less := collect("less", []string{"arp"})
	if kinds(less)["arp"] {
		t.Error("collected a disabled kind")
	}
	if !kinds(less)["sensor"] {
		t.Error("everything else should still be collected")
	}
}

func TestSensorEventsAreLoggedAndTheBaselineStays(t *testing.T) {
	d, _, p, _ := pollOnce(t, simulator.Config{Name: "sensors", Ports: 1, PeakBps: 1e6, Community: "public", Addr: "127.0.0.1:0"}, snmp.Credentials{Version: "2c", Community: "public"})
	ctx := context.Background()
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	spec := profile.Spec{ID: "test-sensor", Kind: "sensor"}
	store := func(value float64) {
		t.Helper()
		rows := []profile.Entity{{Kind: "sensor", Key: "test-sensor:a", Name: "Inlet", Unit: "°C", Value: &value}}
		if _, err := p.storeEntities(ctx, job, spec, rows, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (baseline float64, event string, changed bool, logged int) {
		t.Helper()
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT baseline_value, event, event_changed_at IS NOT NULL FROM entities WHERE device_id = $1 AND key = 'test-sensor:a'`, d.ID).Scan(&baseline, &event, &changed); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message LIKE 'Inlet is %'`, d.ID).Scan(&logged)
		})
		if err != nil {
			t.Fatal(err)
		}
		return baseline, event, changed, logged
	}
	store(40) // calculated limits are then a warning at 60 and an alert at 70
	if baseline, event, changed, logged := read(); baseline != 40 || event != "ok" || !changed || logged != 0 {
		t.Fatalf("first reading: %v %s %v %d", baseline, event, changed, logged)
	}
	store(50)
	if baseline, event, _, logged := read(); baseline != 40 || event != "ok" || logged != 0 {
		t.Fatalf("still normal, and the baseline stays: %v %s %d", baseline, event, logged)
	}
	store(61)
	if _, event, _, logged := read(); event != "warning" || logged != 1 {
		t.Fatalf("warning: %s %d", event, logged)
	}
	store(75)
	if _, event, _, logged := read(); event != "alert" || logged != 2 {
		t.Fatalf("alert: %s %d", event, logged)
	}
	store(75)
	if _, _, _, logged := read(); logged != 2 {
		t.Fatalf("no change shouldn't log again: %d", logged)
	}
	store(40)
	if baseline, event, _, logged := read(); baseline != 40 || event != "ok" || logged != 3 {
		t.Fatalf("back to normal: %v %s %d", baseline, event, logged)
	}
}

type countingWalker struct {
	profile.Walker
	walks map[string]int
}

func (w *countingWalker) Walk(oid string) ([]snmp.Var, error) {
	w.walks[oid]++
	return []snmp.Var{{OID: oid + ".1"}}, nil
}

func TestEachTableIsWalkedOncePerPoll(t *testing.T) {
	inner := &countingWalker{walks: map[string]int{}}
	shared := &sharedWalks{Walker: inner, tables: map[string]walkResult{}}
	for range 6 {
		rows, err := shared.Walk("1.2.3")
		if err != nil || len(rows) != 1 {
			t.Fatalf("%v %v", rows, err)
		}
	}
	if _, err := shared.Walk("1.2.4"); err != nil {
		t.Fatal(err)
	}
	if inner.walks["1.2.3"] != 1 || inner.walks["1.2.4"] != 1 {
		t.Errorf("walks: %v", inner.walks)
	}
}

func TestPortsComingAndGoingAreLogged(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.94", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	now := time.Now()
	ether := func(index int, name string) PortData {
		return PortData{Index: index, Name: name, Type: 6, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}
	ppp := func(index int, name string) PortData {
		return PortData{Index: index, Name: name, Type: ifTypePPP, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}
	// Each poll must log exactly these lines and nothing else.
	poll := func(want []string, ports ...PortData) {
		t.Helper()
		before, err := store.Events(ctx, user.TenantID, d.ID, 500)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		if err := p.store(ctx, job, DeviceData{SysName: "r", UptimeSec: 1000, Ports: ports}, now, 1); err != nil {
			t.Fatal(err)
		}
		after, err := store.Events(ctx, user.TenantID, d.ID, 500)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, e := range after[:len(after)-len(before)] {
			got = append(got, e.Message)
		}
		sort.Strings(got)
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Fatalf("logged %q, want %q", got, want)
		}
	}

	added, err := store.Events(ctx, user.TenantID, d.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || !strings.HasPrefix(added[0].Message, "Device added to monitoring by ") {
		t.Fatalf("adding a device logged %v", added)
	}

	poll([]string{"Device answered its first poll: 2 ports found"}, ether(1, "ether1"), ppp(10, "<pppoe-anna>"))
	poll([]string{}, ether(1, "ether1"), ppp(10, "<pppoe-anna>"))
	poll([]string{"Port <pppoe-anna> session reconnected"}, ether(1, "ether1"), ppp(11, "<pppoe-anna>"))
	poll([]string{"Port <pppoe-anna> session ended"}, ether(1, "ether1"))
	poll([]string{"Port <pppoe-anna> session started"}, ether(1, "ether1"), ppp(12, "<pppoe-anna>"))
	poll([]string{"Port ether1 renamed to wan"}, ether(1, "wan"), ppp(12, "<pppoe-anna>"))
	poll([]string{"Port ether2 added"}, ether(1, "wan"), ether(2, "ether2"), ppp(12, "<pppoe-anna>"))
	poll([]string{"Port ether2 removed"}, ether(1, "wan"), ppp(12, "<pppoe-anna>"))

	// A whole device's sessions dropping is one line, not hundreds.
	many := []PortData{ether(1, "wan"), ppp(12, "<pppoe-anna>")}
	for i := range maxPortChanges + 1 {
		many = append(many, ppp(100+i, fmt.Sprintf("<pppoe-u%d>", i)))
	}
	poll([]string{fmt.Sprintf("Port list changed: %d added, 0 removed, 0 other", maxPortChanges+1)}, many...)
}

// Routers report IRB and bridge domain interfaces as Ethernet, or as something else, but they aren't hardware.
func TestRoutedVLANInterfacesAreFoundAndNotPhysical(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.95", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	port := func(index int, name string, kind int) PortData {
		return PortData{Index: index, Name: name, Type: kind, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}
	ports := []PortData{
		port(1, "Te0/0/1", 6), port(2, "BD10", 6), port(3, "BDI20", 6), port(4, "irb", 1), port(5, "irb.3104", 53), port(6, "Vlan200", 6), port(7, "vlan377-ISANET-PPPOE", 135),
		port(8, "xe-5/0/1", 6), port(9, "xe-5/0/1.100", 6), port(10, "lo0", 24), port(11, "bridge1", 6), port(12, "vlanx", 6),
	}
	if err := p.store(ctx, Job{ID: d.ID, TenantID: user.TenantID}, DeviceData{SysName: "r", UptimeSec: 1000, Ports: ports}, time.Now(), 1); err != nil {
		t.Fatal(err)
	}
	names := func(kind string) string {
		t.Helper()
		list, err := store.AllPorts(ctx, user.TenantID, device.PortFilter{Kind: kind, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, item := range list {
			out = append(out, item.Name)
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	if got := names("vlan"); got != "BD10 BDI20 Vlan200 irb irb.3104 vlan377-ISANET-PPPOE" {
		t.Errorf("VLAN interfaces: %s", got)
	}
	if got := names("physical"); got != "Te0/0/1 bridge1 vlanx xe-5/0/1" {
		t.Errorf("physical: %s", got)
	}
	if got := names("virtual"); got != "BD10 BDI20 Vlan200 irb irb.3104 lo0 vlan377-ISANET-PPPOE xe-5/0/1.100" {
		t.Errorf("virtual: %s", got)
	}
	for name, want := range map[string]bool{"BD10": false, "irb.3104": false, "xe-5/0/1.100": false, "Te0/0/1": true} {
		if got := device.IsPhysicalPort(name, 6); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A description starting UPLINK: or EX: says what a port is for, and nothing else does.
func TestUplinkAndExchangeTraffic(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.96", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	port := func(index int, name, alias string, up bool) PortData {
		return PortData{Index: index, Name: name, Alias: alias, Type: 6, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: up}
	}
	job := Job{ID: d.ID, TenantID: user.TenantID}
	if err := p.store(ctx, job, DeviceData{SysName: "r", UptimeSec: 1000, Ports: []PortData{
		port(1, "xe-0/0/1", "UPLINK: Telia 10G", true), port(2, "xe-0/0/1.100", "UPLINK: Telia customer VLAN", true), // The same traffic, so once.
		port(3, "xe-0/0/2", "uplink : HE", false), port(4, "xe-0/0/3", "EX: ANIX", true), port(5, "xe-0/0/4", " ex::RIPE", true),
		port(6, "xe-0/0/5", "Existing management VLAN 10", true), port(7, "xe-0/0/6", "EX customer", true), port(8, "xe-0/0/7", "Uplink to rack 24", true), port(9, "xe-0/0/8", "Cust: UPLINK: nope", true),
	}}, time.Now(), 1); err != nil {
		t.Fatal(err)
	}
	if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ports SET in_bps = if_index * 1000, out_bps = if_index * 100 WHERE device_id = $1`, d.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	o, err := store.GetOverview(ctx, user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	if o.Uplink.Ports != 2 || o.Uplink.Down != 1 || o.Uplink.InBps != 4000 || o.Uplink.OutBps != 400 {
		t.Errorf("uplink: %+v", o.Uplink)
	}
	if o.Exchange.Ports != 2 || o.Exchange.Down != 0 || o.Exchange.InBps != 9000 {
		t.Errorf("exchange: %+v", o.Exchange)
	}
	// A device that isn't answering has no live traffic to count.
	if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET status = 'down' WHERE id = $1`, d.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if o, err = store.GetOverview(ctx, user.TenantID); err != nil || o.Uplink.Ports != 0 {
		t.Errorf("down device: %+v %v", o.Uplink, err)
	}
	if _, _, err := store.RolePorts(ctx, user.TenantID, "nonsense"); err == nil {
		t.Error("an unknown role")
	}
}

func TestCustomOIDsAreReadAndCanBeTried(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sim, err := simulator.Start(ctx, simulator.Config{Name: "custom", Ports: 1, PeakBps: 1e6, Community: "public", Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: sim.Port(), PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "public"}})
	if err != nil {
		t.Fatal(err)
	}
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	writer := &captureWriter{}
	p := New(pool, box, writer, Options{Timeout: time.Second, Retries: 1, Library: lib})

	// Trying it first shows what's there, and says so when nothing is.
	got, err := p.ReadOID(ctx, d.ID, "1.3.6.1.2.1.6.9.0")
	if err != nil || !got.IsNumber || got.Number != 12 {
		t.Fatalf("try: %+v %v", got, err)
	}
	if _, err := p.ReadOID(ctx, d.ID, "1.3.6.1.4.1.99999.1.0"); !errors.Is(err, ErrNoSuchOID) {
		t.Fatalf("missing OID: %v", err)
	}

	// Bad definitions are refused.
	for _, bad := range []device.CustomOID{{Name: "x", OID: "ifInOctets"}, {Name: "", OID: "1.3.6.1.2.1.6.9.0"}, {Name: "x", OID: "1.3"}} {
		if _, err := store.SaveCustomOID(ctx, user, "", bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	conns, err := store.SaveCustomOID(ctx, user, "", device.CustomOID{Name: "Open TCP, doubled", OID: ".1.3.6.1.2.1.6.9.0", Unit: "conns", Scale: 2, DeviceIDs: []string{d.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if conns.OID != "1.3.6.1.2.1.6.9.0" {
		t.Errorf("leading dot kept: %s", conns.OID)
	}
	if _, err := store.SaveCustomOID(ctx, user, "", device.CustomOID{Name: "Nothing there", OID: "1.3.6.1.4.1.99999.1.0", DeviceIDs: []string{d.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveCustomOID(ctx, user, "", device.CustomOID{Name: "Open TCP, doubled", OID: "1.3.6.1.2.1.6.9.0"}); err == nil {
		t.Error("a second one of the same name was accepted")
	}

	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(ctx, job); err != nil {
		t.Fatal(err)
	}
	custom := func() map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT name || ' ' || unit, value FROM entities WHERE device_id = $1 AND kind = 'custom'`, d.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var name string
				var value float64
				if err := rows.Scan(&name, &value); err != nil {
					return err
				}
				out[name] = value
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := custom(); len(got) != 1 || got["Open TCP, doubled conns"] != 24 {
		t.Fatalf("after a poll: %v", got)
	}
	graphed := false
	for _, s := range writer.all() {
		if s.Name == "nocone_entity_value" && s.Value == 24 {
			graphed = true
		}
	}
	if !graphed {
		t.Error("the reading wasn't sent to the metric store")
	}

	// Taking it off the device removes its reading there.
	conns.DeviceIDs = nil
	if _, err := store.SaveCustomOID(ctx, user, "", conns); err != nil {
		t.Fatal(err)
	}
	if got := custom(); len(got) != 0 {
		t.Fatalf("after taking it off: %v", got)
	}
	list, err := store.CustomOIDs(ctx, user.TenantID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := store.DeleteCustomOID(ctx, user, "", conns.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteCustomOID(ctx, user, "", conns.ID); !errors.Is(err, device.ErrOIDNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestReachableCountsAnAnswerToPing(t *testing.T) {
	for status, want := range map[string]float64{"snmp_down": 1, "down": 0, "": 0} {
		if got := reachable(status); got != want {
			t.Errorf("%q: %v", status, got)
		}
	}
}

func TestServiceRestartsAreNoticed(t *testing.T) {
	running := func(since, restarts string) map[string]string {
		return map[string]string{"since": since, "restarts": restarts}
	}
	cases := []struct {
		name     string
		old, now map[string]string
		state    string
		want     bool
	}{
		{"same start", running("100", "0"), running("100", "0"), "ok", false},
		{"started again", running("100", "0"), running("200", "0"), "ok", true},
		{"systemd restarted it", running("100", "1"), running("100", "2"), "ok", true},
		{"now failed is a failure, not a restart", running("100", "0"), running("200", "0"), "critical", false},
		{"starting after being stopped is a start", map[string]string{"since": "100", "stopped": "1"}, running("200", "0"), "ok", false},
		{"no start time known", map[string]string{}, running("200", "0"), "ok", false},
	}
	for _, c := range cases {
		if got := serviceRestarted(c.old, c.now, c.state); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	stopped := profile.Entity{Attrs: map[string]string{"stopped": "1"}}
	if keepService(stopped, false) || !keepService(stopped, true) {
		t.Error("a stopped service is kept only once it's known")
	}
	if !keepService(profile.Entity{Attrs: map[string]string{"stopped": "1", "watched": "1"}}, false) {
		t.Error("a watched service is always kept")
	}
}

func TestServicesAreStoredWithRestartsAndStops(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.77", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{Timeout: time.Second, Retries: 1})
	job, err := p.LoadJob(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	spec := profile.Spec{ID: "linux-services", Kind: "service"}
	svc := func(name, state, text, since string, extra map[string]string) profile.Entity {
		attrs := map[string]string{"since": since, "restarts": "0"}
		for k, v := range extra {
			attrs[k] = v
		}
		return profile.Entity{Kind: "service", Key: "linux-services:" + name, Name: name, State: state, StateText: text, Attrs: attrs}
	}
	read := func() (map[string]string, []string) {
		t.Helper()
		states := map[string]string{}
		var events []string
		err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT name, state_text || CASE WHEN attrs ? 'restarted_at' THEN ' restarted true' ELSE '' END FROM entities WHERE device_id = $1 AND kind = 'service'`, d.ID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var name, state string
				if err := rows.Scan(&name, &state); err != nil {
					rows.Close()
					return err
				}
				states[name] = state
			}
			rows.Close()
			rows, err = tx.Query(ctx, `SELECT message FROM device_events WHERE device_id = $1 AND message ILIKE '%nginx%' ORDER BY id`, d.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var m string
				if err := rows.Scan(&m); err != nil {
					return err
				}
				events = append(events, m)
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return states, events
	}
	at := time.Now()
	// An idle service that was never running isn't kept; one on the watch list is.
	if _, err := p.storeEntities(ctx, job, spec, []profile.Entity{
		svc("nginx", "ok", "Running", "100", nil),
		svc("named", "critical", "Stopped", "", map[string]string{"stopped": "1"}),
		svc("redis-server", "critical", "Not installed", "", map[string]string{"watched": "1"}),
	}, at); err != nil {
		t.Fatal(err)
	}
	states, _ := read()
	if len(states) != 2 || states["nginx"] != "Running" || states["redis-server"] != "Not installed" {
		t.Fatalf("first look: %v", states)
	}
	// nginx starts again: logged, and marked for the restart alert.
	if _, err := p.storeEntities(ctx, job, spec, []profile.Entity{svc("nginx", "ok", "Running", "200", nil)}, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	states, events := read()
	if states["nginx"] != "Running restarted true" || len(events) != 1 || events[0] != "Service nginx restarted" {
		t.Fatalf("after restart: %v %v", states, events)
	}
	// It stops: that's a change of state, and the restart mark is kept until the alert lets it go.
	if _, err := p.storeEntities(ctx, job, spec, []profile.Entity{svc("nginx", "critical", "Stopped", "", map[string]string{"stopped": "1"})}, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	states, events = read()
	if states["nginx"] != "Stopped restarted true" || len(events) != 2 || events[1] != "nginx is now stopped" {
		t.Fatalf("after stop: %v %v", states, events)
	}
}

func TestServerAgentsUseTheHostsUptime(t *testing.T) {
	for oid, want := range map[string]bool{"1.3.6.1.4.1.8072.3.2.10": true, "1.3.6.1.4.1.311.1.1.3.1.2": true, "1.3.6.1.4.1.14988.1": false, "1.3.6.1.4.1.9.1.1": false, "1.3.6.1.4.1.80720.1": false} {
		if got := hostUptimeAgent(oid); got != want {
			t.Errorf("%s: %v", oid, got)
		}
	}
}

func TestMACAddressesMovingPortAreMarked(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.96", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	spec := profile.Spec{ID: "fdb-qbridge", Kind: "fdb"}
	start := time.Now()
	save := func(port string, after time.Duration) map[string]string {
		t.Helper()
		rows := []profile.Entity{{Kind: "fdb", Key: "fdb-qbridge:1.0.17.34.51.68.85", Name: "1.0.17.34.51.68.85", Attrs: map[string]string{"mac": "00:11:22:33:44:55", "port": port}}}
		if _, err := p.storeEntities(ctx, job, spec, rows, start.Add(after)); err != nil {
			t.Fatal(err)
		}
		var attrs map[string]string
		if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT attrs FROM entities WHERE device_id = $1 AND kind = 'fdb'`, d.ID).Scan(&attrs)
		}); err != nil {
			t.Fatal(err)
		}
		return attrs
	}
	if got := save("ether1", 0); got["moved_at"] != "" {
		t.Fatalf("first sight: %v", got)
	}
	if got := save("ether1", 15*time.Minute); got["moved_at"] != "" {
		t.Fatalf("same port: %v", got)
	}
	got := save("ether5", 30*time.Minute)
	if got["moved_from"] != "ether1" || got["moved_at"] != start.Add(30*time.Minute).UTC().Format(time.RFC3339) {
		t.Fatalf("moved: %v", got)
	}
	// Remembered for a while, then forgotten.
	if got := save("ether5", 45*time.Minute); got["moved_from"] != "ether1" {
		t.Fatalf("kept: %v", got)
	}
	if got := save("ether5", 100*time.Minute); got["moved_at"] != "" {
		t.Fatalf("forgotten: %v", got)
	}
}

func TestRouteCountChanges(t *testing.T) {
	start := time.Now()
	attrs := map[string]string{}
	read := func(value float64, after time.Duration) (profile.Entity, string) {
		row := profile.Entity{Kind: "routing", Key: "routes:count", Name: "Routes", Value: &value, Attrs: map[string]string{"role": "count"}}
		message := noteRoutes(attrs, &row, start.Add(after))
		attrs = row.Attrs
		return row, message
	}
	for i := range 5 {
		if row, message := read(900000+float64(i*100), time.Duration(i)*2*time.Minute); message != "" || row.State != "" {
			t.Fatalf("steady: %q %+v", message, row)
		}
	}
	// An upstream lost: the table falls to a fifth.
	row, message := read(180000, 12*time.Minute)
	if !strings.HasPrefix(message, "Routes fell from about 9000") || !strings.HasSuffix(message, " to 180000") || row.State != "critical" || row.StateText != "Down from about "+row.Attrs["was"] {
		t.Fatalf("drop: %q %+v", message, row)
	}
	// Logged once, and marked for a while.
	if row, message := read(180000, 14*time.Minute); message != "" || row.State != "critical" {
		t.Fatalf("after: %q %+v", message, row)
	}
	// Once it has lasted, it's the new usual.
	for i := range 30 {
		row, _ = read(180000, 16*time.Minute+time.Duration(i)*2*time.Minute)
	}
	if row.State != "" {
		t.Fatalf("settled: %+v", row)
	}
	// Small tables move by a few routes all the time.
	attrs = map[string]string{}
	read(11, 0)
	if _, message := read(6, 2*time.Minute); message != "" {
		t.Fatalf("small change: %q", message)
	}

	// A default route only matters on a device that had one.
	def := profile.Entity{Kind: "routing", Key: "routes:default", Name: "Default route", State: "critical", StateText: "Missing", Attrs: map[string]string{"role": "default"}}
	noteRoutes(map[string]string{}, &def, start)
	if def.State != "" {
		t.Fatalf("never had one: %+v", def)
	}
	def = profile.Entity{Kind: "routing", State: "critical", StateText: "Missing", Attrs: map[string]string{"role": "default"}}
	noteRoutes(map[string]string{"had_default": "yes"}, &def, start)
	if def.State != "critical" || def.Attrs["had_default"] != "yes" {
		t.Fatalf("lost it: %+v", def)
	}

	// A peer down to no prefixes is its session's alert, so this stays a warning.
	attrs = map[string]string{}
	p := func(v float64, after time.Duration) profile.Entity {
		row := profile.Entity{Kind: "bgp_prefixes", Name: "10.0.0.2 IPv4 unicast", Value: &v, Attrs: map[string]string{}}
		noteRoutes(attrs, &row, start.Add(after))
		attrs = row.Attrs
		return row
	}
	p(800, 0)
	if row := p(0, 5*time.Minute); row.State != "warning" {
		t.Fatalf("peer down: %+v", row)
	}
}

// A VPN peer that stops being listed is kept and shown as down, then forgotten after two weeks.
func TestVPNPeersAreKeptWhenTheyGoDown(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.97", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	spec := profile.Spec{ID: "cisco-vpn-peers", Kind: "vpn_tunnel"}
	start := time.Now()
	peer := func(address string) profile.Entity {
		v := 100.0
		return profile.Entity{Kind: "vpn_tunnel", Key: "cisco-vpn-peers:" + address, Name: "VPN " + address, Value: &v, Counter: true, Unit: "bps", State: "ok", StateText: "Up",
			Attrs: map[string]string{"role": profile.VPNPeerRole, "remote": address, "tunnels": "2", "up_for_s": "60"}}
	}
	save := func(after time.Duration, addresses ...string) map[string]string {
		t.Helper()
		var rows []profile.Entity
		for _, a := range addresses {
			rows = append(rows, peer(a))
		}
		if _, err := p.storeEntities(ctx, job, spec, rows, start.Add(after)); err != nil {
			t.Fatal(err)
		}
		states := map[string]string{}
		if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			list, err := tx.Query(ctx, `SELECT attrs->>'remote', state_text || '|' || COALESCE(attrs->>'tunnels', '-') || '|' || (attrs ? 'down_since')::text FROM entities WHERE device_id = $1 AND kind = 'vpn_tunnel'`, d.ID)
			if err != nil {
				return err
			}
			defer list.Close()
			for list.Next() {
				var k, v string
				if err := list.Scan(&k, &v); err != nil {
					return err
				}
				states[k] = v
			}
			return list.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return states
	}
	events := func() (n int) {
		t.Helper()
		if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message = 'VPN 203.0.113.5 is now down' AND severity = 'serious'`, d.ID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	save(0, "203.0.113.5", "198.51.100.9")
	got := save(time.Minute, "198.51.100.9")
	if got["203.0.113.5"] != "Down|-|true" || got["198.51.100.9"] != "Up|2|false" || events() != 1 {
		t.Fatalf("after one went away: %v, %d events", got, events())
	}
	// Still down, even with nothing listed at all: said once.
	if got = save(2 * time.Minute); got["203.0.113.5"] != "Down|-|true" || got["198.51.100.9"] != "Down|-|true" || events() != 1 {
		t.Fatalf("all down: %v, %d events", got, events())
	}
	if got = save(3*time.Minute, "203.0.113.5"); got["203.0.113.5"] != "Up|2|false" {
		t.Fatalf("back up: %v", got)
	}
	if got = save(15 * 24 * time.Hour); got["198.51.100.9"] != "" || got["203.0.113.5"] != "Down|-|true" {
		t.Fatalf("a peer down for two weeks is forgotten, one just gone is not: %v", got)
	}
}

// The networks of a tunnel that went down stay listed, so a peer that's down still says what's cut off.
func TestVPNNetworksOutliveTheirTunnel(t *testing.T) {
	pool, store, box, user := setup(t)
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.98", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	spec := profile.Spec{ID: "cisco-vpn-networks", Kind: "vpn_network"}
	row := profile.Entity{Kind: "vpn_network", Key: "cisco-vpn-networks:203.0.113.5|10.1.0.0/16|172.16.5.0/24", Name: "10.1.0.0/16 to 172.16.5.0/24", Attrs: map[string]string{"role": profile.VPNNetworkRole, "peer": "203.0.113.5"}}
	count := func(after time.Duration, rows ...profile.Entity) (n int) {
		t.Helper()
		if _, err := p.storeEntities(ctx, job, spec, rows, time.Now().Add(after)); err != nil {
			t.Fatal(err)
		}
		if err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM entities WHERE device_id = $1 AND kind = 'vpn_network'`, d.ID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(0, row) != 1 || count(time.Hour) != 1 {
		t.Fatal("networks went with their tunnel")
	}
	if count(15 * 24 * time.Hour) != 0 {
		t.Fatal("networks of a tunnel gone for two weeks stayed")
	}
}

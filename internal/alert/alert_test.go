package alert

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

type fixture struct {
	pool    *pgxpool.Pool
	box     *secret.Box
	engine  *Engine
	store   *Store
	devices *device.Store
	user    auth.User
	device  device.Device
}

func setup(t *testing.T) fixture {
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
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, alert_rules, notification_channels, collectors CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET alert_rules_seeded = false`); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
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
	devices := device.NewStore(pool, box)
	d, err := devices.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.10", Port: 161, PollInterval: 60, DisplayName: "Core", SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{pool: pool, box: box, engine: NewEngine(pool), store: NewStore(pool, box, NewSender()), devices: devices, user: user, device: d}
}

func (f fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := f.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.system', 'on', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) evaluate(t *testing.T, at time.Time) {
	t.Helper()
	if err := f.engine.Evaluate(context.Background(), at); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) firing(t *testing.T) []Alert {
	t.Helper()
	alerts, err := f.store.Firing(context.Background(), f.user.TenantID, "")
	if err != nil {
		t.Fatal(err)
	}
	return alerts
}

func TestAlertLifecycle(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.evaluate(t, start)
	rules, err := f.store.Rules(context.Background(), f.user.TenantID)
	if err != nil || len(rules) != 13 { // seven fixed, the limits checker, two for services, loops, DDoS and configuration rules
		t.Fatalf("default rules %+v %v", rules, err)
	}

	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start)
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("fired before the hold time: %+v", got)
	}
	f.evaluate(t, start.Add(30*time.Second))
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("fired early: %+v", got)
	}
	f.evaluate(t, start.Add(61*time.Second))
	got := f.firing(t)
	if len(got) != 1 || got[0].Severity != "critical" || got[0].Message != "Core is down" || got[0].RuleName != "Device down" {
		t.Fatalf("firing %+v", got)
	}
	f.evaluate(t, start.Add(90*time.Second))
	if len(f.firing(t)) != 1 {
		t.Fatal("a second alert opened for the same problem")
	}

	if err := f.store.Acknowledge(context.Background(), f.user, "", got[0].ID); err != nil {
		t.Fatal(err)
	}
	if acked := f.firing(t); acked[0].AckedBy != "admin" || acked[0].AckedAt == nil {
		t.Fatalf("ack %+v", acked[0])
	}
	if err := f.store.Acknowledge(context.Background(), f.user, "", got[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double ack: %v", err)
	}

	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(120*time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatal("alert didn't resolve")
	}
	history, err := f.store.History(context.Background(), f.user.TenantID, "", 10)
	if err != nil || len(history) != 1 || history[0].ResolvedAt == nil {
		t.Fatalf("history %+v %v", history, err)
	}
}

func TestBriefProblemNeverFires(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(10*time.Second))
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(20*time.Second))
	f.evaluate(t, start.Add(70*time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatal("hold time must restart after recovery")
	}
	history, err := f.store.History(context.Background(), f.user.TenantID, "", 10)
	if err != nil || len(history) != 0 {
		t.Fatalf("history %+v %v", history, err)
	}
}

func TestThresholdRulesAndStaleDataAndMaintenance(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.evaluate(t, start) // seeds rules
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.exec(t, `UPDATE devices SET status = 'up', cpu_percent = 95`)
	f.exec(t, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps, admin_up, oper_up, in_bps)
		VALUES ($1, $2, 1, 'Eth1', 'Uplink', 1000, true, true, 900), ($1, $2, 2, 'Eth2', '', 1000, true, false, 0), ($1, $2, 3, 'Eth3', 'Core link', 1000, true, false, 0), ($1, $2, 4, 'Eth4', 'Spare', 1000, false, false, 0)`, f.user.TenantID, f.device.ID)
	f.evaluate(t, start.Add(time.Second))
	got := f.firing(t)
	messages := []string{}
	for _, a := range got {
		messages = append(messages, a.Message)
	}
	joined := strings.Join(messages, " | ")
	if len(got) != 3 || !strings.Contains(joined, "CPU is at 95%") || !strings.Contains(joined, "Eth1 is at 90%") || !strings.Contains(joined, "Eth3 (Core link) is down") {
		t.Fatalf("firing: %s", joined)
	}

	// Ignored ports raise nothing, and what was open for them resolves.
	f.exec(t, `UPDATE ports SET ignored = true`)
	f.evaluate(t, start.Add(1200*time.Millisecond))
	if got := f.firing(t); len(got) != 1 || !strings.Contains(got[0].Message, "CPU") {
		t.Fatalf("expected only CPU with ports ignored: %+v", got)
	}
	f.exec(t, `UPDATE ports SET ignored = false`)
	f.evaluate(t, start.Add(1400*time.Millisecond))
	if got := f.firing(t); len(got) != 3 {
		t.Fatalf("expected the port alerts back: %+v", got)
	}

	// A device going down makes its port and CPU data stale, so those alerts resolve and only "down" fires.
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(2*time.Second))
	got = f.firing(t)
	if len(got) != 1 || got[0].Message != "Core is down" {
		t.Fatalf("expected only device down: %+v", got)
	}

	// Maintenance holds a firing alert, and blocks new ones, without notifying anyone.
	f.exec(t, `UPDATE devices SET status = 'up', cpu_percent = 10, maintenance_until = $1`, start.Add(time.Hour))
	f.evaluate(t, start.Add(3*time.Second))
	if len(f.firing(t)) != 1 {
		t.Fatal("alert should stay open during maintenance")
	}
	f.exec(t, `UPDATE devices SET status = 'down', maintenance_until = NULL`)
	f.exec(t, `UPDATE ports SET in_bps = 0, oper_up = true`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(4*time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatalf("alert should resolve after maintenance: %+v", f.firing(t))
	}

	// A disabled rule's alerts resolve.
	f.exec(t, `UPDATE devices SET cpu_percent = 99`)
	f.evaluate(t, start.Add(5*time.Second))
	if len(f.firing(t)) != 1 {
		t.Fatal("CPU alert expected")
	}
	f.exec(t, `UPDATE alert_rules SET enabled = false WHERE kind = 'device_cpu'`)
	f.evaluate(t, start.Add(6*time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatal("disabled rule's alert should resolve")
	}
}

func TestOneFailedLinkRaisesOneAlert(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.evaluate(t, start) // seeds rules
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.exec(t, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps, admin_up, oper_up) VALUES
		($1, $2, 1, 'ae10', 'LAG to core', 1000, true, true),
		($1, $2, 2, 'ae10.100', 'Cust A', 1000, true, false),
		($1, $2, 3, 'ae10.200', 'Cust B', 1000, true, false),
		($1, $2, 4, 'xe-0/0/1', '', 1000, true, false),
		($1, $2, 5, 'xe-0/0/1.5', 'Under an unnamed port', 1000, true, false),
		($1, $2, 6, 'xe-0/0/2', 'Shut on purpose', 1000, false, false),
		($1, $2, 7, 'Tunnel9', 'Over the shut port', 1000, true, false)`, f.user.TenantID, f.device.ID)
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, attrs) VALUES ($1, $2, 'port_stack', 'port-stack:7.6', '{"child": "xe-0/0/2", "parent": "Tunnel9"}')`, f.user.TenantID, f.device.ID)
	messages := func() string {
		var list []string
		for _, a := range f.firing(t) {
			list = append(list, a.Message)
		}
		sort.Strings(list)
		return strings.Join(list, " | ")
	}
	// With the LAG up, its sub-interfaces are faults of their own. One under a port nobody would hear
	// about stays reported, or the fault would never be raised at all.
	f.evaluate(t, start.Add(time.Second))
	got := messages()
	if !strings.Contains(got, "ae10.100 (Cust A) is down") || !strings.Contains(got, "ae10.200 (Cust B) is down") || !strings.Contains(got, "xe-0/0/1.5") {
		t.Fatalf("before the LAG failed: %s", got)
	}
	if strings.Contains(got, "Tunnel9") {
		t.Fatalf("a port over one shut on purpose should say nothing: %s", got)
	}
	// The LAG fails: one alert, saying how many depend on it.
	f.exec(t, `UPDATE ports SET oper_up = false WHERE name = 'ae10'`)
	f.evaluate(t, start.Add(2*time.Second))
	got = messages()
	if !strings.Contains(got, "ae10 (LAG to core) is down, with 2 interfaces on it") || strings.Contains(got, "ae10.100") || strings.Contains(got, "ae10.200") {
		t.Fatalf("after the LAG failed: %s", got)
	}
	// Coming back, a sub-interface still down is reported again.
	f.exec(t, `UPDATE ports SET oper_up = true WHERE name IN ('ae10', 'ae10.100')`)
	f.evaluate(t, start.Add(3*time.Second))
	got = messages()
	if strings.Contains(got, "ae10 (") || strings.Contains(got, "ae10.100") || !strings.Contains(got, "ae10.200 (Cust B) is down") {
		t.Fatalf("after the LAG recovered: %s", got)
	}
}

func TestDependencyHoldsChildAlerts(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	child, err := f.devices.Add(ctx, f.user, "", device.NewDevice{Host: "192.0.2.11", Port: 161, PollInterval: 60, DisplayName: "Child", SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE devices SET parent_id = $1 WHERE id = $2`, f.device.ID, child.ID)

	// The child goes down first and alerts, because its parent is still fine.
	f.exec(t, `UPDATE devices SET status = 'down' WHERE id = $1`, child.ID)
	f.evaluate(t, start.Add(time.Second))
	if got := f.firing(t); len(got) != 1 || got[0].DeviceName != "Child" {
		t.Fatalf("child alert %+v", got)
	}
	// Now the parent fails. The child's alert is held open rather than falsely resolved.
	f.exec(t, `UPDATE devices SET status = 'down' WHERE id = $1`, f.device.ID)
	f.evaluate(t, start.Add(2*time.Second))
	if got := f.firing(t); len(got) != 2 {
		t.Fatalf("both should be open: %+v", got)
	}
	// With everything starting healthy, only the parent fires when both go down together.
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(3*time.Second))
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("should have resolved: %+v", got)
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(4*time.Second))
	got := f.firing(t)
	if len(got) != 1 || got[0].DeviceName != "Core" {
		t.Fatalf("expected only the parent: %+v", got)
	}
}

func TestParentLoopsAreRefused(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	child, err := f.devices.Add(ctx, f.user, "", device.NewDevice{Host: "192.0.2.12", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	set := func(id, parent string) error {
		_, err := f.devices.Update(ctx, f.user, "", id, device.DeviceUpdate{Host: map[string]string{f.device.ID: "192.0.2.10", child.ID: "192.0.2.12"}[id], Port: 161, PollInterval: 60, ParentID: &parent})
		return err
	}
	if err := set(child.ID, f.device.ID); err != nil {
		t.Fatal(err)
	}
	if err := set(f.device.ID, child.ID); !errors.Is(err, device.ErrParentLoop) {
		t.Fatalf("indirect loop: %v", err)
	}
	if err := set(f.device.ID, f.device.ID); !errors.Is(err, device.ErrParentLoop) {
		t.Fatalf("self loop: %v", err)
	}
}

func TestEscalationRepeatsUntilAcknowledged(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0, escalate_after_s = 600 WHERE kind = 'device_down'`)
	sink := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	defer srv.Close()
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Oncall", Kind: "webhook", Config: ChannelConfig{URL: srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Manager", Kind: "webhook", EscalationOnly: true, Config: ChannelConfig{URL: srv.URL}}); err != nil {
		t.Fatal(err)
	}
	notifier := NewNotifier(f.pool, f.box, NewSender())
	deliver := func() {
		t.Helper()
		if err := notifier.Deliver(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(time.Second))
	deliver()
	if len(sink.bodies) != 1 {
		t.Fatalf("escalation-only channel heard the first alert: %d", len(sink.bodies))
	}
	f.evaluate(t, start.Add(5*time.Minute))
	deliver()
	if len(sink.bodies) != 1 {
		t.Fatalf("escalated early: %d", len(sink.bodies))
	}
	f.evaluate(t, start.Add(11*time.Minute))
	deliver()
	if len(sink.bodies) != 3 || !strings.Contains(sink.bodies[1], `"event":"escalated"`) {
		t.Fatalf("expected both channels to hear the escalation: %v", sink.bodies)
	}
	firing := f.firing(t)
	if err := f.store.Acknowledge(ctx, f.user, "", firing[0].ID); err != nil {
		t.Fatal(err)
	}
	f.evaluate(t, start.Add(30*time.Minute))
	deliver()
	if len(sink.bodies) != 3 {
		t.Fatalf("escalated after acknowledgement: %d", len(sink.bodies))
	}
}

func TestLogAndCheckRules(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	logRule := Rule{Name: "BGP flap", Kind: "syslog_match", Pattern: "BGP-5-ADJCHANGE", ForSeconds: 300, Severity: "serious", Enabled: true}
	trapRule := Rule{Name: "Link traps", Kind: "trap_match", Pattern: "1.3.6.1.6.3.1.1.5", ForSeconds: 300, Severity: "warning", Enabled: true}
	checkRule := Rule{Name: "Service down", Kind: "check_failed", Severity: "critical", Enabled: true}
	for _, r := range []Rule{logRule, trapRule, checkRule} {
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := f.store.CreateRule(ctx, f.user, "", r); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&Rule{Name: "x", Kind: "syslog_match", Severity: "warning"}).Validate(); err == nil {
		t.Fatal("a log rule needs a pattern")
	}
	at := start.Add(time.Minute)
	day := at.UTC().Truncate(24 * time.Hour)
	f.exec(t, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS syslog_messages_%s PARTITION OF syslog_messages FOR VALUES FROM ('%s') TO ('%s')`,
		day.Format("20060102"), day.Format(time.RFC3339), day.AddDate(0, 0, 1).Format(time.RFC3339)))
	f.exec(t, `INSERT INTO syslog_messages (tenant_id, device_id, source, facility, severity, message, at) VALUES ($1, $2, 'x', 1, 5, '%BGP-5-ADJCHANGE: neighbor Down', $3)`, f.user.TenantID, f.device.ID, at)
	f.exec(t, `INSERT INTO snmp_traps (tenant_id, device_id, source, trap_oid, at) VALUES ($1, $2, 'x', '1.3.6.1.6.3.1.1.5.3', $3)`, f.user.TenantID, f.device.ID, at)
	f.exec(t, `INSERT INTO service_checks (tenant_id, name, kind, target, status, detail) VALUES ($1, 'Website', 'http', 'https://x', 'failed', 'Status 500')`, f.user.TenantID)
	f.evaluate(t, at.Add(time.Second))
	got := f.firing(t)
	joined := ""
	for _, a := range got {
		joined += a.Message + " | "
	}
	if len(got) != 3 || !strings.Contains(joined, "BGP-5-ADJCHANGE") || !strings.Contains(joined, "1.3.6.1.6.3.1.1.5.3") || !strings.Contains(joined, "Website: Status 500") {
		t.Fatalf("firing: %s", joined)
	}
	// The log alerts clear once the window has passed with no new match.
	f.exec(t, `UPDATE service_checks SET status = 'ok'`)
	f.evaluate(t, at.Add(10*time.Minute))
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("should have cleared: %+v", got)
	}
}

func TestOnlyOneEvaluatorRunsAtATime(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	conn, err := f.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var held bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, evaluatorLock).Scan(&held); err != nil || !held {
		t.Fatalf("lock: %v %v", held, err)
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	if err := f.engine.Evaluate(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var rules int
	if err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM alert_rules`).Scan(&rules)
	}); err != nil {
		t.Fatal(err)
	}
	if rules != 0 {
		t.Fatalf("a second evaluator ran while the first held the lock: %d rules", rules)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, evaluatorLock); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Evaluate(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM alert_rules`).Scan(&rules)
	}); err != nil || rules == 0 {
		t.Fatalf("evaluation didn't resume: %d %v", rules, err)
	}
}

func TestTenantIsolation(t *testing.T) {
	f := setup(t)
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, time.Now())
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.evaluate(t, time.Now().Add(time.Second))
	f.evaluate(t, time.Now().Add(2*time.Second))
	got := f.firing(t)
	if len(got) != 1 {
		t.Fatalf("firing %+v", got)
	}
	ctx := context.Background()
	if err := auth.CreateUser(ctx, f.pool, "Beta", "beta-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	var betaID string
	if err := f.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Beta'`).Scan(&betaID); err != nil {
		t.Fatal(err)
	}
	beta := auth.User{ID: f.user.ID, TenantID: betaID, Username: "beta-admin"}
	if err := f.store.Acknowledge(ctx, beta, "", got[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant ack: %v", err)
	}
	seen, err := f.store.Firing(ctx, betaID, "")
	if err != nil || len(seen) != 0 {
		t.Fatalf("cross-tenant read %+v %v", seen, err)
	}
	rules, err := f.store.Rules(ctx, f.user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeleteRule(ctx, beta, "", rules[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant delete: %v", err)
	}
}

type captured struct {
	mu     sync.Mutex
	bodies []string
	sigs   []string
	paths  []string
	fail   int
}

func (c *captured) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail > 0 {
		c.fail--
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	c.bodies = append(c.bodies, string(body))
	c.sigs = append(c.sigs, r.Header.Get("X-NOCOne-Signature"))
	c.paths = append(c.paths, r.URL.Path)
}

func TestNotificationsDeliverRetryAndHideSecrets(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	sink := &captured{fail: 1}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	defer srv.Close()

	err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Hook", Kind: "webhook", MinSeverity: "serious", Config: ChannelConfig{URL: srv.URL + "/path?token=hidden-token", Secret: "signing-key"}})
	if err != nil {
		t.Fatal(err)
	}
	channels, err := f.store.Channels(ctx, f.user.TenantID)
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels %+v %v", channels, err)
	}
	listed, _ := json.Marshal(channels)
	if strings.Contains(string(listed), "hidden-token") || strings.Contains(string(listed), "signing-key") {
		t.Fatalf("channel list leaks secrets: %s", listed)
	}
	var raw []byte
	if err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgxTx) error {
		return tx.QueryRow(ctx, `SELECT config FROM notification_channels`).Scan(&raw)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "hidden-token") {
		t.Fatal("channel settings stored in plain text")
	}

	notifier := NewNotifier(f.pool, f.box, NewSender())
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(time.Second))

	// The first attempt fails and is rescheduled, not lost. The error hides the URL's token.
	if err := notifier.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	channels, _ = f.store.Channels(ctx, f.user.TenantID)
	if !strings.Contains(channels[0].LastError, "status 500") || strings.Contains(channels[0].LastError, "hidden-token") {
		t.Fatalf("last error %q", channels[0].LastError)
	}
	if len(sink.bodies) != 0 {
		t.Fatal("failed delivery counted")
	}
	f.exec(t, `UPDATE notifications SET next_attempt_at = now()`)
	if err := notifier.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if err := notifier.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.bodies) != 1 {
		t.Fatalf("expected one delivery, got %d", len(sink.bodies))
	}
	var msg Message
	if err := json.Unmarshal([]byte(sink.bodies[0]), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Event != "firing" || msg.Device != "Core" || msg.Severity != "critical" || !strings.HasPrefix(sink.sigs[0], "sha256=") {
		t.Fatalf("message %+v sig %q", msg, sink.sigs[0])
	}

	// Recovery notifies too.
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(2*time.Second))
	if err := notifier.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.bodies) != 2 || !strings.Contains(sink.bodies[1], `"event":"resolved"`) {
		t.Fatalf("resolved not delivered: %v", sink.bodies)
	}

	// Below the channel's minimum severity, nothing is queued.
	f.exec(t, `UPDATE devices SET cpu_percent = 99`)
	f.evaluate(t, start.Add(3*time.Second))
	if err := notifier.Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.bodies) != 2 {
		t.Fatalf("warning reached a serious-only channel: %v", sink.bodies)
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	for attempts, want := range map[int]int{1: 30, 2: 60, 3: 120, 8: 3600, 50: 3600} {
		if got := backoffSeconds(attempts); got != want {
			t.Fatalf("attempt %d: got %d want %d", attempts, got, want)
		}
	}
}

func TestSenderFormats(t *testing.T) {
	sink := &captured{}
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		sink.handler(w, r)
	}))
	defer srv.Close()
	s := NewSender()
	s.TelegramAPI = srv.URL
	m := Message{Event: "firing", Severity: "critical", Text: "Core is down", StartedAt: time.Now()}
	if err := s.Send(context.Background(), "slack", ChannelConfig{URL: srv.URL}, m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.bodies[0], "Critical: Core is down") {
		t.Fatalf("slack %s", sink.bodies[0])
	}
	if err := s.Send(context.Background(), "telegram", ChannelConfig{BotToken: "tok", ChatID: "42"}, m); err != nil {
		t.Fatal(err)
	}
	if path != "/bottok/sendMessage" || !strings.Contains(sink.bodies[1], `"chat_id":"42"`) {
		t.Fatalf("telegram %s %s", path, sink.bodies[1])
	}
	// A connection failure must not reveal the bot token in the URL.
	s.TelegramAPI = "http://127.0.0.1:1"
	err := s.Send(context.Background(), "telegram", ChannelConfig{BotToken: "secret-token", ChatID: "42"}, m)
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaks token: %v", err)
	}
}

func TestNtfyPagerDutyAndTemplates(t *testing.T) {
	var path, title string
	sink := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, title = r.URL.Path, r.Header.Get("Title")
		sink.handler(w, r)
	}))
	defer srv.Close()
	s := NewSender()
	s.PagerDutyAPI = srv.URL
	m := Message{AlertID: "abc", Event: "firing", Severity: "critical", Device: "Core", Rule: "Device down", Text: "Core is down", StartedAt: time.Now()}
	if err := s.Send(context.Background(), "ntfy", ChannelConfig{URL: srv.URL + "/noc"}, m); err != nil {
		t.Fatal(err)
	}
	if sink.bodies[0] != "Critical: Core is down" || title != "NOCOne: Core" {
		t.Fatalf("ntfy %q %q", sink.bodies[0], title)
	}
	if err := s.Send(context.Background(), "pagerduty", ChannelConfig{RoutingKey: "key"}, m); err != nil {
		t.Fatal(err)
	}
	if path != "/v2/enqueue" || !strings.Contains(sink.bodies[1], `"event_action":"trigger"`) || !strings.Contains(sink.bodies[1], `"dedup_key":"nocone-abc"`) {
		t.Fatalf("pagerduty %s %s", path, sink.bodies[1])
	}
	m.Event = "resolved"
	if err := s.Send(context.Background(), "pagerduty", ChannelConfig{RoutingKey: "key"}, m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.bodies[2], `"event_action":"resolve"`) || !strings.Contains(sink.bodies[2], `"dedup_key":"nocone-abc"`) {
		t.Fatalf("resolve %s", sink.bodies[2])
	}
	m.Event = "firing"
	custom := ChannelConfig{URL: srv.URL, Template: "[{{.Severity}}] {{.Device}}: {{.Text}}"}
	if err := s.Send(context.Background(), "slack", custom, m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.bodies[3], "[critical] Core: Core is down") {
		t.Fatalf("template %s", sink.bodies[3])
	}
	// A template that fails while running still delivers the alert.
	broken := ChannelConfig{URL: srv.URL, Template: "{{.NoSuchField}}"}
	if err := s.Send(context.Background(), "slack", broken, m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.bodies[4], "Critical: Core is down") {
		t.Fatalf("fallback %s", sink.bodies[4])
	}
	if err := (ChannelConfig{URL: srv.URL, Template: "{{.Broken"}).Validate("slack"); err == nil {
		t.Fatal("invalid template accepted")
	}
}

func TestPreviewShowsWhatARuleWouldCatch(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.exec(t, `UPDATE devices SET status = 'up', cpu_percent = 95`)
	got, err := f.store.Preview(ctx, f.user.TenantID, Rule{Name: "x", Kind: "device_cpu", Threshold: ptr(90), Severity: "warning"})
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "95%") {
		t.Fatalf("preview %+v %v", got, err)
	}
	got, err = f.store.Preview(ctx, f.user.TenantID, Rule{Name: "x", Kind: "device_cpu", Threshold: ptr(99), Severity: "warning"})
	if err != nil || len(got) != 0 {
		t.Fatalf("preview above %+v %v", got, err)
	}
}

func ptr(v float64) *float64 { return &v }

func TestChannelValidation(t *testing.T) {
	bad := []struct {
		kind string
		cfg  ChannelConfig
	}{
		{"webhook", ChannelConfig{URL: "ftp://x"}},
		{"slack", ChannelConfig{}},
		{"telegram", ChannelConfig{BotToken: "x"}},
		{"email", ChannelConfig{SMTPHost: "m", From: "a@b"}},
		{"email", ChannelConfig{SMTPHost: "m", From: "a@b\r\nBcc: x@y", To: "c@d"}},
		{"sms", ChannelConfig{}},
	}
	for _, c := range bad {
		if err := c.cfg.Validate(c.kind); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

type pgxTx = pgx.Tx

// fakeSMTP accepts one message and returns its data, enough to exercise the real mail client.
func fakeSMTP(t *testing.T) (string, int, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		fmt.Fprint(conn, "220 test ESMTP\r\n")
		var data strings.Builder
		inData := false
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					got <- data.String()
					fmt.Fprint(conn, "250 ok\r\n")
					continue
				}
				data.WriteString(line)
				continue
			}
			switch {
			case strings.HasPrefix(line, "DATA"):
				inData = true
				fmt.Fprint(conn, "354 go\r\n")
			case strings.HasPrefix(line, "QUIT"):
				fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, got
}

func TestEmailDelivery(t *testing.T) {
	host, port, got := fakeSMTP(t)
	m := Message{Event: "firing", Severity: "critical", Rule: "Device down", Device: "Core", Text: "Core is down\r\nBcc: evil@example.net", StartedAt: time.Now()}
	cfg := ChannelConfig{SMTPHost: host, SMTPPort: port, From: "noc@example.net", To: "a@example.net, b@example.net"}
	if err := NewSender().Send(context.Background(), "email", cfg, m); err != nil {
		t.Fatal(err)
	}
	mail := <-got
	if !strings.Contains(mail, "Subject: Critical: Core is down") || !strings.Contains(mail, "To: a@example.net, b@example.net") {
		t.Fatalf("mail:\n%s", mail)
	}
	head, _, _ := strings.Cut(mail, "\r\n\r\n")
	if strings.Contains(head, "Bcc:") && !strings.Contains(head, "Subject: Critical: Core is down  Bcc:") {
		t.Fatalf("header injection:\n%s", head)
	}
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") {
			t.Fatalf("header injected: %q", line)
		}
	}
}

func TestServiceNowOpensOneIncidentAndClosesIt(t *testing.T) {
	type call struct{ method, path, body, auth string }
	var calls []call
	open := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, string(body), r.Header.Get("Authorization")})
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			if open[r.URL.Query().Get("sysparm_query")] {
				fmt.Fprint(w, `{"result":[{"sys_id":"abc123"}]}`)
				return
			}
			fmt.Fprint(w, `{"result":[]}`)
		case http.MethodPost:
			open["correlation_id=nocone-a1"] = true
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"result":{"sys_id":"abc123"}}`)
		default:
			fmt.Fprint(w, `{"result":{}}`)
		}
	}))
	defer srv.Close()
	s := NewSender()
	cfg := ChannelConfig{URL: srv.URL, Username: "svc", Password: "pw"}
	m := Message{AlertID: "a1", Event: "firing", Severity: "critical", Device: "Core", Rule: "Device down", Text: "Core is down", StartedAt: time.Now()}
	ctx := context.Background()
	for range 2 { // a retry must not open a second one
		if err := s.Send(ctx, "servicenow", cfg, m); err != nil {
			t.Fatal(err)
		}
	}
	m.Event = "resolved"
	if err := s.Send(ctx, "servicenow", cfg, m); err != nil {
		t.Fatal(err)
	}
	posts, closed := 0, false
	for _, c := range calls {
		if c.auth == "" {
			t.Errorf("%s without credentials", c.method)
		}
		if c.method == http.MethodPost {
			posts++
			if !strings.Contains(c.body, `"urgency":"1"`) || !strings.Contains(c.body, `"correlation_id":"nocone-a1"`) {
				t.Errorf("create %s", c.body)
			}
		}
		if c.method == http.MethodPatch && strings.Contains(c.body, `"state":"6"`) && strings.HasSuffix(c.path, "/abc123") {
			closed = true
		}
	}
	if posts != 1 || !closed {
		t.Fatalf("%d created, closed %v: %+v", posts, closed, calls)
	}
}

func TestJiraOpensOneIssueAndComments(t *testing.T) {
	var created, commented int
	exists := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/search"):
			if !strings.Contains(r.URL.Query().Get("jql"), "nocone-j1") {
				t.Errorf("jql %s", r.URL.Query().Get("jql"))
			}
			if exists {
				fmt.Fprint(w, `{"issues":[{"id":"10"}]}`)
				return
			}
			fmt.Fprint(w, `{"issues":[]}`)
		case strings.HasSuffix(r.URL.Path, "/issue"):
			created++
			exists = true
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"key":"NOC"`) || !strings.Contains(string(body), `"name":"Incident"`) {
				t.Errorf("create %s", body)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/issue/10/comment"):
			commented++
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	s := NewSender()
	cfg := ChannelConfig{URL: srv.URL, Username: "svc", Password: "pw", Project: "NOC", IssueType: "Incident"}
	m := Message{AlertID: "j1", Event: "firing", Severity: "warning", Device: "Core", Text: "x", StartedAt: time.Now()}
	ctx := context.Background()
	if err := s.Send(ctx, "jira", cfg, m); err != nil {
		t.Fatal(err)
	}
	m.Event = "resolved"
	if err := s.Send(ctx, "jira", cfg, m); err != nil {
		t.Fatal(err)
	}
	if created != 1 || commented != 1 {
		t.Fatalf("%d created, %d commented", created, commented)
	}
}

func TestSplunkAndErrorsHideSecrets(t *testing.T) {
	var auth, body string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s := NewSender()
	cfg := ChannelConfig{URL: srv.URL, Token: "hec-secret-token"}
	m := Message{AlertID: "s1", Event: "firing", Severity: "warning", Device: "Core", Text: "x", StartedAt: time.Now()}
	if err := s.Send(context.Background(), "splunk", cfg, m); err != nil {
		t.Fatal(err)
	}
	if auth != "Splunk hec-secret-token" || !strings.Contains(body, `"sourcetype":"nocone:alert"`) || !strings.Contains(body, `"alert_id":"s1"`) {
		t.Fatalf("%s %s", auth, body)
	}
	status = http.StatusForbidden
	err := s.Send(context.Background(), "splunk", cfg, m)
	if err == nil || strings.Contains(err.Error(), "hec-secret") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error %v", err)
	}
}

func TestKafkaDelivery(t *testing.T) {
	cluster, err := kfake.NewCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, "noc-alerts"))
	if err != nil {
		t.Fatal(err)
	}
	defer cluster.Close()
	brokers := strings.Join(cluster.ListenAddrs(), ",")
	m := Message{AlertID: "k1", Event: "firing", Severity: "critical", Device: "Core", Text: "x", StartedAt: time.Now()}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := NewSender().Send(ctx, "kafka", ChannelConfig{Brokers: brokers, Topic: "noc-alerts"}, m); err != nil {
		t.Fatal(err)
	}
	consumer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...), kgo.ConsumeTopics("noc-alerts"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	fetches := consumer.PollFetches(ctx)
	records := fetches.Records()
	if len(records) != 1 || string(records[0].Key) != "k1" || !strings.Contains(string(records[0].Value), `"device":"Core"`) {
		t.Fatalf("got %+v, errors %v", records, fetches.Errors())
	}
}

func TestNewChannelSettingsAreChecked(t *testing.T) {
	cases := []struct {
		kind string
		cfg  ChannelConfig
		ok   bool
	}{
		{"servicenow", ChannelConfig{URL: "https://x.example.com", Username: "u", Password: "p"}, true},
		{"servicenow", ChannelConfig{URL: "https://x.example.com"}, false},
		{"jira", ChannelConfig{URL: "https://x.example.com", Username: "u", Password: "p"}, false},
		{"splunk", ChannelConfig{URL: "https://x.example.com"}, false},
		{"splunk", ChannelConfig{URL: "ftp://x", Token: "t"}, false},
		{"kafka", ChannelConfig{Brokers: "b:9092", Topic: "t"}, true},
		{"kafka", ChannelConfig{Brokers: "b:9092", Topic: "t", Username: "u", Password: "p"}, false},
	}
	for _, c := range cases {
		if err := c.cfg.Validate(c.kind); (err == nil) != c.ok {
			t.Errorf("%s %+v: %v", c.kind, c.cfg, err)
		}
	}
}

func TestUnusualTrafficAllowsForTheHourOfTheWeek(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC) // A Monday: 1 * 24 + 9
	const monday9 = 33
	f.evaluate(t, at)
	f.exec(t, `DELETE FROM alert_rules`)
	f.exec(t, `INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity) VALUES ($1, 'Unusual', 'port_anomaly', 6, 0, 'warning')`, f.user.TenantID)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	// All of these usually run near 10 Mbps overall.
	addPort := func(index int, name string, now float64) string {
		var id string
		err := db.InTenant(context.Background(), f.pool, f.user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `INSERT INTO ports (tenant_id, device_id, if_index, name, speed_bps, admin_up, oper_up, in_bps, baseline_mean, baseline_var, baseline_samples)
				VALUES ($1, $2, $3, $4, 1000000000, true, true, $5, 10e6, 1e12, 5000) RETURNING id::text`, f.user.TenantID, f.device.ID, index, name, now).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	addHour := func(port string, hour int, mean, variance float64, samples int) {
		f.exec(t, `INSERT INTO port_baseline_hours (port_id, tenant_id, hour_of_week, mean, variance, samples, updated_at) VALUES ($1, $2, $3, $4, $5, $6, now())`, port, f.user.TenantID, hour, mean, variance, samples)
	}
	addHour(addPort(1, "busy-every-monday", 400e6), monday9, 400e6, 4e14, 48)
	addHour(addPort(2, "quiet-when-usually-busy", 2e6), monday9, 400e6, 4e14, 48)
	addPort(3, "no-history", 400e6)
	addHour(addPort(4, "too-little-history", 400e6), monday9, 400e6, 4e14, 5)
	addHour(addPort(5, "busy-a-different-hour", 400e6), monday9+1, 400e6, 4e14, 48)
	f.evaluate(t, at.Add(time.Second))
	got := map[string]bool{}
	for _, a := range f.firing(t) {
		got[a.Message] = true
	}
	joined := fmt.Sprint(got)
	for name, fires := range map[string]bool{
		"busy-every-monday":       false,
		"quiet-when-usually-busy": true,
		"no-history":              true,
		"too-little-history":      true,
		"busy-a-different-hour":   true,
	} {
		if strings.Contains(joined, "port "+name+" ") != fires {
			t.Errorf("%s: fires should be %v in %s", name, fires, joined)
		}
	}
	if !strings.Contains(joined, "usually about 400") {
		t.Errorf("the message should give the usual level for this hour: %s", joined)
	}
}

func TestUnusualPortTrafficRaisesAnAlert(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM alert_rules`)
	f.exec(t, `INSERT INTO alert_rules (tenant_id, name, kind, threshold, for_seconds, severity) VALUES ($1, 'Unusual', 'port_anomaly', 6, 0, 'warning')`, f.user.TenantID)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	insert := `INSERT INTO ports (tenant_id, device_id, if_index, name, speed_bps, admin_up, oper_up, in_bps, baseline_mean, baseline_var, baseline_samples) VALUES ($1, $2, $3, $4, 1000000000, true, true, $5, $6, $7, $8)`
	mean, deviation := 100e6, 5e6
	cases := []struct {
		index   int
		name    string
		now     float64
		samples int
		fires   bool
	}{
		{1, "normal", 105e6, 1000, false},
		{2, "spike", 400e6, 1000, true},
		{3, "collapse", 1e6, 1000, true},
		{4, "new port", 400e6, 10, false},
	}
	for _, c := range cases {
		f.exec(t, insert, f.user.TenantID, f.device.ID, c.index, c.name, c.now, mean, deviation*deviation, c.samples)
	}
	// A rare change that's too small to matter: a quiet port going from nearly nothing to not much.
	f.exec(t, insert, f.user.TenantID, f.device.ID, 5, "tiny", 200000.0, 1000.0, 100.0, 1000)
	f.evaluate(t, start.Add(time.Second))
	got := map[string]bool{}
	for _, a := range f.firing(t) {
		got[a.Message] = true
	}
	joined := fmt.Sprint(got)
	for _, c := range cases {
		if strings.Contains(joined, "port "+c.name+" ") != c.fires {
			t.Errorf("%s: fires should be %v in %s", c.name, c.fires, joined)
		}
	}
	if strings.Contains(joined, "tiny") {
		t.Errorf("a tiny change raised an alert: %s", joined)
	}
	bad := -1.0
	r := Rule{Name: "x", Kind: "port_anomaly", Threshold: &bad, Severity: "warning"}
	if err := r.Validate(); err == nil {
		t.Error("a nonsense sensitivity was accepted")
	}
}

func TestSendReportAttachesAFile(t *testing.T) {
	host, port, got := fakeSMTP(t)
	cfg := ChannelConfig{SMTPHost: host, SMTPPort: port, From: "noc@example.net", To: "a@example.net"}
	content := []byte("Device,Availability %\nCore,99.9\n")
	if err := SendReport(context.Background(), cfg, "Report\r\nBcc: evil@example.net", "Attached.\n", "nocone-x.csv", content); err != nil {
		t.Fatal(err)
	}
	mail := <-got
	if !strings.Contains(mail, `filename="nocone-x.csv"`) || !strings.Contains(mail, base64.StdEncoding.EncodeToString(content)) {
		t.Fatalf("mail %s", mail)
	}
	if strings.Contains(mail, "\r\nBcc:") {
		t.Fatalf("a header was injected: %s", mail)
	}
}

// A peer an administrator stopped is doing what it was told, so it isn't an alert. A broken one is.
func TestAStoppedBGPPeerDoesNotAlert(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, name, state, state_text, attrs, first_seen, last_seen)
		SELECT tenant_id, id, 'bgp_peer', 'stopped', '192.0.2.1', 'critical', 'Idle', '{"admin":"stopped"}', now(), now() FROM devices`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(time.Second))
	f.evaluate(t, start.Add(10*time.Minute))
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("a stopped peer alerted: %+v", got)
	}
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, name, state, state_text, attrs, first_seen, last_seen)
		SELECT tenant_id, id, 'bgp_peer', 'broken', '192.0.2.2', 'critical', 'Idle', '{"admin":"running"}', now(), now() FROM devices`)
	f.evaluate(t, start.Add(11*time.Minute))
	f.evaluate(t, start.Add(30*time.Minute))
	if got := f.firing(t); len(got) != 1 || !strings.Contains(got[0].Message, "192.0.2.2") {
		t.Fatalf("a broken peer: %+v", got)
	}
}

func TestServiceDownAndRestartAlerts(t *testing.T) {
	f := setup(t)
	start := time.Now()
	f.evaluate(t, start) // seeds rules
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, name, state, state_text, attrs) VALUES
		($1, $2, 'service', 'linux-services:mysql', 'mysql', 'critical', 'Failed', '{}'),
		($1, $2, 'service', 'linux-services:nginx', 'nginx', 'ok', 'Running', jsonb_build_object('restarted_at', to_char($3::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')))`, f.user.TenantID, f.device.ID, start)
	f.evaluate(t, start.Add(time.Second))
	var down, restarted, other []string
	for _, a := range f.firing(t) {
		switch a.RuleName {
		case "Service down":
			down = append(down, a.Message)
		case "Service restarted":
			restarted = append(restarted, a.Message)
		default:
			other = append(other, a.RuleName+": "+a.Message)
		}
	}
	if len(down) != 1 || !strings.Contains(down[0], "service mysql is failed") {
		t.Errorf("down: %v", down)
	}
	if len(restarted) != 1 || !strings.Contains(restarted[0], "service nginx restarted at") {
		t.Errorf("restarted: %v", restarted)
	}
	if len(other) != 0 {
		t.Errorf("services raised other alerts too: %v", other)
	}
	// The restart alert clears by itself once it's 15 minutes old.
	f.evaluate(t, start.Add(16*time.Minute))
	for _, a := range f.firing(t) {
		if a.RuleName == "Service restarted" {
			t.Errorf("restart alert still firing: %s", a.Message)
		}
	}
}

package billing

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
)

type fixture struct {
	pool   *pgxpool.Pool
	user   auth.User
	store  *Store
	device string
	port   string
}

func setup(t *testing.T) fixture {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("NOCONE_TEST_DATABASE_URL isn't set")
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
	if _, err := pool.Exec(ctx, `TRUNCATE users, devices, bills CASCADE`); err != nil {
		t.Fatal(err)
	}
	f := fixture{pool: pool, store: NewStore(pool)}
	var tenant string
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM tenants ORDER BY created_at LIMIT 1`).Scan(&tenant)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.user = auth.User{ID: "00000000-0000-0000-0000-000000000000", TenantID: tenant, Username: "test"}
	err = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO devices (id, tenant_id, host, port, snmp_version, snmp_secret, poll_interval_s) VALUES (gen_random_uuid(), $1, '192.0.2.50', 161, '2c', '\x00', 60) RETURNING id::text`, tenant).Scan(&f.device); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name) VALUES ($1, $2, 1, 'ether1') RETURNING id::text`, tenant, f.device).Scan(&f.port)
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	err := db.AsSystem(context.Background(), f.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), sql, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// steady answers every read with the same traffic, and remembers how often it was asked.
type steady struct {
	inMbps, outMbps float64
	reads           int
	missing         map[int64]bool
	lastQuery       string
}

func (s *steady) QueryRange(_ context.Context, queries []metrics.NamedQuery, start, end time.Time, step time.Duration) (metrics.RangeResult, error) {
	s.reads++
	s.lastQuery = queries[0].Query
	var r metrics.RangeResult
	for _, q := range queries {
		r.Series = append(r.Series, metrics.Series{Name: q.Name})
	}
	for at := start; !at.After(end); at = at.Add(step) {
		r.Times = append(r.Times, at.Unix())
		for i, rate := range []float64{s.inMbps, s.outMbps} {
			if s.missing[at.Unix()] {
				r.Series[i].Values = append(r.Series[i].Values, nil)
				continue
			}
			bytes := rate * 1e6 / 8 * SampleSeconds
			r.Series[i].Values = append(r.Series[i].Values, &bytes)
		}
	}
	return r, nil
}

func (f fixture) newBill(t *testing.T, in Input) string {
	t.Helper()
	in.PortIDs = []string{f.port}
	if in.Name == "" {
		in.Name = "Customer"
	}
	if in.BillingDay == 0 {
		in.BillingDay = 1
	}
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	id, err := f.store.Create(context.Background(), f.user, "", in)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestWorkerCollectsAndClosesPeriods(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.newBill(t, Input{Terms: Terms{Kind: "cdr", CommitBps: 100e6}})
	began := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	f.exec(t, `UPDATE bills SET created_at = $1 WHERE id = $2`, began, id)
	traffic := &steady{inMbps: 150, outMbps: 20}
	worker := NewWorker(f.pool, traffic)

	// Into the next month: October's last two days are one period, and November has begun.
	now := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)
	if err := worker.Once(ctx, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(traffic.lastQuery, f.port) || !strings.Contains(traffic.lastQuery, f.user.TenantID) {
		t.Errorf("query: %s", traffic.lastQuery)
	}
	bill, periods, err := f.store.Get(ctx, f.user.TenantID, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(periods) != 1 {
		t.Fatalf("periods: %+v", periods)
	}
	october := periods[0]
	if october.Expected != 2*288 || october.Samples != 2*288 {
		t.Errorf("samples %d of %d", october.Samples, october.Expected)
	}
	if october.Rate95 != 150e6 || october.OverBps != 50e6 || october.CommitBps != 100e6 {
		t.Errorf("october: %+v", october)
	}
	if bill.Usage.Rate95 != 150e6 || bill.UsedPercent != 150 || bill.OverBps != 50e6 {
		t.Errorf("current: %+v", bill)
	}
	if bill.Usage.Samples == 0 || bill.Usage.Samples > 72 {
		t.Errorf("six hours is up to 72 samples: %d", bill.Usage.Samples)
	}
	if len(bill.Ports) != 1 || bill.Ports[0].Name != "ether1" {
		t.Errorf("ports: %+v", bill.Ports)
	}

	// Nothing new has finished a minute later, so the store isn't asked again.
	reads := traffic.reads
	if err := worker.Once(ctx, now); err != nil {
		t.Fatal(err)
	}
	if traffic.reads != reads {
		t.Errorf("read again for nothing: %d", traffic.reads-reads)
	}

	// Changing the terms doesn't rewrite what's been billed.
	in := Input{Terms: Terms{Kind: "cdr", CommitBps: 500e6}, Name: "Customer", BillingDay: 1, PortIDs: []string{f.port}}
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Update(ctx, f.user, "", id, in); err != nil {
		t.Fatal(err)
	}
	bill, periods, err = f.store.Get(ctx, f.user.TenantID, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if periods[0].CommitBps != 100e6 || periods[0].OverBps != 50e6 {
		t.Errorf("history changed: %+v", periods[0])
	}
	if bill.OverBps != 0 || bill.UsedPercent != 30 {
		t.Errorf("current terms should apply now: %+v", bill)
	}
	// And closing again doesn't repeat it.
	if err := worker.Once(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, again, _ := f.store.Get(ctx, f.user.TenantID, id, now); len(again) != 1 {
		t.Errorf("closed twice: %d", len(again))
	}
}

func TestGapsAreNotCountedAsNoTraffic(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.newBill(t, Input{Terms: Terms{Kind: "quota", QuotaBytes: 1e12}})
	began := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	f.exec(t, `UPDATE bills SET created_at = $1 WHERE id = $2`, began, id)
	gap := began.Add(time.Hour)
	traffic := &steady{inMbps: 8, outMbps: 8, missing: map[int64]bool{gap.Unix(): true}}
	now := began.Add(2*time.Hour + 3*time.Minute)
	if err := NewWorker(f.pool, traffic).Once(ctx, now); err != nil {
		t.Fatal(err)
	}
	bill, _, err := f.store.Get(ctx, f.user.TenantID, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if bill.ExpectedNow != 24 || bill.Usage.Samples != 23 {
		t.Errorf("samples %d of %d so far", bill.Usage.Samples, bill.ExpectedNow)
	}
	want := 23 * 8e6 / 8 * SampleSeconds
	if bill.Usage.InBytes != want {
		t.Errorf("in bytes %v, want %v", bill.Usage.InBytes, want)
	}
}

func TestLateTrafficIsPickedUp(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.newBill(t, Input{Terms: Terms{Kind: "quota", QuotaBytes: 1e12}})
	began := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	f.exec(t, `UPDATE bills SET created_at = $1 WHERE id = $2`, began, id)
	now := began.Add(time.Hour + 3*time.Minute)
	worker := NewWorker(f.pool, &steady{inMbps: 8})
	if err := worker.Once(ctx, now); err != nil {
		t.Fatal(err)
	}
	// A remote site reports late, so the same five minutes turn out to have carried more.
	worker = NewWorker(f.pool, &steady{inMbps: 16})
	if err := worker.Once(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	bill, _, err := f.store.Get(ctx, f.user.TenantID, id, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if bill.Usage.InBytes != 13*16e6/8*SampleSeconds {
		t.Errorf("in bytes %v", bill.Usage.InBytes)
	}
}

func TestBillsValidateAndStayInTenant(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	bad := []Input{
		{Terms: Terms{Kind: "cdr", CommitBps: 1}, BillingDay: 1, PortIDs: []string{f.port}},
		{Name: "x", Terms: Terms{Kind: "nope", CommitBps: 1}, BillingDay: 1, PortIDs: []string{f.port}},
		{Name: "x", Terms: Terms{Kind: "cdr"}, BillingDay: 1, PortIDs: []string{f.port}},
		{Name: "x", Terms: Terms{Kind: "quota"}, BillingDay: 1, PortIDs: []string{f.port}},
		{Name: "x", Terms: Terms{Kind: "cdr", CommitBps: 1}, BillingDay: 32, PortIDs: []string{f.port}},
		{Name: "x", Terms: Terms{Kind: "cdr", CommitBps: 1}, BillingDay: 1},
		{Name: "x", Terms: Terms{Kind: "cdr", CommitBps: 1}, BillingDay: 1, PortIDs: []string{`a"} or vector(1)`}},
	}
	for i, in := range bad {
		if err := in.Validate(); err == nil {
			t.Errorf("case %d was accepted: %+v", i, in)
		}
	}
	id := f.newBill(t, Input{Terms: Terms{Kind: "cdr", CommitBps: 1e6}})
	dup := Input{Name: "Customer", Terms: Terms{Kind: "cdr", CommitBps: 1e6}, BillingDay: 1, PortIDs: []string{f.port}}
	if err := dup.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Create(ctx, f.user, "", dup); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate: %v", err)
	}
	var other string
	err := db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("other-%d", time.Now().UnixNano())).Scan(&other)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.exec(t, `DELETE FROM tenants WHERE id = $1`, other) })
	stranger := auth.User{ID: f.user.ID, TenantID: other, Username: "stranger"}
	if list, err := f.store.List(ctx, other, time.Now()); err != nil || len(list) != 0 {
		t.Errorf("list: %v %v", list, err)
	}
	if _, _, err := f.store.Get(ctx, other, id, time.Now()); err != ErrNotFound {
		t.Errorf("get: %v", err)
	}
	if err := f.store.Delete(ctx, stranger, "", id); err != ErrNotFound {
		t.Errorf("delete: %v", err)
	}
	// Another tenant's port can't go on a bill.
	theirs := Input{Name: "Theirs", Terms: Terms{Kind: "cdr", CommitBps: 1e6}, BillingDay: 1, PortIDs: []string{f.port}}
	if err := theirs.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Create(ctx, stranger, "", theirs); err == nil || !strings.Contains(err.Error(), "ports") {
		t.Errorf("foreign port: %v", err)
	}
}

// The real metric store, to check that what's read matches what was sent.
func TestWorkerAgainstTheRealMetricStore(t *testing.T) {
	url := os.Getenv("NOCONE_VM_URL")
	if url == "" {
		t.Skip("NOCONE_VM_URL isn't set")
	}
	f := setup(t)
	ctx := context.Background()
	id := f.newBill(t, Input{Terms: Terms{Kind: "cdr", CommitBps: 1e6}})
	client := metrics.New(url)
	now := time.Now()
	began := now.Add(-3 * time.Hour).Truncate(sampleStep)
	// The period starts on the day the samples do, so the test also holds just after midnight.
	f.exec(t, `UPDATE bills SET created_at = $1, billing_day = $2 WHERE id = $3`, began, began.UTC().Day(), id)
	labels := map[string]string{"tenant": f.user.TenantID, "device": f.device, "port": f.port}
	var samples []metrics.Sample
	for at := began.Add(-10 * time.Minute); at.Before(now); at = at.Add(time.Minute) {
		minutes := at.Sub(began).Minutes() + 10
		samples = append(samples,
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: labels, Value: 1e9 + minutes*60*1_000_000, At: at}, // 8 Mbps
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: labels, Value: 1e9 + minutes*60*250_000, At: at})  // 2 Mbps
	}
	if err := client.Write(ctx, samples); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(f.pool, client)
	deadline := time.Now().Add(45 * time.Second)
	var bill Bill
	for {
		if err := worker.Once(ctx, now); err != nil {
			t.Fatal(err)
		}
		var err error
		bill, _, err = f.store.Get(ctx, f.user.TenantID, id, now)
		if err != nil {
			t.Fatal(err)
		}
		if bill.Usage.Samples >= 30 && within(bill.Usage.Rate95, 8e6, 0.02) && within(bill.Usage.Out95Bps, 2e6, 0.02) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("usage never matched what was sent: %+v", bill.Usage)
		}
		f.exec(t, `UPDATE bills SET last_sample_at = NULL WHERE id = $1`, id)
		time.Sleep(2 * time.Second)
	}
	perSample := 300 * 1_000_000.0
	if !within(bill.Usage.InBytes, float64(bill.Usage.Samples)*perSample, 0.02) {
		t.Errorf("in bytes %v over %d samples", bill.Usage.InBytes, bill.Usage.Samples)
	}
}

func within(got, want, share float64) bool {
	return got >= want*(1-share) && got <= want*(1+share)
}

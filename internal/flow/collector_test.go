package flow

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

type fixture struct {
	pool             *pgxpool.Pool
	tenantA, deviceA string
	tenantB, deviceB string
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
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices CASCADE`); err != nil {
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
	f := fixture{pool: pool}
	for i, tenant := range []string{"Acme", "Other"} {
		name := fmt.Sprintf("admin%d", i)
		if err := auth.CreateUser(ctx, pool, tenant, name, "", "admin", "correct horse battery"); err != nil {
			t.Fatal(err)
		}
		user, _, err := svc.Login(ctx, name, "correct horse battery", auth.Client{IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		d, err := device.NewStore(pool, box).Add(ctx, user, "", device.NewDevice{Host: fmt.Sprintf("192.0.2.%d", 10+i), Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			f.tenantA, f.deviceA = user.TenantID, d.ID
		} else {
			f.tenantB, f.deviceB = user.TenantID, d.ID
		}
	}
	return f
}

func (f fixture) collector() *Collector {
	return NewCollector(f.pool, func(_ context.Context, ip string) (string, string, bool) {
		switch ip {
		case "192.0.2.10":
			return f.tenantA, f.deviceA, true
		case "192.0.2.11":
			return f.tenantB, f.deviceB, true
		}
		return "", "", false
	})
}

func TestTopTalkersAddUpAndStayInTheirTenant(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.collector()
	c.Handle(ctx, v5Packet(1, "10.0.0.1", "10.0.0.2", 443, 2, 1000), "192.0.2.10")
	c.Handle(ctx, v5Packet(1, "10.0.0.1", "10.0.0.2", 443, 3, 500), "192.0.2.10")
	c.Handle(ctx, v5Packet(1, "10.9.9.9", "10.9.9.8", 22, 1, 9000), "192.0.2.10")
	c.Handle(ctx, v5Packet(1, "172.16.0.1", "172.16.0.2", 80, 1, 7), "192.0.2.11")
	c.Handle(ctx, v5Packet(1, "6.6.6.6", "6.6.6.7", 80, 1, 1), "203.0.113.200")
	if c.Dropped.Load() != 1 {
		t.Fatalf("dropped %d; a packet from an unknown source should be", c.Dropped.Load())
	}
	now := time.Now()
	if err := c.Flush(ctx, now); err != nil {
		t.Fatal(err)
	}
	got, err := TopTalkers(ctx, f.pool, f.tenantA, f.deviceA, now.Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Src != "10.9.9.9" || got[1].Bytes != 1500 || got[1].Packets != 5 {
		t.Fatalf("got %+v", got)
	}
	// Another tenant can't read them, even by naming the device.
	cross, err := TopTalkers(ctx, f.pool, f.tenantB, f.deviceA, now.Add(-time.Hour), 10)
	if err != nil || len(cross) != 0 {
		t.Fatalf("read across tenants: %+v %v", cross, err)
	}
	// A second flush in the same minute adds to the row rather than failing.
	c.Handle(ctx, v5Packet(1, "10.0.0.1", "10.0.0.2", 443, 1, 100), "192.0.2.10")
	if err := c.Flush(ctx, now); err != nil {
		t.Fatal(err)
	}
	if got, _ = TopTalkers(ctx, f.pool, f.tenantA, f.deviceA, now.Add(-time.Hour), 10); got[1].Bytes != 1600 {
		t.Fatalf("got %+v", got)
	}
	if err := Prune(ctx, f.pool, time.Hour, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = TopTalkers(ctx, f.pool, f.tenantA, f.deviceA, now.Add(-24*time.Hour), 10); len(got) != 0 {
		t.Fatalf("prune left %+v", got)
	}
}

func TestOnlyTheBiggestConversationsAreKept(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.collector()
	var total uint64
	for i := range keepPerMinute + 500 {
		size := uint32(i + 1)
		total += uint64(size)
		c.Handle(ctx, v5Packet(1, fmt.Sprintf("10.1.%d.%d", i/250, i%250), "10.0.0.2", 443, 1, size), "192.0.2.10")
	}
	now := time.Now()
	if err := c.Flush(ctx, now); err != nil {
		t.Fatal(err)
	}
	var rows int
	var sum int64
	err := db.InTenant(ctx, f.pool, f.tenantA, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), sum(bytes) FROM flow_minutes WHERE device_id = $1`, f.deviceA).Scan(&rows, &sum)
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows != keepPerMinute+1 || uint64(sum) != total {
		t.Fatalf("%d rows totalling %d, want %d totalling %d", rows, sum, keepPerMinute+1, total)
	}
}

func TestHugeClaimsCantOverflowTheDatabase(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.collector()
	for range 3 {
		// A maximal v5 count, multiplied by the largest sampling interval.
		c.Handle(ctx, v5Packet(0x3FFF, "10.0.0.1", "10.0.0.2", 1, 0xFFFFFFFF, 0xFFFFFFFF), "192.0.2.10")
	}
	now := time.Now()
	for range 3 {
		if err := c.Flush(ctx, now); err != nil {
			t.Fatal(err)
		}
		c.Handle(ctx, v5Packet(0x3FFF, "10.0.0.1", "10.0.0.2", 1, 0xFFFFFFFF, 0xFFFFFFFF), "192.0.2.10")
	}
	if _, err := TopTalkers(ctx, f.pool, f.tenantA, f.deviceA, now.Add(-time.Hour), 10); err != nil {
		t.Fatal(err)
	}
}

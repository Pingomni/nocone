package discovery_test

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/discovery"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

// A switch reached on several of its own addresses is added once. Two switches that share a
// gateway address are both added, and a device that won't list its addresses is still added.
func TestOneDeviceOnSeveralAddressesIsAddedOnce(t *testing.T) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, discovery_schedules CASCADE`); err != nil {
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
	user, _, err := svc.Login(ctx, "admin", "correct horse battery", auth.Client{IP: "192.0.2.200"})
	if err != nil {
		t.Fatal(err)
	}

	core1 := []string{"10.9.0.1", "192.0.2.1", "192.0.2.10", "192.0.2.3"} // .10 is the shared gateway, held by core-1 now
	core2 := []string{"10.9.0.2", "192.0.2.10", "192.0.2.2"}
	answers := map[string][]string{
		"192.0.2.1": core1, "192.0.2.3": core1, "192.0.2.10": core1,
		"192.0.2.2": core2,
		"192.0.2.5": nil,
	}
	test := func(_ context.Context, host string, _ int, _ snmp.Credentials) ([]string, error) {
		addrs, ok := answers[host]
		if !ok {
			return nil, context.DeadlineExceeded
		}
		return addrs, nil
	}
	devices := device.NewStore(pool, box)
	finder := discovery.New(ctx, pool, devices, test)
	finder.UseSecrets(box)

	scan := func() []string {
		t.Helper()
		id, err := finder.Start(ctx, user, "192.0.2.200", discovery.Request{Target: "192.0.2.0/28", Credentials: []snmp.Credentials{{Version: "2c", Community: "public"}}})
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; {
			jobs, err := finder.Jobs(ctx, user.TenantID)
			if err != nil {
				t.Fatal(err)
			}
			if i := slices.IndexFunc(jobs, func(j discovery.Job) bool { return j.ID == id }); i >= 0 && jobs[i].Status != "running" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("scan didn't finish")
			}
			time.Sleep(50 * time.Millisecond)
		}
		var hosts []string
		err = db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT host FROM devices ORDER BY host`)
			if err != nil {
				return err
			}
			hosts, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return hosts
	}

	hosts := scan()
	if len(hosts) != 3 || !slices.Contains(hosts, "192.0.2.2") || !slices.Contains(hosts, "192.0.2.5") {
		t.Fatalf("first scan added %v, want core-1 once, core-2 and the unlisted device", hosts)
	}
	var core1Host string
	for _, h := range hosts {
		if slices.Contains(core1, h) {
			core1Host = h
		}
	}
	if core1Host == "" {
		t.Fatalf("core-1 wasn't added: %v", hosts)
	}

	// Once polled, core-1's addresses are known, and a later scan still finds nothing new.
	err = db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
		for _, a := range core1 {
			if _, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs)
				SELECT tenant_id, id, 'ip_address', 'ipv4-address.' || $2, $2, jsonb_build_object('address', $2) FROM devices WHERE host = $1`, core1Host, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if again := scan(); !slices.Equal(again, hosts) {
		t.Fatalf("second scan changed the devices from %v to %v", hosts, again)
	}
}

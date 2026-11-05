package housekeeping

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

func TestCleanKeepsWhatStillMatters(t *testing.T) {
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
	defer pool.Close()
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, alert_rules, notification_channels, discovery_jobs, collectors CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	var old, recent time.Time
	old, recent = time.Now().AddDate(-11, 0, 0), time.Now()
	var tenant, device, rule string
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Acme'`).Scan(&tenant); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO devices (id, tenant_id, host, snmp_version, snmp_secret) VALUES (gen_random_uuid(), $1, '192.0.2.1', '2c', '\x00') RETURNING id::text`, tenant).Scan(&device); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, severity) VALUES ($1, 'r', 'device_down', 'warning') RETURNING id::text`, tenant).Scan(&rule); err != nil {
			return err
		}
		for _, at := range []time.Time{old, recent} {
			if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, 'good', 'x', $3)`, tenant, device, at); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, resolved_at)
				VALUES ($1, $2, $3, $4, 'resolved', 'warning', 'x', $5, $5)`, tenant, rule, device, at.String(), at); err != nil {
				return err
			}
		}
		// Firing for two years, and still not resolved, so it must stay.
		_, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at) VALUES ($1, $2, $3, 'open', 'firing', 'warning', 'x', $4)`, tenant, rule, device, old)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := Clean(ctx, pool, Default(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var events, resolved, firing, audit int
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM device_events), (SELECT count(*) FROM alerts WHERE state = 'resolved'), (SELECT count(*) FROM alerts WHERE state = 'firing'), (SELECT count(*) FROM audit_log WHERE action = 'user.create')`).
			Scan(&events, &resolved, &firing, &audit)
	})
	if err != nil {
		t.Fatal(err)
	}
	if events != 1 || resolved != 1 || firing != 1 {
		t.Fatalf("events=%d resolved=%d firing=%d", events, resolved, firing)
	}
}

func TestTenantsCanKeepHistoryForTheirOwnPeriod(t *testing.T) {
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
	defer pool.Close()
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users, devices, alert_rules CASCADE`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Short", "Standard"} {
		if err := auth.CreateUser(ctx, pool, name, strings.ToLower(name)+"-admin", "", "admin", "correct horse battery"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET event_retention_days = 30, alert_retention_days = 30 WHERE name = 'Short'`); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM tenants WHERE name IN ('Short', 'Standard')`)
	now := time.Now()
	count := func(name, table string) int {
		t.Helper()
		var n int
		err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` x JOIN tenants t ON t.id = x.tenant_id WHERE t.name = $1`, name).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		for _, name := range []string{"Short", "Standard"} {
			var tenant, device, rule string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1`, name).Scan(&tenant); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO devices (id, tenant_id, host, snmp_version, snmp_secret) VALUES (gen_random_uuid(), $1, $2, '2c', 'x'::bytea) RETURNING id::text`, tenant, "192.0.2."+map[string]string{"Short": "1", "Standard": "2"}[name]).Scan(&device); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO alert_rules (tenant_id, name, kind, severity) VALUES ($1, 'r', 'device_down', 'warning') RETURNING id::text`, tenant).Scan(&rule); err != nil {
				return err
			}
			// 60 days old: past Short's 30 days, and inside the default for Standard.
			at := now.AddDate(0, 0, -60)
			if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, 'good', 'x', $3), ($1, $2, 'good', 'recent', $4)`, tenant, device, at, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO alerts (tenant_id, rule_id, device_id, entity_key, state, severity, message, started_at, fired_at, resolved_at) VALUES ($1, $2, $3, 'a', 'resolved', 'warning', 'x', $4, $4, $4)`, tenant, rule, device, at); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := Clean(ctx, pool, Default(), now); err != nil {
		t.Fatal(err)
	}
	if got := count("Short", "device_events"); got != 1 {
		t.Errorf("Short events: %d", got)
	}
	if got := count("Short", "alerts"); got != 0 {
		t.Errorf("Short alerts: %d", got)
	}
	if got := count("Standard", "device_events"); got != 2 {
		t.Errorf("Standard events: %d", got)
	}
	if got := count("Standard", "alerts"); got != 1 {
		t.Errorf("Standard alerts: %d", got)
	}
}

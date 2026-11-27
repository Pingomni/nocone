package poller

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/portrule"
	"github.com/Pingomni/nocone/internal/snmp"
)

func TestPortRules(t *testing.T) {
	pool, store, box, user := setup(t)
	// Rules belong to the tenant, which outlives the devices setup clears, so clear them too.
	if _, err := pool.Exec(context.Background(), `TRUNCATE port_rules CASCADE`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d, err := store.Add(ctx, user, "", device.NewDevice{Host: "192.0.2.95", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	p := New(pool, box, &captureWriter{}, Options{})
	job := Job{ID: d.ID, TenantID: user.TenantID}
	at := time.Now()
	port := func(index, ifType int, name string) PortData {
		return PortData{Index: index, Name: name, Type: ifType, CounterBits: 64, PacketBits: 64, AdminUp: true, OperUp: true}
	}
	poll := func(ports ...PortData) {
		t.Helper()
		at = at.Add(time.Minute)
		if err := p.Apply(ctx, job, Result{DeviceID: d.ID, At: at, Status: "up", Data: &DeviceData{SysName: "r", UptimeSec: 1000, Ports: ports}}); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		name    string
		ignored bool
	}
	stored := func() []row {
		t.Helper()
		var out []row
		err := db.InTenant(ctx, pool, user.TenantID, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT name, ignored FROM ports WHERE device_id = $1 ORDER BY if_index`, d.ID)
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
				var x row
				return x, r.Scan(&x.name, &x.ignored)
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	inTenant := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := db.InTenant(ctx, pool, user.TenantID, fn); err != nil {
			t.Fatal(err)
		}
	}

	poll(port(1, 6, "ether1"), port(2, 135, "vlan10"), port(3, 24, "lo"))
	// A mute rule turns alerts off on the VLAN there is now; a skip rule removes the loopback.
	var muteID string
	inTenant(func(tx pgx.Tx) error {
		var n int
		var err error
		muteID, n, err = portrule.Add(ctx, tx, user, "", portrule.Rule{Action: portrule.Mute, NamePattern: "vlan*"})
		if err == nil && n != 1 {
			t.Errorf("mute changed %d ports", n)
		}
		if err != nil {
			return err
		}
		_, n, err = portrule.Add(ctx, tx, user, "", portrule.Rule{Action: portrule.Skip, Types: []int{24}})
		if err == nil && n != 1 {
			t.Errorf("skip changed %d ports", n)
		}
		return err
	})
	if got := stored(); !slices.Equal(got, []row{{"ether1", false}, {"vlan10", true}}) {
		t.Fatalf("after adding rules: %v", got)
	}

	// The next poll keeps the loopback out, and a new VLAN starts with its alerts off.
	poll(port(1, 6, "ether1"), port(2, 135, "vlan10"), port(3, 24, "lo"), port(4, 135, "vlan20"))
	if got := stored(); !slices.Equal(got, []row{{"ether1", false}, {"vlan10", true}, {"vlan20", true}}) {
		t.Fatalf("after a poll: %v", got)
	}

	// Turning alerts back on by hand stays, even though the rule matches.
	inTenant(func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ports SET ignored = false, ignored_by_rule = NULL WHERE name = 'vlan20' AND device_id = $1`, d.ID)
		return err
	})
	poll(port(1, 6, "ether1"), port(2, 135, "vlan10"), port(3, 24, "lo"), port(4, 135, "vlan20"))
	if got := stored(); got[2] != (row{"vlan20", false}) {
		t.Fatalf("a change by hand: %v", got)
	}

	// Deleting the mute rule turns alerts back on for the ports it turned off.
	inTenant(func(tx pgx.Tx) error { return portrule.Delete(ctx, tx, user, "", muteID) })
	if got := stored(); !slices.Equal(got, []row{{"ether1", false}, {"vlan10", false}, {"vlan20", false}}) {
		t.Fatalf("after deleting the rule: %v", got)
	}
}

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

func TestNormalMAC(t *testing.T) {
	for in, want := range map[string]string{"AA-BB-CC-DD-EE-FF": "aa:bb:cc:dd:ee:ff", "aabb.ccdd.eeff": "aa:bb:cc:dd:ee:ff", "aabbccddeeff": "aa:bb:cc:dd:ee:ff", " aa:bb:cc:dd:ee:ff ": "aa:bb:cc:dd:ee:ff"} {
		if got, ok := device.NormalMAC(in); !ok || got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	for _, in := range []string{"10.0.0.1", "aa:bb:cc", "printer", "gg:bb:cc:dd:ee:ff"} {
		if _, ok := device.NormalMAC(in); ok {
			t.Errorf("%q taken as a MAC", in)
		}
	}
}

func TestLocatingAHost(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	add := func(host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	core, access, router := add("192.0.2.141"), add("192.0.2.142"), add("192.0.2.143")
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	fdb := func(dev, key, mac, port string) {
		set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', $3, $3, $4)`, tenant, dev, key,
			map[string]string{"mac": mac, "port": port, "vlan": "10", "status": "learned"})
	}
	const host = "00:11:22:33:44:55"
	// The core switch sees the host behind its link to the access switch, among many others.
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, alias, admin_up, oper_up) VALUES ($1, $2, 1, 'xe-0/0/1', 'to access', true, true)`, tenant, core)
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'neighbour', 'lldp:1', 'access-sw', $3)`, tenant, core, map[string]string{"local_port": "xe-0/0/1"})
	fdb(core, "fdb:host", "00:11:22:33:44:55", "xe-0/0/1")
	for i := range 20 {
		fdb(core, fmt.Sprintf("fdb:o%d", i), fmt.Sprintf("00:00:00:00:01:%02x", i), "xe-0/0/1")
	}
	// The access switch has it alone on port 7.
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, alias, admin_up, oper_up, speed_bps) VALUES ($1, $2, 7, 'ge-0/0/7', 'Room 12', true, true, 1000000000)`, tenant, access)
	fdb(access, "fdb:host", "00:11:22:33:44:55", "ge-0/0/7")
	// The router knows its IP address.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'arp', 'arp:1', '10.0.10.25', $3)`, tenant, router,
		map[string]string{"address": "10.0.10.25", "mac": "00:11:22:33:44:55", "port": "vlan10", "type": "dynamic"})

	locate := func(q string) device.LocateResult {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/locate?q="+url.QueryEscape(q), "", admin)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", q, status, body)
		}
		var r device.LocateResult
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, q := range []string{"10.0.10.25", "0011.2233.4455", "00-11-22-33-44-55"} {
		r := locate(q)
		if len(r.Locations) != 1 {
			t.Fatalf("%s: %+v", q, r)
		}
		l := r.Locations[0]
		if l.MAC != host || l.Best == nil || l.Best.DeviceID != access || l.Best.Port != "ge-0/0/7" || l.Best.PortAlias != "Room 12" || l.Best.PortID == "" || !l.Best.Edge {
			t.Errorf("%s: best %+v", q, l.Best)
		}
		if len(l.Sightings) != 2 || l.Sightings[1].Neighbour != "access-sw" || l.Sightings[1].Edge || l.Sightings[1].MACsOnPort != 21 {
			t.Errorf("%s: sightings %+v", q, l.Sightings)
		}
		if len(l.Addresses) != 1 || l.Addresses[0] != "10.0.10.25" || len(l.ARP) != 1 || l.ARP[0].Interface != "vlan10" {
			t.Errorf("%s: addresses %+v %+v", q, l.Addresses, l.ARP)
		}
	}
	if r := locate("10.9.9.9"); r.Kind != "ip" || len(r.Locations) != 0 {
		t.Errorf("unknown: %+v", r)
	}
	if r := locate("nothing-called-this"); r.Kind != "name" || len(r.Locations) != 0 {
		t.Errorf("name: %+v", r)
	}
}

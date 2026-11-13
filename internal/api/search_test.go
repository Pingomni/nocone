package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// Search finds things by what people know them as, best match first, and never by a record's
// internals: looking for 712 once listed port-stack and duplex records that merely held that
// number somewhere inside.
func TestSearchFindsWhatWasMeant(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.151","display_name":"edge-712","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	var dev struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &dev)
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, port := range [][2]string{{"xe-0/0/1.712", "Cust: Bank"}, {"xe-0/0/7120", "spare"}, {"ae1", "uplink 17123"}, {"xe-0/0/2", "vlan 712 trunk"}} {
		set(`INSERT INTO ports (tenant_id, device_id, if_index, name, alias, mac) VALUES ($1, $2, $3, $4, $5, '00:1a:2b:3c:4d:5e')`, tenant, dev.ID, i+1, port[0], port[1])
	}
	entity := func(kind, key, name string, attrs map[string]string) {
		set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, $3, $4, $5, $6)`, tenant, dev.ID, kind, key, name, attrs)
	}
	// Records that hold 712 only inside, which nobody means when they search for it.
	entity("port_stack", "712.512", "712.512", map[string]string{"parent": "712", "child": "512"})
	entity("port_duplex", "781", "781", map[string]string{"port": "712"})
	entity("vlan", "712", "VLAN 712 customers", map[string]string{"vlan": "712", "name": "customers"})
	entity("vlan", "30", "VLAN 30 voice", map[string]string{"vlan": "30"})
	entity("arp", "a1", "198.51.100.7", map[string]string{"address": "198.51.100.7", "mac": "aa:bb:cc:dd:ee:07", "port": "ae1"})
	entity("fdb", "f1", "aa:bb:cc:dd:ee:07", map[string]string{"mac": "aa:bb:cc:dd:ee:07", "port": "ae1"})
	entity("inventory", "i1", "Routing Engine 0", map[string]string{"serial": "JN712AB99", "model": "RE-S-1800"})
	entity("bgp_peer", "b1", "203.0.113.9", map[string]string{"peer": "203.0.113.9", "remote_as": "64712"})

	find := func(q string) []device.SearchResult {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/search?q="+url.QueryEscape(q), "", admin)
		if status != http.StatusOK {
			t.Fatalf("search %q: %d %s", q, status, body)
		}
		var out []device.SearchResult
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	titles := func(results []device.SearchResult, kind string) []string {
		var out []string
		for _, r := range results {
			if r.Type == kind {
				out = append(out, r.Title)
			}
		}
		return out
	}
	has := func(list []string, want string) bool {
		for _, item := range list {
			if item == want {
				return true
			}
		}
		return false
	}

	found := find("712")
	for _, r := range found {
		if r.Type == "port stack" || r.Type == "port duplex" || r.Type == "port_stack" {
			t.Fatalf("an internal record was found: %+v", r)
		}
	}
	ports := titles(found, "port")
	// The sub-interface of VLAN 712 and the port described with it, not 7120 or 17123.
	if len(ports) != 2 || ports[0] != "xe-0/0/1.712" || !has(ports, "xe-0/0/2") {
		t.Fatalf("ports for 712 = %v", ports)
	}
	if vlans := titles(found, "vlan"); len(vlans) != 1 || vlans[0] != "VLAN 712 customers" {
		t.Fatalf("vlans for 712 = %v", vlans)
	}
	if devices := titles(found, "device"); len(devices) != 1 || devices[0] != "edge-712" {
		t.Fatalf("devices for 712 = %v", devices)
	}
	// A port opens on its own page.
	for _, r := range found {
		if r.Type == "port" && (r.Link == "" || r.DeviceID != dev.ID) {
			t.Fatalf("port link = %+v", r)
		}
	}

	// A MAC address is found however it is punctuated, once, and opens Find a host.
	for _, q := range []string{"aa:bb:cc:dd:ee:07", "AABB.CCDD.EE07", "aa-bb-cc-dd-ee-07", "ccddee07"} {
		hosts := 0
		for _, r := range find(q) {
			if r.Type == "seen host" {
				hosts++
				if r.Link != "/locate?q="+r.Title {
					t.Fatalf("%q: link %q", q, r.Link)
				}
			}
		}
		if hosts != 2 { // the address the MAC answers for, and the MAC by itself
			t.Fatalf("%q found %d hosts", q, hosts)
		}
	}
	if got := titles(find("001a.2b3c.4d5e"), "port"); len(got) != 4 {
		t.Fatalf("ports by MAC = %v", got)
	}

	// Serial numbers, AS numbers and descriptions are searched; an AS number only as a whole.
	if got := titles(find("JN712AB99"), "hardware"); len(got) != 1 || got[0] != "Routing Engine 0" {
		t.Fatalf("by serial = %v", got)
	}
	if got := titles(find("64712"), "routing peer"); len(got) != 1 {
		t.Fatalf("by AS number = %v", got)
	}
	if got := titles(find("6471"), "routing peer"); len(got) != 0 {
		t.Fatalf("part of an AS number matched: %v", got)
	}
	if got := titles(find("bank"), "port"); len(got) != 1 || got[0] != "xe-0/0/1.712" {
		t.Fatalf("by description = %v", got)
	}
	// A bridge domain has no description of its own that a device reports. The interface that
	// carries it has one, so searching for that finds the bridge domain and its other interface too.
	set(`UPDATE ports SET vlans = '[{"id":780,"tagged":true}]' WHERE device_id = $1 AND name IN ('ae10', 'xe-0/0/5')`, dev.ID)
	for i, port := range [][2]string{{"ae10", ""}, {"xe-0/0/5", ""}, {"ae10.812", "Cust:TS-Fibank-6400089"}, {"xe-0/0/5.812", ""}, {"xe-0/0/9.812", ""}, {"ae10.813", "Cust: Other"}} {
		set(`INSERT INTO ports (tenant_id, device_id, if_index, name, alias) VALUES ($1, $2, $3, $4, $5)`, tenant, dev.ID, 100+i, port[0], port[1])
	}
	set(`UPDATE ports SET vlans = '[{"id":780,"tagged":true}]' WHERE device_id = $1 AND name IN ('ae10', 'xe-0/0/5')`, dev.ID)
	entity("vlan", "780", "VLAN 780 BD812+780", map[string]string{"vlan": "780", "name": "BD812+780"})
	fibank := find("fibank")
	if got := titles(fibank, "vlan"); len(got) != 1 || got[0] != "VLAN 780 BD812+780" {
		t.Fatalf("the bridge domain by its interface's description = %v", got)
	}
	// The interface itself, then the other one in the same bridge domain: not xe-0/0/9.812, whose
	// port doesn't carry the VLAN, and not ae10.813, which is another customer's.
	if got := titles(fibank, "port"); len(got) != 2 || got[0] != "ae10.812" || got[1] != "xe-0/0/5.812" {
		t.Fatalf("interfaces for the description = %v", got)
	}
	for _, r := range fibank {
		if r.Type == "vlan" && !strings.Contains(r.Detail, "ae10.812") {
			t.Fatalf("the bridge domain doesn't say why it was found: %q", r.Detail)
		}
	}

	// What was typed is text, never a pattern.
	for _, q := range []string{"%", "_", `\`, "(", "[0-9]"} {
		if got := find(q); len(got) != 0 {
			t.Fatalf("%q matched %d things", q, len(got))
		}
	}
}

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ipam"
	"github.com/Pingomni/nocone/internal/problem"
)

func TestAddressPlan(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		// Only .1 and .9 answer.
		s.ipamProbe = func(_ context.Context, host string) (bool, time.Duration) {
			switch host {
			case "10.50.0.1", "10.50.0.9", "10.52.0.1", "10.52.0.15", "10.52.0.20":
				return true, time.Millisecond
			}
			return false, 0
		}
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	wipe := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM ipam_subnets; DELETE FROM ipam_sections; DELETE FROM ipam_vlans; DELETE FROM ipam_vrfs; DELETE FROM problems`)
			return err
		})
	}
	wipe()
	t.Cleanup(wipe)
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, reply)
		}
		return reply
	}
	idOf := func(reply string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(reply), &out); err != nil || out.ID == "" {
			t.Fatalf("no id in %s", reply)
		}
		return out.ID
	}
	section := idOf(send(http.MethodPost, "/ipam/sections", `{"name":"Customers"}`, 200))
	send(http.MethodPost, "/ipam/sections", `{"name":"Customers"}`, 400)
	vlan := idOf(send(http.MethodPost, "/ipam/vlans", `{"number":120,"name":"Office"}`, 200))
	send(http.MethodPost, "/ipam/vlans", `{"number":5000}`, 400)
	vrf := idOf(send(http.MethodPost, "/ipam/vrfs", `{"name":"mgmt","rd":"65000:1"}`, 200))

	addSubnet := func(cidr, extra string) string {
		t.Helper()
		return idOf(send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":%q,"section_id":%q,"threshold":90%s}`, cidr, section, extra), 200))
	}
	parent := addSubnet("10.50.0.0/16", ``)
	subnet := addSubnet("10.50.0.77/24", fmt.Sprintf(`,"vlan_id":%q,"description":"Office LAN"`, vlan)) // Any address inside it is accepted.
	get := func(id string) ipam.SubnetDetail {
		t.Helper()
		var d ipam.SubnetDetail
		if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+id, "", 200)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := get(subnet)
	if d.CIDR != "10.50.0.0/24" || d.Capacity != "254" || d.ParentID == nil || *d.ParentID != parent || d.VLANName != "Office" || d.NextFree != "10.50.0.1" {
		t.Fatalf("subnet: %+v", d)
	}
	// The same range is refused, unless it's in another routing table.
	send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.50.0.0/24","section_id":%q}`, section), 400)
	other := addSubnet("10.50.0.0/24", fmt.Sprintf(`,"vrf_id":%q`, vrf))
	send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"nonsense","section_id":%q}`, section), 400)
	send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.60.0.0/16","section_id":%q,"scan":true}`, section), 400) // Too big to scan.

	addAddr := func(address, extra string, want int) string {
		t.Helper()
		return send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":%q%s}`, subnet, address, extra), want)
	}
	first := idOf(addAddr("10.50.0.10", `,"hostname":"printer","owner":"Anna","mac":"AA-BB-CC-00-11-22","state":"reserved"`, 200))
	addAddr("10.50.0.10", ``, 400)  // Already recorded.
	addAddr("10.50.1.1", ``, 400)   // Outside it.
	addAddr("10.50.0.0", ``, 400)   // The network address.
	addAddr("10.50.0.255", ``, 400) // The broadcast address.
	addAddr("10.50.0.11", `,"state":"nope"`, 400)
	addAddr("10.50.0.11", `,"mac":"nope"`, 400)
	d = get(subnet)
	if len(d.Addresses) != 1 || d.Addresses[0].MAC != "aa:bb:cc:00:11:22" || d.Used != 0 || d.Reserved != 1 || d.Taken != "1" || d.FreeCount != "253" {
		t.Fatalf("after adding: %+v", d)
	}
	if len(d.Free) != 2 || d.Free[0].Last != "10.50.0.9" || d.Free[1].First != "10.50.0.11" {
		t.Fatalf("free: %+v", d.Free)
	}
	// Added through the parent, it still lands in the most specific subnet.
	send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.50.0.12"}`, parent), 200)
	if d = get(subnet); len(d.Addresses) != 2 {
		t.Fatalf("not filed in the smaller subnet: %+v", d.Addresses)
	}
	// The parent counts what's inside it, and treats the smaller subnet as taken.
	p := get(parent)
	if p.Used != 1 || p.Reserved != 1 || p.Taken != "255" || len(p.Children) != 1 || p.Children[0].ID != subnet || p.Free[0].First != "10.50.1.0" {
		t.Fatalf("parent: %+v", p)
	}
	// The other routing table isn't affected.
	if o := get(other); o.Used != 0 || len(o.Addresses) != 0 {
		t.Fatalf("other VRF: %+v", o)
	}

	// Next free: people asking at once get different addresses.
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]bool{}
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, reply := call(t, http.MethodPost, base+"/ipam/subnets/"+subnet+"/next", `{"hostname":"new"}`, admin)
			if status != 200 {
				t.Errorf("next: %d %s", status, reply)
				return
			}
			var out struct {
				Address string `json:"address"`
			}
			_ = json.Unmarshal([]byte(reply), &out)
			mu.Lock()
			got[out.Address] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(got) != 5 || !got["10.50.0.1"] || !got["10.50.0.5"] {
		t.Fatalf("handed out %v", got)
	}

	// A person's edit stands, and is in the history.
	send(http.MethodPut, "/ipam/addresses/"+first, `{"state":"active","hostname":"printer-2","owner":"Ben","mac":"aa:bb:cc:00:11:22"}`, 204)
	changes := send(http.MethodGet, "/ipam/subnets/"+subnet+"/changes", "", 200)
	for _, want := range []string{"ipam.subnet_add", "ipam.address_add", "ipam.address_reserve", "ipam.address_change", "10.50.0.10"} {
		if !strings.Contains(changes, want) {
			t.Errorf("history lacks %s: %s", want, changes)
		}
	}

	// A smaller subnet added later takes over its addresses.
	small := addSubnet("10.50.0.8/29", ``)
	if s := get(small); len(s.Addresses) != 2 {
		t.Fatalf("not moved: %+v", s.Addresses)
	}
	// Deleting it hands them back, so nothing someone wrote is lost.
	send(http.MethodDelete, "/ipam/subnets/"+small, "", 204)
	if d = get(subnet); len(d.Addresses) != 7 {
		t.Fatalf("lost addresses: %+v", d.Addresses)
	}

	// Discovery from what devices report.
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.131","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	device := idOf(body)
	entity := func(kind, key, name, attrs string) string {
		return fmt.Sprintf(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs, first_seen, last_seen) VALUES ('%s', '%s', '%s', '%s', '%s', '%s', now(), now());`, tenant, device, kind, key, name, attrs)
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, entity("ip_address", "ipv4-address:10.70.0.1", "10.70.0.1", `{"port":"irb.70","address":"10.70.0.1","netmask":"255.255.255.0"}`)+
			entity("ip_address", "ipv4-address:10.71.0.1", "10.71.0.1", `{"port":"p2p","address":"10.71.0.1","netmask":"255.255.255.252"}`)+
			entity("ip_address", "ipv4-address:127.0.0.1", "127.0.0.1", `{"port":"lo","address":"127.0.0.1","netmask":"255.0.0.0"}`)+
			// The newer table has no mask: it can only fill in a subnet that's known.
			entity("ip_address", "ip-address:1.4.10.70.0.2", "1.4.10.70.0.2", `{"port":"irb.70","type":"unicast"}`)+
			entity("ip_address", "ip-address:1.4.10.99.0.1", "1.4.10.99.0.1", `{"port":"x","type":"unicast"}`)+
			entity("arp", "arp:1", "10.70.0.50", `{"mac":"aa:aa:aa:00:00:50","port":"irb.70","type":"dynamic","address":"10.70.0.50"}`)+
			entity("arp", "arp:2", "10.70.0.51", `{"port":"irb.70","type":"invalid","address":"10.70.0.51"}`)+
			entity("arp", "arp:3", "10.50.0.10", `{"mac":"bb:bb:bb:00:00:10","port":"vlan120","type":"dynamic","address":"10.50.0.10"}`)+
			entity("vlan", "vlan:710", "VLAN 710", `{"name":"BD710","vlan":"710"}`)+
			entity("vrf", "vrf:cust", "cust-a", `{}`))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	store := ipam.NewStore(pool)
	for range 2 { // Running it twice changes nothing more.
		if _, err := store.Discover(ctx, tenant); err != nil {
			t.Fatal(err)
		}
	}
	var list []ipam.Subnet
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets", "", 200)), &list); err != nil {
		t.Fatal(err)
	}
	find := func(cidr string) *ipam.Subnet {
		for i := range list {
			if list[i].CIDR == cidr {
				return &list[i]
			}
		}
		return nil
	}
	found := find("10.70.0.0/24")
	if found == nil || found.Source != "discovered" || found.SectionName != ipam.DefaultSection || find("10.71.0.0/30") == nil {
		t.Fatalf("subnets: %+v", list)
	}
	if find("127.0.0.0/8") != nil || find("10.99.0.0/24") != nil {
		t.Fatalf("made a subnet it shouldn't: %+v", list)
	}
	d = get(found.ID)
	byAddress := map[string]ipam.Address{}
	for _, a := range d.Addresses {
		byAddress[a.Address] = a
	}
	own := byAddress["10.70.0.1"]
	if len(d.Addresses) != 3 || own.Port != "irb.70" || own.DeviceID == nil || *own.DeviceID != device || own.Source != "discovered" || own.LastSeen == nil {
		t.Fatalf("discovered: %+v", d.Addresses)
	}
	if a := byAddress["10.70.0.50"]; a.MAC != "aa:aa:aa:00:00:50" || !strings.Contains(a.SeenOn, "irb.70") {
		t.Fatalf("from ARP: %+v", a)
	}
	if _, ok := byAddress["10.70.0.51"]; ok {
		t.Fatal("kept an invalid ARP entry")
	}
	// What a person wrote survives what a device reports.
	d = get(subnet)
	for _, a := range d.Addresses {
		if a.Address == "10.50.0.10" && (a.Hostname != "printer-2" || a.Owner != "Ben" || a.MAC != "aa:bb:cc:00:11:22" || a.SeenOn == "") {
			t.Fatalf("overwrote a person's record: %+v", a)
		}
	}
	vlans := send(http.MethodGet, "/ipam/vlans", "", 200)
	if !strings.Contains(vlans, `"number":710`) || !strings.Contains(vlans, `"name":"BD710"`) || !strings.Contains(send(http.MethodGet, "/ipam/vrfs", "", 200), "cust-a") {
		t.Fatalf("VLANs and VRFs not found: %s", vlans)
	}

	// Scanning records what answers, and leaves the rest alone.
	scanID := addSubnet("10.50.0.0/28", ``)
	send(http.MethodPost, "/ipam/subnets/"+addSubnet("10.80.0.0/16", ``)+"/scan", "", 400)
	send(http.MethodPost, "/ipam/subnets/"+scanID+"/scan", "", 202)
	deadline := time.Now().Add(20 * time.Second)
	for get(scanID).LastScanAt == nil {
		if time.Now().After(deadline) {
			t.Fatal("scan didn't finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	s := get(scanID)
	if s.LastScanAlive == nil || *s.LastScanAlive != 2 || s.Scanning {
		t.Fatalf("scan: %+v", s.Subnet)
	}

	// Scanning a subnet files each host in the smallest subnet holding it, and counts it once.
	wide := addSubnet("10.52.0.0/24", ``)
	narrow := addSubnet("10.52.0.0/28", ``)
	send(http.MethodPost, "/ipam/subnets/"+wide+"/scan", "", 202)
	for get(wide).LastScanAt == nil {
		if time.Now().After(deadline) {
			t.Fatal("scan didn't finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if w, n := get(wide), get(narrow); len(w.Addresses) != 1 || w.Addresses[0].Address != "10.52.0.20" || len(n.Addresses) != 1 || n.Addresses[0].Address != "10.52.0.1" || w.Used != 2 {
		t.Fatalf("scan filing: wide %+v narrow %+v used %d", w.Addresses, n.Addresses, w.Used)
	}

	// Import keeps the good rows and says what was wrong with the others.
	importCSV := func(text string) ipam.ImportResult {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"csv": text})
		var out ipam.ImportResult
		if err := json.Unmarshal([]byte(send(http.MethodPost, "/ipam/import", string(body), 200)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	r := importCSV("cidr,section,description,vlan,vrf\n10.90.0.0/24,Imported net,Sales,300,\nbad,,,,\n10.90.0.0/24,,,,\n10.90.0.0/24,,,,blue\n")
	if r.Added != 2 || r.Skipped != 2 || len(r.Errors) != 2 || !strings.Contains(r.Errors[0], "Row 3") {
		t.Fatalf("import: %+v", r)
	}
	r = importCSV("address,hostname,mac,state\n10.90.0.5,sales-1,aa:bb:cc:dd:ee:ff,reserved\n10.90.0.5,,,\n10.200.0.1,,,\n10.90.0.6,,nope,\n")
	if r.Added != 1 || r.Skipped != 3 {
		t.Fatalf("addresses: %+v", r)
	}
	send(http.MethodPost, "/ipam/import", `{"csv":"nothing,useful\n"}`, 400)
	all := send(http.MethodGet, "/ipam/export.csv", "", 200)
	if !strings.HasPrefix(all, "cidr,section") || !strings.Contains(all, "10.90.0.0/24,Imported net,Sales,300,,") || !strings.Contains(all, "blue") {
		t.Fatalf("export: %s", all)
	}
	send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.50.0.20","hostname":"=cmd()"}`, subnet), 200)
	if rows := send(http.MethodGet, "/ipam/subnets/"+subnet+"/export.csv", "", 200); !strings.Contains(rows, "'=cmd()") {
		t.Fatalf("formula not made safe: %s", rows)
	}

	// Search finds the plan, and says where it opens.
	if found := send(http.MethodGet, "/search?q=printer-2", "", 200); !strings.Contains(found, "/ipam/subnets/") {
		t.Fatalf("search: %s", found)
	}

	// Problems reads the plan: a nearly full subnet.
	full := addSubnet("10.91.0.0/28", ``)
	for i := 1; i <= 13; i++ {
		send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.91.0.%d"}`, full, i), 200)
	}
	if _, err := problem.NewStore(pool).Scan(ctx, tenant, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if found := send(http.MethodGet, "/problems", "", 200); !strings.Contains(found, "ipam_full") || !strings.Contains(found, "10.91.0.0/28: 13 of 14 used") {
		t.Fatalf("problems: %s", found)
	}

	// An address conflict needs two devices to disagree, with one having resolved it.
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.132","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	second := idOf(body)
	arp := func(device, address, mac, kind, port string) string {
		return fmt.Sprintf(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs, first_seen, last_seen) VALUES ('%s', '%s', 'arp', 'arp:%s:%s', '%s', '{"mac":"%s","port":"%s","type":"%s","address":"%s"}', now(), now());`, tenant, device, port, address, address, mac, port, kind, address)
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE devices SET status = 'up'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, arp(device, "10.60.0.1", "aa:00:00:00:00:01", "static", "irb.1")+arp(second, "10.60.0.1", "aa:00:00:00:00:02", "static", "irb.1")+ // Configured on both.
			arp(device, "128.0.0.1", "02:00:00:00:00:04", "static", "em0.0")+arp(device, "128.0.0.1", "02:00:01:00:00:04", "static", "em1.0")+ // One router's internal links.
			arp(device, "10.60.0.2", "aa:00:00:00:00:01", "static", "irb.1")+arp(second, "10.60.0.2", "bb:00:00:00:00:02", "dynamic", "irb.1")) // A real disagreement.
		return err
	}); err != nil {
		t.Fatal(err)
	}
	later := time.Now()
	for range 2 {
		if _, err := problem.NewStore(pool).Scan(ctx, tenant, "", later); err != nil {
			t.Fatal(err)
		}
		later = later.Add(31 * time.Minute)
	}
	found2 := send(http.MethodGet, "/problems", "", 200)
	if !strings.Contains(found2, "ipam_conflict") || !strings.Contains(found2, "10.60.0.2:") || strings.Contains(found2, "10.60.0.1:") || strings.Contains(found2, "128.0.0.1:") {
		t.Fatalf("conflicts: %s", found2)
	}

	// A section with subnets stays until they've gone.
	send(http.MethodDelete, "/ipam/sections/"+section, "", 400)

	// A viewer can read but not change it.
	if err := auth.CreateUser(ctx, pool, "Acme", "ipam-viewer", "", "viewer", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "ipam-viewer", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/ipam/subnets", "", viewer); status != 200 {
		t.Fatalf("viewer read: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.50.0.14"}`, subnet), viewer); status != 403 {
		t.Fatalf("viewer write: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/ipam/subnets/"+subnet+"/scan", "", viewer); status != 403 {
		t.Fatalf("viewer scan: %d", status)
	}

	// Users limited to device groups see none of it, even by going to the database directly.
	scoped := db.WithDeviceScope(ctx, []string{"00000000-0000-0000-0000-000000000001"})
	if rows, err := store.Subnets(scoped, tenant); err != nil || len(rows) != 0 {
		t.Fatalf("scoped: %v %+v", err, rows)
	}

	// Another customer sees none of it.
	if err := auth.CreateUser(ctx, pool, "Other", "ipam-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other2 := signIn(t, srv.URL, "ipam-other", "correct horse battery")
	if status, body := call(t, http.MethodGet, base+"/ipam/subnets", "", other2); status != 200 || strings.Contains(body, "10.50") {
		t.Fatalf("other tenant list: %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/ipam/subnets/"+subnet, "", other2); status != 404 {
		t.Fatalf("other tenant read: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/ipam/addresses/"+first, "", other2); status != 404 {
		t.Fatalf("other tenant delete: %d", status)
	}
	if status, body := call(t, http.MethodGet, base+"/search?q=printer-2", "", other2); status != 200 || strings.Contains(body, "printer-2") {
		t.Fatalf("other tenant search: %d %s", status, body)
	}
}

func TestAddressPlanLinksAndFreeSpace(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	wipe := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM ipam_subnets; DELETE FROM ipam_sections; DELETE FROM ipam_vlans; DELETE FROM ipam_vrfs; DELETE FROM ipam_clients; DELETE FROM ipam_services; DELETE FROM ipam_fields`)
			return err
		})
	}
	wipe()
	t.Cleanup(wipe)
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, reply)
		}
		return reply
	}
	idOf := func(reply string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(reply), &out); err != nil || out.ID == "" {
			t.Fatalf("no id in %s", reply)
		}
		return out.ID
	}
	section := idOf(send(http.MethodPost, "/ipam/sections", `{"name":"Customers"}`, 200))
	client := idOf(send(http.MethodPost, "/ipam/clients", `{"name":"Acme","contact":"Anna","phone":"+355","email":"a@example.com"}`, 200))
	send(http.MethodPost, "/ipam/clients", `{"name":"Acme"}`, 400)
	send(http.MethodPost, "/ipam/clients", `{"name":""}`, 400)
	service := idOf(send(http.MethodPost, "/ipam/services", `{"name":"Internet 1G"}`, 200))
	vlan := idOf(send(http.MethodPost, "/ipam/vlans", fmt.Sprintf(`{"number":712,"name":"Acme","client_id":%q,"service_id":%q}`, client, service), 200))
	vrf := idOf(send(http.MethodPost, "/ipam/vrfs", fmt.Sprintf(`{"name":"acme-vrf","client_id":%q}`, client), 200))

	// A primary /24, a carved-out /26 for the client, and one address in the /24.
	primary := idOf(send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.40.0.0/24","section_id":%q,"threshold":90}`, section), 200))
	child := idOf(send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.40.0.64/26","section_id":%q,"threshold":90,"client_id":%q,"service_id":%q,"vlan_id":%q}`, section, client, service, vlan), 200))
	send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.40.0.1","state":"active"}`, primary), 200)
	send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.40.0.65","state":"active"}`, primary), 200) // Lands in the /26.
	reserved := idOf(send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.40.0.66","state":"reserved"}`, child), 200))

	var d ipam.SubnetDetail
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+primary, "", 200)), &d); err != nil {
		t.Fatal(err)
	}
	// Used is what's in use, reserved is held, taken also counts the /26 carved out, free is what's left.
	if d.Used != 2 || d.Reserved != 1 || d.Taken != "65" || d.FreeCount != "189" {
		t.Fatalf("use: used %d reserved %d taken %s free %s", d.Used, d.Reserved, d.Taken, d.FreeCount)
	}
	var space ipam.Space
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+primary+"/space?level=26", "", 200)), &space); err != nil {
		t.Fatal(err)
	}
	counts := map[int]string{}
	for _, l := range space.Levels {
		counts[l.Prefix] = l.Count
	}
	// Free: .0/32, .2/31, .4/30, .8/29, .16/28, .32/27, .128/25.
	if counts[25] != "1" || counts[26] != "2" || counts[27] != "5" || counts[32] != "189" || len(space.Levels) != 8 {
		t.Fatalf("levels: %+v", space.Levels)
	}
	if strings.Join(space.List, " ") != "10.40.0.128/26 10.40.0.192/26" {
		t.Fatalf("/26 list: %v", space.List)
	}
	if strings.Join(space.Blocks, " ") != "10.40.0.0/32 10.40.0.2/31 10.40.0.4/30 10.40.0.8/29 10.40.0.16/28 10.40.0.32/27 10.40.0.128/25" {
		t.Fatalf("blocks: %v", space.Blocks)
	}

	// Addresses follow their subnet's links unless they have their own.
	var c ipam.SubnetDetail
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Addresses[0].ClientName != "Acme" || c.Addresses[0].ServiceName != "Internet 1G" || c.Addresses[0].VLANNumber == nil || *c.Addresses[0].VLANNumber != 712 {
		t.Fatalf("inherited: %+v", c.Addresses[0])
	}
	other := idOf(send(http.MethodPost, "/ipam/clients", `{"name":"Bravo"}`, 200))
	send(http.MethodPut, "/ipam/addresses/"+reserved, fmt.Sprintf(`{"state":"reserved","client_id":%q,"vrf_id":%q}`, other, vrf), 204)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Addresses[1].ClientName != "Bravo" || c.Addresses[1].VRFName != "acme-vrf" {
		t.Fatalf("own links: %+v", c.Addresses[1])
	}
	// A link to something that doesn't exist is refused clearly.
	send(http.MethodPut, "/ipam/addresses/"+reserved, `{"state":"reserved","client_id":"00000000-0000-4000-8000-000000000009"}`, 400)

	// From a client, VLAN or VRF, everything linked to it.
	var linked ipam.Linked
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/linked/client/"+client, "", 200)), &linked); err != nil {
		t.Fatal(err)
	}
	if len(linked.Subnets) != 1 || linked.Subnets[0].ID != child || len(linked.VLANs) != 1 || len(linked.Addresses) != 1 || linked.Addresses[0].Address != "10.40.0.65" {
		t.Fatalf("client: %+v", linked)
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/linked/vlan/"+vlan, "", 200)), &linked); err != nil {
		t.Fatal(err)
	}
	if len(linked.Subnets) != 1 || len(linked.Addresses) != 2 {
		t.Fatalf("VLAN: %+v", linked)
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/linked/vrf/"+vrf, "", 200)), &linked); err != nil {
		t.Fatal(err)
	}
	if len(linked.Addresses) != 1 || linked.Addresses[0].Address != "10.40.0.66" {
		t.Fatalf("VRF: %+v", linked)
	}
	send(http.MethodGet, "/ipam/linked/sessions/"+vrf, "", 404)
	if !strings.Contains(send(http.MethodGet, "/ipam/clients", "", 200), `"subnets":1`) {
		t.Fatal("client counts")
	}

	// Custom fields: each kind is checked, and an unknown one is dropped.
	field := func(body string) string { return idOf(send(http.MethodPost, "/ipam/fields", body, 200)) }
	circuit := field(`{"applies_to":"subnet","name":"Circuit ID","kind":"text","required":true}`)
	speed := field(`{"applies_to":"subnet","name":"Speed","kind":"number"}`)
	tier := field(`{"applies_to":"subnet","name":"Tier","kind":"choice","choices":["Gold","Silver"]}`)
	until := field(`{"applies_to":"subnet","name":"Contract end","kind":"date"}`)
	doc := field(`{"applies_to":"subnet","name":"Docs","kind":"link"}`)
	send(http.MethodPost, "/ipam/fields", `{"applies_to":"subnet","name":"Tier","kind":"text"}`, 400)
	send(http.MethodPost, "/ipam/fields", `{"applies_to":"nothing","name":"X","kind":"text"}`, 400)
	send(http.MethodPost, "/ipam/fields", `{"applies_to":"subnet","name":"Y","kind":"choice"}`, 400)
	put := func(custom string, want int) {
		t.Helper()
		send(http.MethodPut, "/ipam/subnets/"+child, fmt.Sprintf(`{"section_id":%q,"threshold":90,"client_id":%q,"custom":%s}`, section, client, custom), want)
	}
	put(`{}`, 400) // The circuit is required.
	put(fmt.Sprintf(`{%q:"C1",%q:"fast"}`, circuit, speed), 400)
	put(fmt.Sprintf(`{%q:"C1",%q:"Bronze"}`, circuit, tier), 400)
	put(fmt.Sprintf(`{%q:"C1",%q:"soon"}`, circuit, until), 400)
	put(fmt.Sprintf(`{%q:"C1",%q:"javascript:alert(1)"}`, circuit, doc), 400)
	put(fmt.Sprintf(`{%q:"C1",%q:"1000",%q:"Gold",%q:"2027-01-31",%q:"https://example.com/c1","00000000-0000-4000-8000-000000000001":"dropped"}`, circuit, speed, tier, until, doc), 204)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Custom[circuit] != "C1" || c.Custom[tier] != "Gold" || len(c.Custom) != 5 {
		t.Fatalf("custom: %+v", c.Custom)
	}
	send(http.MethodDelete, "/ipam/fields/"+circuit, "", 204)

	// Resizing: it must still hold its addresses, and growing takes in what's now inside.
	resize := func(cidr string, want int) {
		t.Helper()
		send(http.MethodPut, "/ipam/subnets/"+child, fmt.Sprintf(`{"cidr":%q,"section_id":%q,"threshold":90}`, cidr, section), want)
	}
	resize("10.40.0.64/28", 204)
	resize("10.40.0.128/28", 400) // Its addresses would be outside.
	resize("10.40.0.0/26", 400)
	resize("10.40.0.0/24", 400) // That range already exists.
	resize("10.40.0.64/26", 204)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.CIDR != "10.40.0.64/26" || len(c.Addresses) != 2 {
		t.Fatalf("resized: %+v", c.Subnet)
	}
	// An address can be changed too, and moves to the subnet it now belongs in.
	send(http.MethodPut, "/ipam/addresses/"+reserved, `{"state":"reserved","address":"10.40.0.70"}`, 204)
	send(http.MethodPut, "/ipam/addresses/"+reserved, `{"state":"reserved","address":"10.40.1.1"}`, 400)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Addresses[1].Address != "10.40.0.70" {
		t.Fatalf("changed address: %+v", c.Addresses)
	}

	// Bulk: many at once.
	ids := []string{reserved, c.Addresses[0].ID}
	body, _ := json.Marshal(ipam.BulkChange{IDs: ids, Set: map[string]string{"client_id": other, "vlan_id": vlan, "state": "dhcp"}})
	if reply := send(http.MethodPost, "/ipam/addresses/bulk", string(body), 200); !strings.Contains(reply, `"changed":2`) {
		t.Fatalf("bulk: %s", reply)
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.Addresses[0].ClientName != "Bravo" || c.Addresses[0].State != "dhcp" || c.Addresses[1].ClientName != "Bravo" {
		t.Fatalf("after bulk: %+v", c.Addresses)
	}
	body, _ = json.Marshal(ipam.BulkChange{IDs: ids, Set: map[string]string{"client_id": ""}})
	send(http.MethodPost, "/ipam/addresses/bulk", string(body), 200)
	send(http.MethodPost, "/ipam/addresses/bulk", `{"ids":["not-an-id"],"set":{"state":"dhcp"}}`, 400)
	body, _ = json.Marshal(ipam.BulkChange{IDs: ids, Set: map[string]string{"state": "broken"}})
	send(http.MethodPost, "/ipam/addresses/bulk", string(body), 400)
	body, _ = json.Marshal(ipam.BulkChange{IDs: ids})
	send(http.MethodPost, "/ipam/addresses/bulk", string(body), 400)
	body, _ = json.Marshal(ipam.BulkChange{IDs: ids, Delete: true})
	if reply := send(http.MethodPost, "/ipam/addresses/bulk", string(body), 200); !strings.Contains(reply, `"changed":2`) {
		t.Fatalf("bulk delete: %s", reply)
	}

	// Deleting a client leaves its subnets, unlinked.
	send(http.MethodDelete, "/ipam/clients/"+client, "", 204)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+child, "", 200)), &c); err != nil {
		t.Fatal(err)
	}
	if c.ClientID != nil {
		t.Fatalf("still linked: %+v", c.Subnet)
	}

	// Discovery reads clients and VLANs from real-looking port descriptions.
	status, reply := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.141","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, reply)
	}
	device := idOf(reply)
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias) VALUES
			($1, $2, 1, 'ae10.712', 'Cust: Skrapar [1312] {internet 1G}'), ($1, $2, 2, 'irb.5', 'Tibo-ptp-BGP'), ($1, $2, 3, 'ae10.800', 'Cust: Edited [1]')`, tenant, device); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs, first_seen, last_seen) VALUES
			($1, $2, 'ip_address', 'ipv4-address:10.30.0.1', '10.30.0.1', '{"port":"ae10.712","address":"10.30.0.1","netmask":"255.255.255.252"}', now(), now()),
			($1, $2, 'ip_address', 'ipv4-address:10.31.0.1', '10.31.0.1', '{"port":"irb.5","address":"10.31.0.1","netmask":"255.255.255.252"}', now(), now()),
			($1, $2, 'ip_address', 'ipv4-address:10.32.0.1', '10.32.0.1', '{"port":"ae10.800","address":"10.32.0.1","netmask":"255.255.255.252"}', now(), now())`, tenant, device)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	store := ipam.NewStore(pool)
	if _, err := store.Discover(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	var list []ipam.Subnet
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets", "", 200)), &list); err != nil {
		t.Fatal(err)
	}
	find := func(cidr string) ipam.Subnet {
		t.Helper()
		for _, n := range list {
			if n.CIDR == cidr {
				return n
			}
		}
		t.Fatalf("no %s in %+v", cidr, list)
		return ipam.Subnet{}
	}
	skrapar := find("10.30.0.0/30")
	if skrapar.ClientName != "Skrapar" || skrapar.VLANNumber == nil || *skrapar.VLANNumber != 712 || skrapar.Description != "Cust: Skrapar [1312] {internet 1G}" {
		t.Fatalf("discovered links: %+v", skrapar)
	}
	if tibo := find("10.31.0.0/30"); tibo.ClientName != "" || tibo.Description != "Tibo-ptp-BGP" {
		t.Fatalf("named a client from no customer: %+v", tibo)
	}
	// Once someone edits a discovered subnet, discovery leaves it alone, even with a link cleared.
	edited := find("10.32.0.0/30")
	send(http.MethodPut, "/ipam/subnets/"+edited.ID, fmt.Sprintf(`{"section_id":%q,"threshold":90,"description":"Mine"}`, edited.SectionID), 204)
	if _, err := store.Discover(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets", "", 200)), &list); err != nil {
		t.Fatal(err)
	}
	if e := find("10.32.0.0/30"); e.Description != "Mine" || e.ClientID != nil || e.Source != "manual" {
		t.Fatalf("overwrote an edit: %+v", e)
	}
	// A client page shows the monitored ports that mention them.
	var skraparID string
	for _, row := range strings.Split(send(http.MethodGet, "/ipam/clients", "", 200), `{"id":"`)[1:] {
		if strings.Contains(row[:80], `"name":"Skrapar"`) {
			skraparID = row[:36]
		}
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/linked/client/"+skraparID, "", 200)), &linked); err != nil {
		t.Fatal(err)
	}
	if len(linked.Ports) != 1 || linked.Ports[0].Name != "ae10.712" || linked.Ports[0].DeviceID != device {
		t.Fatalf("ports: %+v", linked.Ports)
	}

	// Import with links, and search.
	if out := send(http.MethodPost, "/ipam/import", `{"csv":"cidr,client,service\n10.33.0.0/24,Imported Co,MPLS\n"}`, 200); !strings.Contains(out, `"added":1`) {
		t.Fatalf("import: %s", out)
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets", "", 200)), &list); err != nil {
		t.Fatal(err)
	}
	if n := find("10.33.0.0/24"); n.ClientName != "Imported Co" || n.ServiceName != "MPLS" {
		t.Fatalf("imported links: %+v", n)
	}
	if out := send(http.MethodGet, "/search?q=Skrapar", "", 200); !strings.Contains(out, "/ipam/clients/") {
		t.Fatalf("search: %s", out)
	}
	if out := send(http.MethodGet, "/search?q=712", "", 200); !strings.Contains(out, "/ipam/vlans/") {
		t.Fatalf("VLAN search: %s", out)
	}

	// A viewer reads but doesn't change, and another customer sees none of it.
	if err := auth.CreateUser(ctx, pool, "Acme", "links-viewer", "", "viewer", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "links-viewer", "correct horse battery")
	for _, path := range []string{"/ipam/clients", "/ipam/services", "/ipam/fields", "/ipam/addresses/bulk"} {
		if status, _ := call(t, http.MethodPost, base+path, `{"name":"x"}`, viewer); status != 403 {
			t.Fatalf("viewer %s: %d", path, status)
		}
	}
	if err := auth.CreateUser(ctx, pool, "Other", "links-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	stranger := signIn(t, srv.URL, "links-other", "correct horse battery")
	if status, body := call(t, http.MethodGet, base+"/ipam/clients", "", stranger); status != 200 || strings.Contains(body, "Skrapar") {
		t.Fatalf("other tenant clients: %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/ipam/subnets/"+primary+"/space", "", stranger); status != 404 {
		t.Fatalf("other tenant space: %d", status)
	}
	if status, body := call(t, http.MethodGet, base+"/ipam/linked/client/"+skraparID, "", stranger); status != 404 && !strings.Contains(body, `"addresses":[]`) {
		t.Fatalf("other tenant links: %d %s", status, body)
	}
	if status, _ := call(t, http.MethodDelete, base+"/ipam/clients/"+skraparID, "", stranger); status != 404 {
		t.Fatalf("other tenant delete: %d", status)
	}
	body, _ = json.Marshal(ipam.BulkChange{IDs: []string{c.ID}, Delete: true})
	if status, out := call(t, http.MethodPost, base+"/ipam/addresses/bulk", string(body), stranger); status != 200 || !strings.Contains(out, `"changed":0`) {
		t.Fatalf("other tenant bulk: %d %s", status, out)
	}
}

type planDNS struct{ *net.Resolver }

func (planDNS) LookupAddr(_ context.Context, addr string) ([]string, error) {
	switch addr {
	case "10.41.0.1":
		return []string{"router.example."}, nil
	case "10.41.0.2":
		return []string{"elsewhere.example."}, nil
	case "10.41.0.3":
		return nil, &net.DNSError{Err: "timeout", IsTimeout: true}
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

func (planDNS) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	switch host {
	case "router.example":
		return []net.IPAddr{{IP: net.ParseIP("10.41.0.1")}}, nil
	case "elsewhere.example":
		return []net.IPAddr{{IP: net.ParseIP("10.41.9.9")}}, nil
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

func TestLookingUpAddressesInThePlan(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		s.ipamResolver = planDNS{net.DefaultResolver}
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	wipe := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM ipam_subnets; DELETE FROM ipam_sections`)
			return err
		})
	}
	wipe()
	t.Cleanup(wipe)
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, reply)
		}
		return reply
	}
	id := func(reply string) string {
		t.Helper()
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(reply), &out); err != nil || out.ID == "" {
			t.Fatalf("no id in %s", reply)
		}
		return out.ID
	}
	section := id(send(http.MethodPost, "/ipam/sections", `{"name":"S"}`, 200))
	subnet := id(send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.41.0.0/24","section_id":%q,"threshold":90}`, section), 200))
	addresses := map[string]string{}
	for _, ip := range []string{"10.41.0.1", "10.41.0.2", "10.41.0.3", "10.41.0.4"} {
		addresses[ip] = id(send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":%q}`, subnet, ip), 200))
	}
	typed := id(send(http.MethodPost, "/ipam/addresses", fmt.Sprintf(`{"subnet_id":%q,"address":"10.41.0.5","hostname":"typed"}`, subnet), 200))
	_ = typed

	// The tool, for any address, whether it's recorded or not.
	var result ipam.LookupResult
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/lookup?q=10.41.0.1", "", 200)), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "match" || result.Names[0].Name != "router.example" {
		t.Fatalf("lookup: %+v", result)
	}
	send(http.MethodGet, "/ipam/lookup?q=not%20valid", "", 400)

	// A whole subnet, saved. The one that timed out isn't marked as having no name.
	if reply := send(http.MethodPost, "/ipam/subnets/"+subnet+"/dns", "", 200); !strings.Contains(reply, `"checked":4`) {
		t.Fatalf("subnet: %s", reply)
	}
	var d ipam.SubnetDetail
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/subnets/"+subnet, "", 200)), &d); err != nil {
		t.Fatal(err)
	}
	got := map[string]ipam.Address{}
	for _, a := range d.Addresses {
		got[a.Address] = a
	}
	if a := got["10.41.0.1"]; a.DNSName != "router.example" || a.DNSStatus != "match" || a.Hostname != "router.example" || a.DNSChecked == nil {
		t.Fatalf(".1: %+v", a)
	}
	if a := got["10.41.0.2"]; a.DNSName != "elsewhere.example" || a.DNSStatus != "mismatch" {
		t.Fatalf(".2: %+v", a)
	}
	if a := got["10.41.0.3"]; a.DNSStatus != "" || a.DNSChecked != nil {
		t.Fatalf(".3 timed out: %+v", a)
	}
	if a := got["10.41.0.4"]; a.DNSStatus != "none" || a.DNSChecked == nil {
		t.Fatalf(".4: %+v", a)
	}
	// Someone's hostname stays, even when DNS says otherwise or nothing.
	if a := got["10.41.0.5"]; a.Hostname != "typed" {
		t.Fatalf(".5: %+v", a)
	}
	// One address, on demand.
	send(http.MethodPost, "/ipam/addresses/"+addresses["10.41.0.1"]+"/dns", "", 200)
	send(http.MethodPost, "/ipam/addresses/00000000-0000-4000-8000-000000000009/dns", "", 404)
	// Search finds a DNS name.
	if out := send(http.MethodGet, "/search?q=elsewhere", "", 200); !strings.Contains(out, "10.41.0.2") {
		t.Fatalf("search: %s", out)
	}

	// A viewer can look up, but not choose the server or save anything.
	if err := auth.CreateUser(ctx, pool, "Acme", "dns-viewer", "", "viewer", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "dns-viewer", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/ipam/lookup?q=10.41.0.1", "", viewer); status != 200 {
		t.Fatalf("viewer lookup: %d", status)
	}
	if status, _ := call(t, http.MethodGet, base+"/ipam/lookup?q=10.41.0.1&server=8.8.8.8", "", viewer); status != 403 {
		t.Fatalf("viewer server: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/ipam/subnets/"+subnet+"/dns", "", viewer); status != 403 {
		t.Fatalf("viewer save: %d", status)
	}
	// Another customer can't check someone else's addresses.
	if err := auth.CreateUser(ctx, pool, "Other", "dns-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "dns-other", "correct horse battery")
	if status, _ := call(t, http.MethodPost, base+"/ipam/addresses/"+addresses["10.41.0.1"]+"/dns", "", other); status != 404 {
		t.Fatalf("other tenant: %d", status)
	}
}

func TestAddressCheckFindsQuietAndFullSpace(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	wipe := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM ipam_subnets; DELETE FROM ipam_sections`)
			return err
		})
	}
	wipe()
	t.Cleanup(wipe)
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, reply)
		}
		return reply
	}
	var section, subnet struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(send(http.MethodPost, "/ipam/sections", `{"name":"Check"}`, 200)), &section); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(send(http.MethodPost, "/ipam/subnets", fmt.Sprintf(`{"cidr":"10.60.0.0/28","section_id":%q,"threshold":25,"description":"Small office"}`, section.ID), 200)), &subnet); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{`{"address":"10.60.0.1","state":"active","hostname":"gw"}`, `{"address":"10.60.0.2","state":"active","hostname":"old-printer"}`, `{"address":"10.60.0.3","state":"reserved","hostname":"later"}`, `{"address":"10.60.0.4","state":"active","hostname":"new"}`} {
		send(http.MethodPost, "/ipam/addresses", strings.Replace(a, `{`, fmt.Sprintf(`{"subnet_id":%q,`, subnet.ID), 1), 200)
	}
	// The gateway was seen today; the printer last 40 days ago; the reserved one and "new" never, but
	// "new" was only just added.
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ipam_addresses SET last_seen = CASE host(address) WHEN '10.60.0.1' THEN now() WHEN '10.60.0.2' THEN now() - interval '40 days' END,
			created_at = CASE WHEN host(address) = '10.60.0.4' THEN now() ELSE now() - interval '90 days' END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var check struct {
		Quiet []struct {
			Hostname string `json:"hostname"`
		} `json:"quiet"`
		Full []struct {
			CIDR    string  `json:"cidr"`
			Used    int     `json:"used"`
			Percent float64 `json:"percent"`
		} `json:"full"`
		Conflicts []any `json:"conflicts"`
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/check", "", 200)), &check); err != nil {
		t.Fatal(err)
	}
	if len(check.Quiet) != 1 || check.Quiet[0].Hostname != "old-printer" {
		t.Errorf("quiet after 30 days: %+v", check.Quiet)
	}
	// 4 of 14 usable is past its 25% warning.
	if len(check.Full) != 1 || check.Full[0].CIDR != "10.60.0.0/28" || check.Full[0].Used != 4 {
		t.Errorf("full: %+v", check.Full)
	}
	if check.Conflicts == nil {
		t.Error("conflicts should be a list, even when empty")
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/ipam/check?days=50", "", 200)), &check); err != nil || len(check.Quiet) != 0 {
		t.Errorf("quiet after 50 days: %+v %v", check.Quiet, err)
	}
}

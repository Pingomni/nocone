package api

import (
	"context"
	"encoding/json"
	"fmt"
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
			return host == "10.50.0.1" || host == "10.50.0.9", time.Millisecond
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
	addAddr("10.50.0.10", ``, 400)   // Already recorded.
	addAddr("10.50.1.1", ``, 400)    // Outside it.
	addAddr("10.50.0.0", ``, 400)    // The network address.
	addAddr("10.50.0.255", ``, 400)  // The broadcast address.
	addAddr("10.50.0.11", `,"state":"nope"`, 400)
	addAddr("10.50.0.11", `,"mac":"nope"`, 400)
	d = get(subnet)
	if len(d.Addresses) != 1 || d.Addresses[0].MAC != "aa:bb:cc:00:11:22" || d.Used != 1 {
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
	if p.Used != 2 || len(p.Children) != 1 || p.Children[0].ID != subnet || p.Free[0].First != "10.50.1.0" {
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

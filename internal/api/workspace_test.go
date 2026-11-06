package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/workspace"
)

// A customer's workspace follows its IPs to the switch ports they're plugged into, and adds the
// ports that carry its VLANs and the devices and ports someone gave it.
func TestWorkspaceFollowsTheChain(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	set := func(query string, args ...any) string {
		t.Helper()
		var id string
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, query+` RETURNING id::text`, args...).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		return id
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
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM ipam_subnets WHERE cidr = '198.51.100.0/24'; DELETE FROM ipam_vlans WHERE number = 310; DELETE FROM ipam_clients WHERE name = 'Bank of Tests'; DELETE FROM ipam_sections WHERE name = 'Workspace test'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	access, core, spare := add("192.0.2.151"), add("192.0.2.152"), add("192.0.2.153")
	client := set(`INSERT INTO ipam_clients (tenant_id, name) VALUES ($1, 'Bank of Tests')`, tenant)
	vlan := set(`INSERT INTO ipam_vlans (tenant_id, number, name, client_id) VALUES ($1, 310, 'bank', $2)`, tenant, client)
	section := set(`INSERT INTO ipam_sections (tenant_id, name) VALUES ($1, 'Workspace test')`, tenant)
	subnet := set(`INSERT INTO ipam_subnets (tenant_id, section_id, cidr, client_id, vlan_id) VALUES ($1, $2, '198.51.100.0/24', $3, $4)`, tenant, section, client, vlan)
	set(`INSERT INTO ipam_addresses (tenant_id, subnet_id, address, hostname, mac) VALUES ($1, $2, '198.51.100.10', 'teller-1', '00:aa:bb:cc:dd:01')`, tenant, subnet)
	set(`INSERT INTO ipam_addresses (tenant_id, subnet_id, address) VALUES ($1, $2, '198.51.100.11')`, tenant, subnet)
	// The router resolved the second IP; the access switch has both alone on their own ports.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'arp', 'arp:11', 'arp', $3)`, tenant, core, map[string]string{"address": "198.51.100.11", "mac": "00:AA:BB:CC:DD:02"})
	edge := set(`INSERT INTO ports (tenant_id, device_id, if_index, name, admin_up, oper_up, pvid) VALUES ($1, $2, 3, 'ge-0/0/3', true, true, 310)`, tenant, access)
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, admin_up, oper_up, pvid) VALUES ($1, $2, 4, 'ge-0/0/4', true, false, 310)`, tenant, access)
	trunk := set(`INSERT INTO ports (tenant_id, device_id, if_index, name, admin_up, oper_up, trunk, vlans) VALUES ($1, $2, 1, 'xe-0/0/1', true, true, true, '[{"id":1,"tagged":false},{"id":310,"tagged":true}]')`, tenant, core)
	unrelated := set(`INSERT INTO ports (tenant_id, device_id, if_index, name, admin_up, oper_up, pvid) VALUES ($1, $2, 9, 'ge-0/0/9', true, true, 20)`, tenant, spare)
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', 'fdb:1', 'fdb', $3)`, tenant, access, map[string]string{"mac": "00:aa:bb:cc:dd:01", "port": "ge-0/0/3", "vlan": "310"})
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', 'fdb:2', 'fdb', $3)`, tenant, access, map[string]string{"mac": "00:aa:bb:cc:dd:02", "port": "ge-0/0/4", "vlan": "310"})
	set(`INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, first_seen, last_seen, opened_at) VALUES ($1, $2, 'k1', 'test', 'serious', 'open', 'Port ge-0/0/4 is down', now(), now(), now())`, tenant, access)

	read := func() workspace.Workspace {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/ipam/clients/"+client+"/workspace", "", admin)
		if status != http.StatusOK {
			t.Fatalf("workspace %d %s", status, body)
		}
		var w workspace.Workspace
		if err := json.Unmarshal([]byte(body), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := read()
	if len(w.Hosts) != 2 || w.Hosts[0].Port != "ge-0/0/3" || w.Hosts[1].MAC != "00:aa:bb:cc:dd:02" || w.Hosts[1].Port != "ge-0/0/4" {
		t.Fatalf("chain: %+v", w.Hosts)
	}
	has := func(ports []workspace.Port, id string) bool {
		for _, p := range ports {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if !has(w.Ports, edge) || !has(w.Ports, trunk) || has(w.Ports, unrelated) {
		t.Fatalf("ports: %+v", w.Ports)
	}
	if len(w.VLANs) != 1 || w.VLANs[0].Trunks != 1 || w.VLANs[0].Access != 2 || w.VLANs[0].Devices != 2 {
		t.Fatalf("vlans: %+v", w.VLANs)
	}
	if len(w.Problems) != 1 || len(w.Devices) != 2 {
		t.Fatalf("problems %+v devices %+v", w.Problems, w.Devices)
	}

	// Giving it a device and a port, then taking them back.
	if status, body := call(t, http.MethodPut, base+"/ipam/clients/"+client+"/devices/"+spare, "", admin); status != http.StatusNoContent {
		t.Fatalf("assign device %d %s", status, body)
	}
	if status, body := call(t, http.MethodPut, base+"/ipam/clients/"+client+"/ports/"+unrelated, "", admin); status != http.StatusNoContent {
		t.Fatalf("assign port %d %s", status, body)
	}
	w = read()
	if len(w.Devices) != 3 || !has(w.Ports, unrelated) {
		t.Fatalf("after assigning: %+v %+v", w.Devices, w.Ports)
	}
	for _, d := range w.Devices {
		if d.ID == spare && !d.Assigned {
			t.Errorf("spare not marked as given: %+v", d)
		}
	}
	call(t, http.MethodDelete, base+"/ipam/clients/"+client+"/devices/"+spare, "", admin)
	call(t, http.MethodDelete, base+"/ipam/clients/"+client+"/ports/"+unrelated, "", admin)
	if w = read(); len(w.Devices) != 2 || has(w.Ports, unrelated) {
		t.Fatalf("after taking back: %+v", w.Devices)
	}
	if status, _ := call(t, http.MethodPut, base+"/ipam/clients/"+client+"/devices/00000000-0000-0000-0000-000000000000", "", admin); status != http.StatusNotFound {
		t.Errorf("a missing device gave %d", status)
	}
}

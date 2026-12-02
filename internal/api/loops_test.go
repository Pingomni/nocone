package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/problem"
)

// The loop checks read ports, counters, MAC address moves, LLDP, syslog and traps from the database.
func TestLoopsAreFoundFromWhatIsStored(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM problems`)
			return err
		})
	})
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
	sw, sw2, router, quiet := add("192.0.2.131"), add("192.0.2.132"), add("192.0.2.133"), add("192.0.2.134")
	now := time.Now()
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`UPDATE devices SET status = 'up'`)
	// The switch: a storm on one port, addresses moving between two, and its own LLDP heard back.
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, mac, admin_up, oper_up, in_ucast_rate, in_bcast_rate, in_mcast_rate)
		VALUES ($1, $2, 3, 'ether3', 'AA:BB:CC:00:00:03', true, true, 1000, 25000, 4000), ($1, $2, 5, 'ether5', 'aa:bb:cc:00:00:05', true, true, 1000, 10, 10)`, tenant, sw)
	for i, mac := range []string{"01", "02", "03", "04", "05", "06", "07", "08", "09", "10", "11", "12"} {
		set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', $3, $3, $4)`, tenant, sw, "fdb-qbridge:"+mac,
			map[string]string{"mac": "00:00:00:00:00:" + mac, "port": "ether5", "moved_from": "ether3", "moved_at": now.Add(-time.Duration(i) * time.Minute).UTC().Format(time.RFC3339)})
	}
	// An old move doesn't count.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', 'fdb-qbridge:old', 'old', $3)`, tenant, sw,
		map[string]string{"port": "ether1", "moved_from": "ether2", "moved_at": now.Add(-50 * time.Minute).UTC().Format(time.RFC3339)})
	// One whose new port has no name must not stop the scan.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'fdb', 'fdb-qbridge:noport', 'noport', $3)`, tenant, sw,
		map[string]string{"moved_from": "ether2", "moved_at": now.UTC().Format(time.RFC3339)})
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'neighbour', 'lldp:1', 'sw', $3)`, tenant, sw,
		map[string]string{"local_port": "ether3", "remote_port": "ether5", "remote_chassis": "aa:bb:cc:00:00:05"})
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, value, last_seen) VALUES ($1, $2, 'stp', 'stp-topology', 'Topology changes', 4, now())`, tenant, sw)
	for _, at := range []time.Time{now.Add(-time.Hour), now} {
		if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			return ingest.EnsurePartition(ctx, tx, at.UTC().Format("20060102"), at.UTC())
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`INSERT INTO syslog_messages (tenant_id, device_id, source, facility, severity, message, at) VALUES
		($1, $2, 'x', 1, 4, 'bridge1: bridge port received packet with own address as source address, probably loop', $3),
		($1, $2, 'x', 1, 4, 'user admin logged in', $3),
		($1, $2, 'x', 1, 4, 'ether9: loop detected', $4)`, tenant, sw, now.Add(-time.Minute), now.Add(-time.Hour))
	set(`INSERT INTO snmp_traps (tenant_id, device_id, source, trap_oid, at) VALUES ($1, $2, 'x', '1.3.6.1.2.1.17.0.2', $3), ($1, $2, 'x', '1.3.6.1.2.1.17.0.2', $3), ($1, $2, 'x', '1.3.6.1.2.1.17.0.2', $3)`, tenant, sw, now.Add(-time.Minute))
	// The second switch is flooded too.
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, admin_up, oper_up, in_bcast_rate) VALUES ($1, $2, 1, 'Gi0/1', true, true, 30000)`, tenant, sw2)
	// The router drops packets that ran out of time to live.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, value, last_seen) VALUES
		($1, $2, 'netstat', 'netstat-ip-header-errors', 'IP header errors', 3000, now()),
		($1, $2, 'netstat', 'netstat-ip-in', 'IP packets in', 50000, now()),
		($1, $2, 'netstat', 'netstat-icmp-time-exceeded', 'ICMP time exceeded sent', 10, now())`, tenant, router)
	// A quiet device with readings that don't matter.
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, value, last_seen) VALUES ($1, $2, 'netstat', 'netstat-ip-header-errors', 'IP header errors', 1, now())`, tenant, quiet)

	store := problem.NewStore(pool)
	for _, after := range []time.Duration{0, 6 * time.Minute} {
		if _, err := store.Scan(ctx, tenant, "", now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	status, body := call(t, http.MethodGet, base+"/problems", "", admin)
	if status != http.StatusOK {
		t.Fatalf("%d %s", status, body)
	}
	var list []problem.Problem
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	found := map[string]problem.Problem{}
	for _, p := range list {
		key := p.Kind
		if p.DeviceID != nil {
			key += ":" + *p.DeviceID
		}
		found[key] = p
	}
	l2 := found["l2_loop:"+sw]
	evidence := strings.Join(l2.Evidence, "|")
	for _, want := range []string{"ether3 is cabled to this device's own port ether5", "ether3: 25 k broadcast", "12 MAC addresses moved from ether3 to ether5", "1 syslog message about loops", "Syslog: bridge1", "3 spanning tree topology change traps", "topology changing 4.0 times a minute"} {
		if !strings.Contains(evidence, want) {
			t.Errorf("switch evidence lacks %q: %s", want, evidence)
		}
	}
	if l2.Severity != "critical" || strings.Contains(evidence, "ether9") || strings.Contains(evidence, "ether1 ") {
		t.Errorf("switch: %+v", l2)
	}
	if p := found["l2_loop:"+sw2]; p.Severity != "serious" {
		t.Errorf("second switch: %+v", p)
	}
	if p := found["l2_loop_network"]; p.Severity != "critical" || len(p.Evidence) != 2 {
		t.Errorf("network: %+v", p)
	}
	if p := found["l3_loop:"+router]; p.Severity != "critical" || !strings.Contains(strings.Join(p.Evidence, "|"), "6.0% of packets in") {
		t.Errorf("router: %+v", p)
	}
	for key := range found {
		if strings.HasSuffix(key, quiet) {
			t.Errorf("quiet device: %s", key)
		}
	}
	if len(found) != 4 {
		t.Errorf("found %d problems: %v", len(found), list)
	}

	// Each loop also raises an alert, so it's notified, including the one that belongs to no device.
	// The test server evaluates too, and only one evaluator runs at a time, so try until one has.
	if status, body := call(t, http.MethodPost, base+"/alert-rules", `{"name":"Network loop","kind":"loop_detected","for_seconds":0,"severity":"critical","enabled":true}`, admin); status != http.StatusCreated {
		t.Fatalf("rule %d %s", status, body)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM alert_rules WHERE kind = 'loop_detected' AND name = 'Network loop'`)
			return err
		})
	})
	engine := alert.NewEngine(pool)
	loops := map[string]string{}
	for try := 0; try < 50 && len(loops) < 4; try++ {
		if err := engine.Evaluate(ctx, now.Add(6*time.Minute)); err != nil {
			t.Fatal(err)
		}
		var alerts []struct {
			Rule     string `json:"rule_name"`
			DeviceID string `json:"device_id"`
			Severity string `json:"severity"`
			State    string `json:"state"`
			Message  string `json:"message"`
		}
		status, body = call(t, http.MethodGet, base+"/alerts", "", admin)
		if err := json.Unmarshal([]byte(body), &alerts); status != http.StatusOK || err != nil {
			t.Fatalf("alerts %d %s", status, body)
		}
		for _, a := range alerts {
			if a.Rule == "Network loop" && a.State == "firing" && a.Severity == "critical" {
				loops[a.DeviceID] = a.Message
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(loops) != 4 || !strings.HasPrefix(loops[sw], "Switching loop on ") || !strings.HasPrefix(loops[""], "A switching loop is flooding 2 devices") {
		t.Errorf("loop alerts: %+v", loops)
	}
}

// A monitored device's own address, answered in another router's ARP table by a MAC address it doesn't
// have, is found; the device's own MAC and a VRRP address aren't.
func TestStolenAddressesAreFound(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM problems`)
			return err
		})
	})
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
	owner, router := add("192.0.2.161"), add("192.0.2.162")
	set := func(query string, args ...any) {
		t.Helper()
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(`UPDATE devices SET status = 'up'`)
	set(`INSERT INTO ports (tenant_id, device_id, if_index, name, mac) VALUES ($1, $2, 40, 'BD40', '70:7D:B9:BB:17:BF')`, tenant, owner)
	set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES
		($1, $2, 'ip_address', 'ip-address:1.4.198.51.100.226', '1.4.198.51.100.226', '{"port":"BD40"}'),
		($1, $2, 'ip_address', 'ipv4-address:198.51.100.230', '198.51.100.230', '{"port":"BD40"}'),
		($1, $2, 'ip_address', 'ipv4-address:198.51.100.231', '198.51.100.231', '{"port":"BD40"}')`, tenant, owner)
	arp := func(key, address, mac string) {
		set(`INSERT INTO entities (tenant_id, device_id, kind, key, name, attrs) VALUES ($1, $2, 'arp', $3, $4, $5)`, tenant, router, key, address,
			map[string]string{"address": address, "mac": mac, "type": "dynamic", "port": "irb.40"})
	}
	arp("arp:1", "198.51.100.226", "00:0c:29:70:6d:aa") // someone else
	arp("arp:2", "198.51.100.230", "70:7d:b9:bb:17:bf") // the owner itself
	arp("arp:3", "198.51.100.231", "00:00:5e:00:01:28") // VRRP
	for i := range 3 {
		set(`INSERT INTO device_events (tenant_id, device_id, severity, message, at) VALUES ($1, $2, 'warning', $3, now() - make_interval(mins => $4))`, tenant, router,
			"MAC changed: 198.51.100.240: aa:aa:aa:aa:aa:aa to bb:bb:bb:bb:bb:bb", i*5)
	}
	store := problem.NewStore(pool)
	now := time.Now()
	for _, after := range []time.Duration{0, 11 * time.Minute} {
		if _, err := store.Scan(ctx, tenant, "", now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	status, body := call(t, http.MethodGet, base+"/problems", "", admin)
	var list []problem.Problem
	if err := json.Unmarshal([]byte(body), &list); status != http.StatusOK || err != nil {
		t.Fatalf("%d %s", status, body)
	}
	var found []string
	for _, p := range list {
		found = append(found, p.Kind+": "+strings.Join(p.Evidence, "; "))
	}
	all := strings.Join(found, "\n")
	if len(list) != 2 || !strings.Contains(all, "address_stolen: 198.51.100.226 (BD40) is answered by 00:0c:29:70:6d:aa, seen by 192.0.2.162") || !strings.Contains(all, "arp_flap: 3 changes in the last hour") {
		t.Fatalf("found:\n%s", all)
	}
}

package mitigate

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/bgp"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/flow"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

type fixture struct {
	pool *pgxpool.Pool
	user auth.User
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
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM ddos_mitigations; DELETE FROM bgp_peers; DELETE FROM ddos_mitigation_settings; DELETE FROM ddos_events; DELETE FROM ddos_settings`)
		return err
	}); err != nil {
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
	if err := auth.CreateUser(ctx, pool, "Acme", "admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	user, _, err := svc.Login(ctx, "admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	// A monitored router whose own address is inside the tenant's networks.
	if _, err := device.NewStore(pool, box).Add(ctx, user, "", device.NewDevice{Host: "203.0.113.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}}); err != nil {
		t.Fatal(err)
	}
	return fixture{pool, user}
}

func (f fixture) in(t *testing.T, fn func(tx pgx.Tx) error) error {
	t.Helper()
	return db.InTenant(context.Background(), f.pool, f.user.TenantID, fn)
}

func (f fixture) must(t *testing.T, fn func(tx pgx.Tx) error) {
	t.Helper()
	if err := f.in(t, fn); err != nil {
		t.Fatal(err)
	}
}

// fakeRouter accepts BGP sessions and keeps the routes it currently holds.
type fakeRouter struct {
	listener net.Listener
	mu       sync.Mutex
	routes   map[string]bool
	sessions int
}

func bgpMessage(kind byte, body []byte) []byte {
	out := bytes.Repeat([]byte{0xff}, 16)
	out = binary.BigEndian.AppendUint16(out, uint16(19+len(body)))
	return append(append(out, kind), body...)
}

func startFakeRouter(t *testing.T) *fakeRouter {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{listener: listener, routes: map[string]bool{}}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go r.serve(conn)
		}
	}()
	return r
}

func (r *fakeRouter) serve(conn net.Conn) {
	defer conn.Close()
	read := func() (byte, []byte, error) {
		header := make([]byte, 19)
		if _, err := io.ReadFull(conn, header); err != nil {
			return 0, nil, err
		}
		body := make([]byte, int(binary.BigEndian.Uint16(header[16:]))-19)
		_, err := io.ReadFull(conn, body)
		return header[18], body, err
	}
	if kind, _, err := read(); err != nil || kind != 1 {
		return
	}
	r.mu.Lock()
	r.sessions++
	r.mu.Unlock()
	// AS 65001, hold 30 s, no capabilities.
	_, _ = conn.Write(bgpMessage(1, []byte{4, 0xfd, 0xe9, 0, 30, 198, 51, 100, 1, 0}))
	_, _ = conn.Write(bgpMessage(4, nil))
	mine := map[string]bool{}
	defer func() {
		// A router drops what a neighbour announced when the session ends.
		r.mu.Lock()
		for route := range mine {
			delete(r.routes, route)
		}
		r.mu.Unlock()
	}()
	for {
		kind, body, err := read()
		if err != nil || kind == 3 {
			return
		}
		if kind != 2 {
			continue
		}
		withdrawnLen := int(binary.BigEndian.Uint16(body))
		withdrawn := body[2 : 2+withdrawnLen]
		attrLen := int(binary.BigEndian.Uint16(body[2+withdrawnLen:]))
		reach := body[4+withdrawnLen+attrLen:]
		hosts := func(b []byte) (out []string) {
			for len(b) >= 5 && b[0] == 32 {
				out = append(out, net.IP(b[1:5]).String())
				b = b[5:]
			}
			return out
		}
		r.mu.Lock()
		for _, h := range hosts(withdrawn) {
			delete(r.routes, h)
			delete(mine, h)
		}
		for _, h := range hosts(reach) {
			// The blackhole community must be on every route.
			if !bytes.Contains(body, []byte{0xff, 0xff, 0x02, 0x9a}) {
				h += " (no blackhole community)"
			}
			r.routes[h] = true
			mine[h] = true
		}
		r.mu.Unlock()
	}
}

func (r *fakeRouter) holds() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for route := range r.routes {
		out = append(out, route)
	}
	return strings.Join(sorted(out), " ")
}

func sorted(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}

func (f fixture) attack(t *testing.T, target string) {
	t.Helper()
	f.must(t, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO ddos_events (tenant_id, source, target, vector, summary) VALUES ($1, 'flow', $2, 'UDP flood', 'Possible DDoS on ' || $2)`, f.user.TenantID, target)
		return err
	})
}

func (f fixture) states(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	f.must(t, func(tx pgx.Tx) error {
		list, err := Mitigations(context.Background(), tx, 100)
		for _, m := range list {
			out[m.Target] += m.State
			if m.Reason != "" {
				out[m.Target] += " (" + m.Reason + ")"
			}
			out[m.Target] += "; "
		}
		return err
	})
	return out
}

func TestBlackholingFromAttackToRouterAndBack(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	router := startFakeRouter(t)
	host, portText, _ := net.SplitHostPort(router.listener.Addr().String())
	var port int
	fmt.Sscan(portText, &port)
	manager := NewManager(f.pool)
	manager.Dial = func(string) bgp.Dialer { return (&net.Dialer{}).DialContext }
	t.Cleanup(manager.Close)
	start := time.Now()
	reconcile := func(at time.Time) {
		t.Helper()
		if err := manager.Reconcile(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	var form auth.FormError

	// Out of the box it is off: an attack changes nothing, and nobody can blackhole by hand.
	f.attack(t, "203.0.113.10")
	reconcile(start)
	if got := f.states(t); len(got) != 0 {
		t.Fatalf("off, yet %v", got)
	}
	if err := f.in(t, func(tx pgx.Tx) error { _, err := Start(ctx, tx, f.user, "", "203.0.113.10", 0); return err }); !errors.As(err, &form) || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("blackholed while off: %v", err)
	}

	for name, bad := range map[string]Settings{
		"a mode":        {Mode: "always", Minutes: 60, MaxActive: 5, Communities: "65535:666", NextHop: "192.0.2.1", NextHop6: "100::1"},
		"no community":  {Mode: "auto", Minutes: 60, MaxActive: 5, NextHop: "192.0.2.1", NextHop6: "100::1"},
		"a week":        {Mode: "auto", Minutes: 10080, MaxActive: 5, Communities: "65535:666", NextHop: "192.0.2.1", NextHop6: "100::1"},
		"v6 as v4 hop":  {Mode: "auto", Minutes: 60, MaxActive: 5, Communities: "65535:666", NextHop: "100::1", NextHop6: "100::1"},
		"bad protected": {Mode: "auto", Minutes: 60, MaxActive: 5, Communities: "65535:666", NextHop: "192.0.2.1", NextHop6: "100::1", Protected: "the dns"},
	} {
		if err := f.in(t, func(tx pgx.Tx) error { return SaveSettings(ctx, tx, f.user, "", bad) }); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]Peer{
		"a name as address": {Name: "edge", Address: "router.example.com", LocalAS: 65010, PeerAS: 65001, RouterID: "192.0.2.9"},
		"AS 0":              {Name: "edge", Address: host, LocalAS: 0, PeerAS: 65001, RouterID: "192.0.2.9"},
		"no router ID":      {Name: "edge", Address: host, LocalAS: 65010, PeerAS: 65001},
	} {
		if err := f.in(t, func(tx pgx.Tx) error { _, err := SavePeer(ctx, tx, f.user, "", "", bad); return err }); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}

	settings := DefaultSettings()
	settings.Mode, settings.MaxActive, settings.Minutes = "auto", 2, 30
	settings.Protected = "203.0.113.53 # name server"
	f.must(t, func(tx pgx.Tx) error { return SaveSettings(ctx, tx, f.user, "", settings) })
	var peerID string
	f.must(t, func(tx pgx.Tx) error {
		var err error
		peerID, err = SavePeer(ctx, tx, f.user, "", "", Peer{Name: "edge", Address: host, Port: port, LocalAS: 65010, PeerAS: 65001, RouterID: "192.0.2.9", Enabled: true})
		return err
	})

	// On, with a router, but the tenant hasn't said which networks are its own: still refused.
	reconcile(start)
	if got := f.states(t)["203.0.113.10"]; !strings.Contains(got, "refused") || !strings.Contains(got, "aren't listed") {
		t.Fatalf("without own networks: %q", got)
	}
	eventually(t, "the session with the router", func() bool {
		reconcile(start)
		var p []Peer
		f.must(t, func(tx pgx.Tx) error { var err error; p, err = Peers(ctx, tx); return err })
		return len(p) == 1 && p[0].Established && p[0].StateDetail == "Connected"
	})
	if router.holds() != "" {
		t.Fatalf("the router holds %q", router.holds())
	}

	f.must(t, func(tx pgx.Tx) error {
		s := flow.DefaultSettings()
		s.Networks = "203.0.113.0/24"
		return flow.SaveSettings(ctx, tx, s)
	})
	// Each of these is an attack that must not be blackholed, and one that is.
	for _, target := range []string{"203.0.113.20", "198.51.100.7", "203.0.113.53", "203.0.113.1", "203.0.113.0/24"} {
		f.attack(t, target)
	}
	reconcile(start.Add(time.Minute))
	got := f.states(t)
	for target, why := range map[string]string{
		"198.51.100.7": "isn't in the networks listed as yours",
		"203.0.113.53": "protected list",
		"203.0.113.1":  "monitored device",
	} {
		if !strings.Contains(got[target], "refused") || !strings.Contains(got[target], why) {
			t.Errorf("%s: %q", target, got[target])
		}
	}
	if _, offered := got["203.0.113.0/24"]; offered {
		t.Errorf("a whole network was considered: %v", got)
	}
	if !strings.HasPrefix(got["203.0.113.20"], "active") {
		t.Fatalf("the attack inside the tenant's network: %v", got)
	}
	eventually(t, "the route on the router", func() bool { return router.holds() == "203.0.113.20" })

	// By hand: a second address, then the limit of two at once holds for a third.
	var second string
	f.must(t, func(tx pgx.Tx) error {
		var err error
		second, err = Start(ctx, tx, f.user, "", "203.0.113.30", 10)
		return err
	})
	for target, why := range map[string]string{"203.0.113.40": "active already", "203.0.113.30": "active already", "203.0.113.0/25": "single address", "8.8.8.8": "isn't in the networks"} {
		err := f.in(t, func(tx pgx.Tx) error { _, err := Start(ctx, tx, f.user, "", target, 10); return err })
		if !errors.As(err, &form) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", target, err)
		}
	}
	if err := f.in(t, func(tx pgx.Tx) error { _, err := Start(ctx, tx, f.user, "", "203.0.113.40", 600); return err }); !errors.As(err, &form) {
		t.Errorf("longer than the limit: %v", err)
	}
	reconcile(start.Add(time.Minute))
	eventually(t, "both routes", func() bool { return router.holds() == "203.0.113.20 203.0.113.30" })

	// Ending one by hand takes its route back.
	f.must(t, func(tx pgx.Tx) error { return Stop(ctx, tx, f.user, "", second) })
	reconcile(start.Add(2 * time.Minute))
	eventually(t, "the route withdrawn", func() bool { return router.holds() == "203.0.113.20" })

	// The time limit ends the other by itself.
	reconcile(start.Add(32 * time.Minute))
	eventually(t, "the time limit", func() bool { return router.holds() == "" })
	if got := f.states(t)["203.0.113.20"]; !strings.HasPrefix(got, "ended") {
		t.Fatalf("after the limit: %q", got)
	}

	// Manual mode offers; a person accepts or declines. A blackhole started by hand runs on the
	// real clock, so from here the test does too.
	settings.Mode = "manual"
	f.must(t, func(tx pgx.Tx) error { return SaveSettings(ctx, tx, f.user, "", settings) })
	f.attack(t, "203.0.113.60")
	f.attack(t, "203.0.113.61")
	reconcile(time.Now())
	if got := f.states(t); !strings.HasPrefix(got["203.0.113.60"], "proposed") || router.holds() != "" {
		t.Fatalf("manual mode acted by itself: %v, router %q", got, router.holds())
	}
	f.must(t, func(tx pgx.Tx) error { _, err := Start(ctx, tx, f.user, "", "203.0.113.60", 0); return err })
	reconcile(time.Now())
	eventually(t, "the accepted offer", func() bool { return router.holds() == "203.0.113.60" })
	// The other attack ends before anyone decides: its offer goes away.
	f.must(t, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ddos_events SET ended_at = now() WHERE target = '203.0.113.61'`)
		return err
	})
	reconcile(time.Now())
	if got := f.states(t)["203.0.113.61"]; !strings.HasPrefix(got, "ended") {
		t.Fatalf("an offer outlived its attack: %q", got)
	}

	// The router drops the session: when it's back, it holds the blackhole again.
	router.mu.Lock()
	before := router.sessions
	router.mu.Unlock()
	manager.Close()
	eventually(t, "the routes gone with the session", func() bool { return router.holds() == "" })
	reconcile(time.Now())
	eventually(t, "the blackhole after a restart", func() bool { return router.holds() == "203.0.113.60" })
	router.mu.Lock()
	if router.sessions <= before {
		t.Error("no new session")
	}
	router.mu.Unlock()

	// Turning it off ends everything and closes the session.
	settings.Mode = "off"
	f.must(t, func(tx pgx.Tx) error { return SaveSettings(ctx, tx, f.user, "", settings) })
	reconcile(time.Now())
	eventually(t, "nothing left on the router", func() bool { return router.holds() == "" })
	var peers []Peer
	f.must(t, func(tx pgx.Tx) error { var err error; peers, err = Peers(ctx, tx); return err })
	if peers[0].Established || peers[0].StateDetail != "Off" || peers[0].ID != peerID {
		t.Fatalf("peer %+v", peers[0])
	}
}

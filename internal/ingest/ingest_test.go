package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

func TestParse(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name, line    string
		facility, sev int
		app, text     string
		at            time.Time
	}{
		{"RFC 5424 example", `<165>1 2026-11-03T11:00:00.003Z host.example su 77 ID47 - 'su root' failed`, 20, 5, "su", "'su root' failed", time.Date(2026, 11, 3, 11, 0, 0, 3e6, time.UTC)},
		{"5424 structured data", `<165>1 2026-11-03T11:00:00Z h app - - [ex@1 k="a]b"][y@2 z="1"] body here`, 20, 5, "app", "body here", time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)},
		{"5424 no text", `<14>1 2026-11-03T11:00:00Z h - - - -`, 1, 6, "", "", time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)},
		{"RFC 3164 example", `<34>Nov  3 11:30:15 mymachine su: 'su root' failed`, 4, 2, "su", "'su root' failed", time.Date(2026, 11, 3, 11, 30, 15, 0, time.UTC)},
		{"3164 with pid", `<13>Nov  3 11:30:15 box sshd[99]: login ok`, 1, 5, "sshd", "login ok", time.Date(2026, 11, 3, 11, 30, 15, 0, time.UTC)},
		{"3164 December read in January", `<13>Dec 31 23:59:00 box app: x`, 1, 5, "app", "x", time.Time{}},
		{"5424 with only structured data, as Junos sends", `<37>1 2026-11-03T11:00:00Z r sshd - SSHD_LOGIN_FAILED [junos@2636.1.1.1.2.21 username="root" source-address="192.0.2.7"]`, 4, 5, "sshd", `SSHD_LOGIN_FAILED [junos@2636.1.1.1.2.21 username="root" source-address="192.0.2.7"]`, time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)},
		{"clock half an hour ahead", `<13>1 2026-11-03T12:34:00Z h a - - - early`, 1, 5, "a", "early", now},
		{"clock a minute ahead", `<13>1 2026-11-03T12:01:00Z h a - - - drift`, 1, 5, "a", "drift", time.Date(2026, 11, 3, 12, 1, 0, 0, time.UTC)},
		{"3164 clock half an hour ahead", `<13>Nov  3 12:34:00 box app: early`, 1, 5, "app", "early", now},
		{"priority only", `<187>interface down`, 23, 3, "", "interface down", now},
		{"no priority", `plain text line`, 1, 5, "", "plain text line", now},
		{"bad priority", `<999>text`, 1, 5, "", "<999>text", now},
		{"unclosed priority", `<13 text`, 1, 5, "", "<13 text", now},
		{"wild clock", `<13>1 1999-01-01T00:00:00Z h a - - - old`, 1, 5, "a", "old", now},
		{"invalid UTF-8", "<13>\xff\xfe text", 1, 5, "", "� text", now},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			parseNow := now
			if strings.Contains(c.name, "January") {
				parseNow = time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC)
				c.at = time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)
			}
			got := Parse([]byte(c.line), parseNow)
			if got.Facility != c.facility || got.Severity != c.sev || got.App != c.app || got.Text != c.text || !got.At.Equal(c.at) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

type fixture struct {
	pool   *pgxpool.Pool
	user   auth.User
	device device.Device
	box    *secret.Box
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
	user, _, err := svc.Login(ctx, "admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := device.NewStore(pool, box).Add(ctx, user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "trap-secret"}})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{pool, user, d, box}
}

func waitForLogs(t *testing.T, f fixture, query string, want int) []LogEntry {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := SearchLogs(context.Background(), f.pool, f.user.TenantID, LogFilter{Query: query, MaxSeverity: 7, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) >= want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("query %q: got %d of %d", query, len(got), want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestSyslogOverUDPAndTCP(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSyslog(f.pool, NewResolver(f.pool))
	go s.Writer(ctx)

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udpAddr := udp.LocalAddr().String()
	udp.Close()
	go func() { _ = s.ServeUDP(ctx, udpAddr) }()
	tcpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpAddr := tcpListener.Addr().String()
	tcpListener.Close()
	go func() { _ = s.ServeTCP(ctx, tcpAddr, nil) }()
	time.Sleep(100 * time.Millisecond)

	conn, err := net.Dial("udp", udpAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "<187>Nov  3 11:30:15 sw linkd: udp-marker link down")

	stream, err := net.Dial("tcp", tcpAddr)
	if err != nil {
		t.Fatal(err)
	}
	counted := "<14>1 2026-11-03T11:00:00Z h app - - - tcp-counted-marker"
	fmt.Fprintf(stream, "%d %s", len(counted), counted)
	fmt.Fprint(stream, "<14>tcp-line-marker one\n<14>tcp-line-marker two\n")
	stream.Close()

	got := waitForLogs(t, f, "udp-marker", 1)
	if got[0].Severity != 3 || got[0].App != "linkd" || got[0].DeviceID != f.device.ID {
		t.Fatalf("udp %+v", got[0])
	}
	waitForLogs(t, f, "tcp-counted-marker", 1)
	waitForLogs(t, f, "tcp-line-marker", 2)

	// A % typed by a user is a literal character, not a wildcard.
	none, err := SearchLogs(ctx, f.pool, f.user.TenantID, LogFilter{Query: "%", MaxSeverity: 7, Limit: 10})
	if err != nil || len(none) != 0 {
		t.Fatalf("wildcard %+v %v", none, err)
	}
	crit, err := SearchLogs(ctx, f.pool, f.user.TenantID, LogFilter{MaxSeverity: 3, Limit: 100})
	if err != nil || len(crit) != 1 {
		t.Fatalf("severity filter %+v %v", crit, err)
	}
}

func TestSyslogDropsUnknownSources(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := NewSyslog(f.pool, NewResolver(f.pool))
	s.accept(ctx, "203.0.113.9", []byte("<14>from a stranger"), time.Now())
	if s.Unknown.Load() != 1 || len(s.queue) != 0 {
		t.Fatalf("unknown=%d queued=%d", s.Unknown.Load(), len(s.queue))
	}
}

func TestAddressSharedByTenantsIsNotAttributed(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := auth.CreateUser(ctx, f.pool, "Beta", "beta-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(f.pool, f.box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	beta, _, err := svc.Login(ctx, "beta-admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	s := NewSyslog(f.pool, NewResolver(f.pool))
	s.accept(ctx, "127.0.0.1", []byte("<14>before sharing"), time.Now())
	if len(s.queue) != 1 {
		t.Fatalf("a sole owner's message should be accepted, queued %d", len(s.queue))
	}
	<-s.queue
	if _, err := device.NewStore(f.pool, f.box).Add(ctx, beta, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "other"}}); err != nil {
		t.Fatal(err)
	}
	fresh := NewSyslog(f.pool, NewResolver(f.pool))
	fresh.accept(ctx, "127.0.0.1", []byte("<14>which tenant is this for?"), time.Now())
	if len(fresh.queue) != 0 || fresh.Unknown.Load() != 1 {
		t.Fatalf("a shared address was attributed: queued=%d unknown=%d", len(fresh.queue), fresh.Unknown.Load())
	}
}

func TestOldSyslogPartitionsAreDropped(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := NewSyslog(f.pool, NewResolver(f.pool))
	old := time.Now().AddDate(0, 0, -60).UTC()
	item := queued{ref: deviceRef{f.user.TenantID, f.device.ID}, source: "127.0.0.1", msg: Message{Text: "ancient", At: old}}
	if err := s.write(ctx, []queued{item}); err != nil {
		t.Fatal(err)
	}
	item.msg = Message{Text: "fresh", At: time.Now()}
	if err := s.write(ctx, []queued{item}); err != nil {
		t.Fatal(err)
	}
	if err := DropOldPartitions(ctx, f.pool, 30*24*time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	logs, err := SearchLogs(ctx, f.pool, f.user.TenantID, LogFilter{MaxSeverity: 7, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(logs)
	if strings.Contains(string(text), "ancient") || !strings.Contains(string(text), "fresh") {
		t.Fatalf("logs %s", text)
	}
}

func TestTrapsNeedAKnownDeviceAndItsCommunity(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	packet := func(community string) *gosnmp.SnmpPacket {
		return &gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: community, Variables: []gosnmp.SnmpPDU{
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.6.3.1.1.5.3"},
			{Name: ".1.3.6.1.2.1.2.2.1.1.7", Type: gosnmp.Integer, Value: 7},
			{Name: ".1.3.6.1.2.1.2.2.1.2.7", Type: gosnmp.OctetString, Value: []byte("Eth7")},
		}}
	}
	for _, bad := range []struct{ community, ip string }{{"wrong", "127.0.0.1"}, {"trap-secret", "203.0.113.9"}} {
		if err := traps.Handle(ctx, packet(bad.community), bad.ip); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ListTraps(ctx, f.pool, f.user.TenantID, 10); err != nil || len(got) != 0 {
		t.Fatalf("forged trap stored: %+v %v", got, err)
	}
	if err := traps.Handle(ctx, packet("trap-secret"), "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	got, err := ListTraps(ctx, f.pool, f.user.TenantID, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("traps %+v %v", got, err)
	}
	if got[0].TrapOID != "1.3.6.1.6.3.1.1.5.3" || got[0].Vars["1.3.6.1.2.1.2.2.1.2.7"] != "Eth7" {
		t.Fatalf("trap %+v", got[0])
	}
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).Port
}

func TestSNMPv3TrapsNeedTheDevicesOwnCredentials(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	creds := snmp.Credentials{Version: "3", Username: "trapper", AuthProto: "SHA256", AuthPass: "auth-secret-1", PrivProto: "AES", PrivPass: "priv-secret-1"}
	if _, err := device.NewStore(f.pool, f.box).Add(ctx, f.user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: creds}); err != nil {
		t.Fatal(err)
	}
	// Another device's valid credentials must not vouch for this one.
	other := snmp.Credentials{Version: "3", Username: "someone-else", AuthProto: "SHA256", AuthPass: "auth-secret-2", PrivProto: "AES", PrivPass: "priv-secret-2"}
	if _, err := device.NewStore(f.pool, f.box).Add(ctx, f.user, "", device.NewDevice{Host: "198.51.100.9", Port: 161, PollInterval: 60, SNMP: other}); err != nil {
		t.Fatal(err)
	}
	port := freeUDPPort(t)
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	go func() {
		if err := traps.Serve(ctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	send := func(c snmp.Credentials, marker string) {
		t.Helper()
		usm, flags := c.USM()
		usm.AuthoritativeEngineID = "\x80\x00\x1f\x88\x04nocone-test"
		usm.AuthoritativeEngineBoots = 1
		usm.AuthoritativeEngineTime = 100
		client := &gosnmp.GoSNMP{Target: "127.0.0.1", Port: uint16(port), Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: flags, SecurityParameters: usm, Timeout: time.Second, Retries: 0}
		if err := client.Connect(); err != nil {
			t.Fatal(err)
		}
		defer client.Conn.Close()
		if _, err := client.SendTrap(gosnmp.SnmpTrap{Variables: []gosnmp.SnmpPDU{
			{Name: ".1.3.6.1.2.1.1.3.0", Type: gosnmp.TimeTicks, Value: uint32(5)},
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.6.3.1.1.5.3"},
			{Name: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte(marker)},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	wrong := creds
	wrong.AuthPass = "not-the-password"
	send(wrong, "wrong password")
	send(other, "another device's credentials")
	send(creds, "the real one")
	deadline := time.Now().Add(5 * time.Second)
	var got []TrapEntry
	for time.Now().Before(deadline) {
		var err error
		if got, err = ListTraps(ctx, f.pool, f.user.TenantID, 10); err != nil {
			t.Fatal(err)
		}
		if len(got) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if got, _ = ListTraps(ctx, f.pool, f.user.TenantID, 10); len(got) != 1 || got[0].Vars["1.3.6.1.2.1.1.5.0"] != "the real one" {
		t.Fatalf("stored %+v", got)
	}
	if got[0].TrapName != "linkDown" {
		t.Fatalf("name %q", got[0].TrapName)
	}
}

func TestListenerAcceptsV1AndV2cTraps(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port := freeUDPPort(t)
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	go func() {
		if err := traps.Serve(ctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	for _, version := range []gosnmp.SnmpVersion{gosnmp.Version2c, gosnmp.Version1} {
		client := &gosnmp.GoSNMP{Target: "127.0.0.1", Port: uint16(port), Version: version, Community: "trap-secret", Timeout: time.Second, Retries: 0}
		if err := client.Connect(); err != nil {
			t.Fatal(err)
		}
		trap := gosnmp.SnmpTrap{Variables: []gosnmp.SnmpPDU{
			{Name: ".1.3.6.1.2.1.1.3.0", Type: gosnmp.TimeTicks, Value: uint32(5)},
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.6.3.1.1.5.4"},
		}}
		if version == gosnmp.Version1 {
			trap = gosnmp.SnmpTrap{Enterprise: ".1.3.6.1.4.1.318", AgentAddress: "127.0.0.1", GenericTrap: 6, SpecificTrap: 9, Variables: []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte("x")}}}
		}
		if _, err := client.SendTrap(trap); err != nil {
			t.Fatal(err)
		}
		client.Conn.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	var got []TrapEntry
	for time.Now().Before(deadline) && len(got) < 2 {
		var err error
		if got, err = ListTraps(ctx, f.pool, f.user.TenantID, 10); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(got) != 2 {
		t.Fatalf("stored %+v", got)
	}
}

func TestSNMPv3TrapReplaysAreRefused(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	creds := snmp.Credentials{Version: "3", Username: "trapper", AuthProto: "SHA256", AuthPass: "auth-secret-1", PrivProto: "AES", PrivPass: "priv-secret-1"}
	store := device.NewStore(f.pool, f.box)
	d, err := store.Add(ctx, f.user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: creds})
	if err != nil {
		t.Fatal(err)
	}
	port := freeUDPPort(t)
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	go func() {
		if err := traps.Serve(ctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	time.Sleep(300 * time.Millisecond)

	// Real signed messages are captured here, then sent on as often as an attacker would like.
	capture, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer capture.Close()
	signed := func(boots, engineTime uint32, marker string) []byte {
		t.Helper()
		usm, flags := creds.USM()
		usm.AuthoritativeEngineID = "\x80\x00\x1f\x88\x04nocone-test"
		usm.AuthoritativeEngineBoots = boots
		usm.AuthoritativeEngineTime = engineTime
		client := &gosnmp.GoSNMP{Target: "127.0.0.1", Port: uint16(capture.LocalAddr().(*net.UDPAddr).Port), Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: flags, SecurityParameters: usm, Timeout: time.Second}
		if err := client.Connect(); err != nil {
			t.Fatal(err)
		}
		defer client.Conn.Close()
		if _, err := client.SendTrap(gosnmp.SnmpTrap{Variables: []gosnmp.SnmpPDU{
			{Name: ".1.3.6.1.2.1.1.3.0", Type: gosnmp.TimeTicks, Value: uint32(5)},
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.6.3.1.1.5.3"},
			{Name: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte(marker)},
		}}); err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, 4096)
		if err := capture.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		n, _, err := capture.ReadFromUDP(buffer)
		if err != nil {
			t.Fatal(err)
		}
		return buffer[:n]
	}
	out, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	deliver := func(message []byte) {
		t.Helper()
		if _, err := out.Write(message); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	stored := func() []string {
		t.Helper()
		list, err := ListTraps(ctx, f.pool, f.user.TenantID, 20)
		if err != nil {
			t.Fatal(err)
		}
		markers := []string{}
		for _, trap := range list {
			markers = append(markers, trap.Vars["1.3.6.1.2.1.1.5.0"])
		}
		sort.Strings(markers)
		return markers
	}
	expect := func(step string, want ...string) {
		t.Helper()
		if got := stored(); !slices.Equal(got, want) {
			t.Fatalf("%s: stored %v, want %v", step, got, want)
		}
	}

	first := signed(5, 1000, "first")
	deliver(first)
	expect("first delivery", "first")
	deliver(first)
	expect("exact copy", "first")

	// Traps sent close together can arrive out of order, so a small step back is still accepted.
	deliver(signed(5, 900, "slightly older"))
	expect("inside the window", "first", "slightly older")
	deliver(signed(5, 800, "too old"))
	expect("outside the window", "first", "slightly older")
	deliver(signed(4, 5000, "before a reboot"))
	expect("earlier boot", "first", "slightly older")

	// A reboot resets the time and raises boots, and then older boots are out of date.
	deliver(signed(6, 3, "after a reboot"))
	expect("new boot", "after a reboot", "first", "slightly older")
	deliver(signed(5, 2000, "old boot"))
	expect("old boot", "after a reboot", "first", "slightly older")

	// The newest time outlives a restart, so a new listener refuses the same old message.
	restarted := NewTraps(f.pool, f.box, NewResolver(f.pool))
	old := &gosnmp.SnmpPacket{Version: gosnmp.Version3, MsgFlags: gosnmp.AuthPriv, SecurityParameters: &gosnmp.UsmSecurityParameters{
		UserName: creds.Username, AuthenticationPassphrase: creds.AuthPass, AuthoritativeEngineID: "\x80\x00\x1f\x88\x04nocone-test", AuthoritativeEngineBoots: 5, AuthoritativeEngineTime: 1000, AuthenticationParameters: "new-signature",
	}}
	if err := restarted.Handle(ctx, old, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	expect("after a restart", "after a reboot", "first", "slightly older")

	// Saving credentials clears this, for a device that really was reset.
	if _, err := store.Update(ctx, f.user, "", d.ID, device.DeviceUpdate{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: &creds}); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Handle(ctx, old, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if got := stored(); len(got) != 4 {
		t.Fatalf("after saving credentials: %v", got)
	}
	var warnings int
	if err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message LIKE 'Refused an SNMPv3 trap%'`, d.ID).Scan(&warnings)
	}); err != nil {
		t.Fatal(err)
	}
	// One from each listener, however many were refused.
	if warnings != 2 {
		t.Errorf("warnings: %d", warnings)
	}
}

func TestSyslogSettingsApplyWithoutARestart(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	d, err := device.NewStore(f.pool, f.box).Add(ctx, f.user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	syslog := NewSyslog(f.pool, NewResolver(f.pool))
	go syslog.Writer(ctx)
	manager := NewManager(f.pool, syslog, "", "")
	port := freeUDPPort(t)
	settings := ListenerSettings{UDPEnabled: false, UDPPort: port, TCPEnabled: false, TCPPort: port}
	defer func() {
		if err := SaveListenerSettings(context.Background(), f.pool, ListenerSettings{UDPPort: 514, TCPPort: 514}); err != nil {
			t.Error(err)
		}
	}()
	apply := func() {
		t.Helper()
		if err := SaveListenerSettings(ctx, f.pool, settings); err != nil {
			t.Fatal(err)
		}
		manager.apply(ctx)
		time.Sleep(200 * time.Millisecond)
	}
	send := func(line string) {
		t.Helper()
		conn, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	stored := func(want int) []LogEntry {
		t.Helper()
		var got []LogEntry
		for range 50 {
			var total int
			got, total, err = SearchLogPage(ctx, f.pool, f.user.TenantID, LogSearch{DeviceID: d.ID, MaxSeverity: 7, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			// The count and the page are separate queries, so a message arriving between them can make
			// them differ for a moment. They must agree once it has settled.
			if len(got) >= want && total == len(got) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		return got
	}

	// Off: nothing listens, and nothing is received.
	apply()
	if s := manager.Status(); s.UDP.Listening || s.Received != 0 {
		t.Fatalf("off: %+v", s)
	}

	// Turned on from settings: messages arrive with no restart.
	settings.UDPEnabled = true
	apply()
	if s := manager.Status(); !s.UDP.Listening || s.UDP.Port != port {
		t.Fatalf("on: %+v", s)
	}
	send("<13>Nov  3 10:00:00 router app: first message")
	if got := stored(1); len(got) != 1 || got[0].Message == "" {
		t.Fatalf("stored %+v", got)
	}
	// A configuration change, logged twice, is one event in the device's log, naming who made it.
	send("<13>Nov  3 10:00:00 router app: %SYS-5-CONFIG_I: Configured from console by jsmith on vty0")
	send("<13>Nov  3 10:00:00 router app: %SYS-5-CONFIG_I: Configured from console by jsmith on vty0")
	stored(3)
	var changes int
	if err := db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message = 'Configuration changed by jsmith (from the device''s log)' AND category = 'config'`, d.ID).Scan(&changes)
	}); err != nil || changes != 1 {
		t.Fatalf("config change events: %d %v", changes, err)
	}
	if err := db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM syslog_messages WHERE device_id = $1 AND message LIKE '%CONFIG_I%'`, d.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// A tenant can choose to keep only serious messages. 3 is an error and 6 is informational.
	if _, err := f.pool.Exec(ctx, `UPDATE tenants SET syslog_keep_severity = 4 WHERE id = $1`, f.user.TenantID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.pool.Exec(context.Background(), `UPDATE tenants SET syslog_keep_severity = 7, syslog_retention_days = NULL`); err != nil {
			t.Error(err)
		}
	}()
	manager.refreshKeep(ctx)
	send("<14>Nov  3 10:00:01 router app: informational")
	send("<11>Nov  3 10:00:02 router app: an error")
	got := stored(2)
	if len(got) != 2 || !strings.Contains(got[0].Message+got[1].Message, "an error") || strings.Contains(got[0].Message+got[1].Message, "informational") {
		t.Fatalf("filtered: %+v", got)
	}
	if s := manager.Status(); s.Filtered != 1 {
		t.Errorf("filtered count: %d", s.Filtered)
	}

	// Moved to another port: the old one is released, and the new one works.
	old := port
	port = freeUDPPort(t)
	settings.UDPPort = port
	apply()
	if s := manager.Status(); !s.UDP.Listening || s.UDP.Port != port {
		t.Fatalf("moved: %+v", s)
	}
	probe, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", old))
	if err != nil {
		t.Fatalf("the old port should be free: %v", err)
	}
	probe.Close()
	send("<11>Nov  3 10:00:03 router app: after moving")
	if got := stored(3); len(got) != 3 {
		t.Fatalf("after moving: %+v", got)
	}

	// A port someone else holds is reported, and is taken once it's free.
	busy, err := net.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	settings.UDPPort = busy.LocalAddr().(*net.UDPAddr).Port
	apply()
	if s := manager.Status(); s.UDP.Listening || s.UDP.Error == "" {
		t.Errorf("port in use: %+v", s.UDP)
	}
	busy.Close()
	manager.apply(ctx)
	time.Sleep(200 * time.Millisecond)
	if s := manager.Status(); !s.UDP.Listening || s.UDP.Error != "" {
		t.Errorf("after it came free: %+v", s.UDP)
	}

	// Turned off again.
	settings.UDPEnabled = false
	apply()
	if s := manager.Status(); s.UDP.Listening {
		t.Errorf("off again: %+v", s.UDP)
	}

	// An address that isn't a device is listed for whoever is setting up, within a limit.
	for i := range maxIgnoredSources + 5 {
		syslog.accept(ctx, fmt.Sprintf("203.0.113.%d", i+1), []byte("<13>x"), time.Now().Add(time.Duration(i)*time.Second))
	}
	if s := manager.Status(); len(s.Ignored) != maxIgnoredSources || s.Ignored[0].Address != fmt.Sprintf("203.0.113.%d", maxIgnoredSources+5) {
		t.Errorf("ignored: %d, newest %+v", len(s.Ignored), s.Ignored[0])
	}
}

func TestPruneSyslogFollowsEachTenant(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	store := device.NewStore(f.pool, f.box)
	d, err := store.Add(ctx, f.user, "", device.NewDevice{Host: "192.0.2.77", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	syslog := NewSyslog(f.pool, NewResolver(f.pool))
	ref := deviceRef{tenantID: f.user.TenantID, deviceID: d.ID}
	if err := syslog.write(ctx, []queued{
		{ref: ref, source: "192.0.2.77", msg: Message{Severity: 5, Text: "old", At: now.AddDate(0, 0, -10)}},
		{ref: ref, source: "192.0.2.77", msg: Message{Severity: 5, Text: "recent", At: now.AddDate(0, 0, -1)}},
	}); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		t.Helper()
		_, total, err := SearchLogPage(ctx, f.pool, f.user.TenantID, LogSearch{DeviceID: d.ID, MaxSeverity: 7, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return total
	}
	if err := PruneSyslog(ctx, f.pool, now); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 2 {
		t.Fatalf("default 30 days kept %d", got)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE tenants SET syslog_retention_days = 5 WHERE id = $1`, f.user.TenantID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.pool.Exec(context.Background(), `UPDATE tenants SET syslog_retention_days = NULL`); err != nil {
			t.Error(err)
		}
	}()
	if err := PruneSyslog(ctx, f.pool, now); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 1 {
		t.Fatalf("5 days kept %d", got)
	}
}

// Equipment that only sends traps, such as a storage array, is added as ping only with a trap
// community, and its traps are accepted with that community alone.
func TestPingOnlyDeviceWithATrapCommunity(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := device.NewStore(f.pool, f.box).Add(ctx, f.user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: snmp.VersionNone, Community: "array-traps"}}); err != nil {
		t.Fatal(err)
	}
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	packet := func(community string) *gosnmp.SnmpPacket {
		return &gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: community, Variables: []gosnmp.SnmpPDU{
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.2.6.190.1"},
		}}
	}
	for _, community := range []string{"wrong", "array-traps"} {
		if err := traps.Handle(ctx, packet(community), "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ListTraps(ctx, f.pool, f.user.TenantID, 10)
	if err != nil || len(got) != 1 || got[0].TrapOID != "1.3.6.1.4.1.2.6.190.1" {
		t.Fatalf("traps %+v %v", got, err)
	}
	if TrapName(got[0].TrapOID) != "tsveETrap" {
		t.Fatalf("named %q", TrapName(got[0].TrapOID))
	}
}

// A ping-only device can be given an SNMPv3 user for its traps, as storage arrays send them, and a
// trap with the wrong password is listed as turned away, with the reason.
func TestPingOnlyDeviceWithAnSNMPv3TrapUser(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := f.pool.Exec(ctx, `TRUNCATE devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	creds := snmp.Credentials{Version: snmp.VersionNone, Username: "arraysnmp", AuthProto: "MD5", AuthPass: "auth-secret-1", PrivProto: "AES", PrivPass: "priv-secret-1"}
	if _, err := device.NewStore(f.pool, f.box).Add(ctx, f.user, "", device.NewDevice{Host: "127.0.0.1", Port: 161, PollInterval: 60, SNMP: creds}); err != nil {
		t.Fatal(err)
	}
	port := freeUDPPort(t)
	traps := NewTraps(f.pool, f.box, NewResolver(f.pool))
	go func() {
		if err := traps.Serve(ctx, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	send := func(c snmp.Credentials, marker string) {
		t.Helper()
		c.Version = "3"
		usm, flags := c.USM()
		usm.AuthoritativeEngineID = "\x80\x00\x1f\x88\x04array-test"
		usm.AuthoritativeEngineBoots = 1
		usm.AuthoritativeEngineTime = 100
		client := &gosnmp.GoSNMP{Target: "127.0.0.1", Port: uint16(port), Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: flags, SecurityParameters: usm, Timeout: time.Second, Retries: 0}
		if err := client.Connect(); err != nil {
			t.Fatal(err)
		}
		defer client.Conn.Close()
		if _, err := client.SendTrap(gosnmp.SnmpTrap{Variables: []gosnmp.SnmpPDU{
			{Name: ".1.3.6.1.2.1.1.3.0", Type: gosnmp.TimeTicks, Value: uint32(5)},
			{Name: "." + snmpTrapOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.2.6.190.2"},
			{Name: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: []byte(marker)},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	wrong := creds
	wrong.AuthPass = "not-the-password"
	send(wrong, "wrong password")
	send(creds, "the real one")
	var got []TrapEntry
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var err error
		if got, err = ListTraps(ctx, f.pool, f.user.TenantID, 10); err != nil {
			t.Fatal(err)
		}
		if len(got) > 0 {
			break
		}
	}
	if len(got) != 1 || got[0].Vars["1.3.6.1.2.1.1.5.0"] != "the real one" || got[0].TrapName != "tsveWTrap" {
		t.Fatalf("stored %+v", got)
	}
	refused := traps.Refused()
	if len(refused) != 1 || refused[0].Address != "127.0.0.1" || refused[0].Traps != 1 || refused[0].Reason == "" {
		t.Fatalf("refused %+v", refused)
	}
}

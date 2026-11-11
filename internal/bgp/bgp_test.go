package bgp

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func init() { minRetry = 50 * time.Millisecond }

func hexOf(b []byte) string { return hex.EncodeToString(b) }

const marker = "ffffffffffffffffffffffffffffffff"

// The messages are compared byte for byte with ones worked out by hand from RFC 4271, RFC 4760,
// RFC 1997 and RFC 6793, since no router is at hand to say whether it understands them.
func TestMessagesByteForByte(t *testing.T) {
	open := openMessage(65010, 90, netip.MustParseAddr("192.0.2.9"))
	wantOpen := marker + "0031" + "01" + // length 49, OPEN
		"04" + "fdf2" + "005a" + "c0000209" + // version 4, AS 65010, hold 90, router ID
		"14" + "02" + "12" + // 20 octets of parameters: one capabilities parameter of 18
		"0104" + "00010001" + // multiprotocol: IPv4 unicast
		"0104" + "00020001" + // multiprotocol: IPv6 unicast
		"4104" + "0000fdf2" // four-octet AS 65010
	if hexOf(open) != wantOpen {
		t.Fatalf("open\n got %s\nwant %s", hexOf(open), wantOpen)
	}
	// An AS that doesn't fit two octets goes in the capability, with AS_TRANS in the old field.
	if big := hexOf(openMessage(4200000001, 90, netip.MustParseAddr("192.0.2.9"))); !strings.Contains(big, "04"+"5ba0"+"005a") || !strings.HasSuffix(big, "4104"+"fa56ea01") {
		t.Fatalf("four-octet open %s", big)
	}

	external := updateContext{localAS: 65010, fourOctet: true, nextHop4: netip.MustParseAddr("192.0.2.1"), nextHop6: netip.MustParseAddr("100::1"), community: []Community{Blackhole, 65010<<16 | 666}}
	got := external.announce(netip.MustParsePrefix("203.0.113.10/32"))
	want := marker + "003b" + "02" + // length 59, UPDATE
		"0000" + // nothing withdrawn
		"001f" + // 31 octets of attributes
		"400101" + "00" + // ORIGIN IGP
		"400206" + "0201" + "0000fdf2" + // AS_PATH: a sequence of one, 65010
		"400304" + "c0000201" + // NEXT_HOP 192.0.2.1
		"c00808" + "ffff029a" + "fdf2029a" + // COMMUNITIES 65535:666 65010:666
		"20" + "cb00710a" // 203.0.113.10/32
	if hexOf(got) != want {
		t.Fatalf("external announce\n got %s\nwant %s", hexOf(got), want)
	}

	// To a router in our own AS the path is empty and the route carries a local preference.
	internal := updateContext{localAS: 65010, internal: true, fourOctet: true, nextHop4: netip.MustParseAddr("192.0.2.1"), community: []Community{Blackhole}}
	got = internal.announce(netip.MustParsePrefix("203.0.113.10/32"))
	want = marker + "0038" + "02" + "0000" + "001c" +
		"400101" + "00" +
		"400200" + // empty AS_PATH
		"400304" + "c0000201" +
		"400504" + "000000c8" + // LOCAL_PREF 200
		"c00804" + "ffff029a" +
		"20" + "cb00710a"
	if hexOf(got) != want {
		t.Fatalf("internal announce\n got %s\nwant %s", hexOf(got), want)
	}

	// A router that doesn't know four-octet AS numbers gets two-octet ones in the path.
	old := updateContext{localAS: 65010, nextHop4: netip.MustParseAddr("192.0.2.1")}
	if got := hexOf(old.announce(netip.MustParsePrefix("203.0.113.10/32"))); !strings.Contains(got, "400204"+"0201"+"fdf2") {
		t.Fatalf("two-octet path %s", got)
	}

	if got, want := hexOf(withdraw(netip.MustParsePrefix("203.0.113.10/32"))), marker+"001c"+"02"+"0005"+"20cb00710a"+"0000"; got != want {
		t.Fatalf("withdraw\n got %s\nwant %s", got, want)
	}

	// IPv6 goes in the multiprotocol attributes, with no IPv4 next hop beside it.
	got = external.announce(netip.MustParsePrefix("2001:db8::10/128"))
	want = marker + "0058" + "02" + "0000" + "0041" +
		"400101" + "00" +
		"400206" + "0201" + "0000fdf2" +
		"c00808" + "ffff029a" + "fdf2029a" +
		"800e26" + "0002" + "01" + "10" + "01000000000000000000000000000001" + "00" + // MP_REACH: IPv6 unicast, next hop 100::1
		"80" + "20010db8000000000000000000000010"
	if hexOf(got) != want {
		t.Fatalf("IPv6 announce\n got %s\nwant %s", hexOf(got), want)
	}
	if got, want := hexOf(withdraw(netip.MustParsePrefix("2001:db8::10/128"))), marker+"002e"+"02"+"0000"+"0017"+"800f14"+"0002"+"01"+"80"+"20010db8000000000000000000000010"; got != want {
		t.Fatalf("IPv6 withdraw\n got %s\nwant %s", got, want)
	}
}

func TestParseCommunities(t *testing.T) {
	got, err := ParseCommunities("65535:666, 65010:100")
	if err != nil || len(got) != 2 || got[0] != Blackhole || got[1].String() != "65010:100" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"666", "65536:1", "a:b", "1:2:3"} {
		if _, err := ParseCommunities(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// router is the other end of a session: it answers the handshake and records what it is sent.
type router struct {
	t        *testing.T
	listener net.Listener
	as       uint32
	mu       sync.Mutex
	updates  [][]byte
	opens    int
	conns    []net.Conn
	refuse   []byte // a NOTIFICATION body to answer an OPEN with, instead of opening
}

func startRouter(t *testing.T, as uint32) *router {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &router{t: t, listener: listener, as: as}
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

func (r *router) serve(conn net.Conn) {
	defer conn.Close()
	r.mu.Lock()
	r.conns = append(r.conns, conn)
	refuse := r.refuse
	r.mu.Unlock()
	kind, body, err := readMessage(conn)
	if err != nil || kind != typeOpen {
		return
	}
	if _, err := parseOpen(body); err != nil {
		r.t.Errorf("our own OPEN doesn't parse: %v", err)
	}
	r.mu.Lock()
	r.opens++
	r.mu.Unlock()
	if refuse != nil {
		_, _ = conn.Write(message(typeNotification, refuse))
		return
	}
	_, _ = conn.Write(openMessage(r.as, 30, netip.MustParseAddr("198.51.100.1")))
	_, _ = conn.Write(message(typeKeepalive, nil))
	for {
		kind, body, err := readMessage(conn)
		if err != nil {
			return
		}
		if kind == typeUpdate {
			r.mu.Lock()
			r.updates = append(r.updates, body)
			r.mu.Unlock()
		}
	}
}

func (r *router) seen() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte{}, r.updates...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}

func testPeer(address string, peerAS uint32) Peer {
	return Peer{Address: address, LocalAS: 65010, PeerAS: peerAS, RouterID: netip.MustParseAddr("192.0.2.9"),
		NextHop: netip.MustParseAddr("192.0.2.1"), NextHop6: netip.MustParseAddr("100::1"), Communities: []Community{Blackhole}}
}

var dialer = (&net.Dialer{}).DialContext

func TestSessionAnnouncesWithdrawsAndComesBack(t *testing.T) {
	r := startRouter(t, 65001)
	s := NewSession(testPeer(r.listener.Addr().String(), 65001), dialer)
	victim := netip.MustParsePrefix("203.0.113.10/32")
	// Routes asked for before the session is up are announced when it comes up.
	s.SetRoutes([]netip.Prefix{victim})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	waitFor(t, "the first announcement", func() bool { return len(r.seen()) == 1 && s.State().Established && s.State().Announced == 1 })
	if !bytes.HasSuffix(r.seen()[0], []byte{0x20, 203, 0, 113, 10}) {
		t.Fatalf("announcement %x", r.seen()[0])
	}
	// Asking for the same routes again sends nothing; a new one is announced, a dropped one withdrawn.
	s.SetRoutes([]netip.Prefix{victim})
	second := netip.MustParsePrefix("203.0.113.20/32")
	s.SetRoutes([]netip.Prefix{victim, second})
	waitFor(t, "the second announcement", func() bool { return len(r.seen()) == 2 })
	s.SetRoutes([]netip.Prefix{second})
	waitFor(t, "the withdrawal", func() bool {
		u := r.seen()
		return len(u) == 3 && bytes.Equal(u[2], []byte{0, 5, 0x20, 203, 0, 113, 10, 0, 0}) && s.State().Announced == 1
	})

	// The router drops the connection: the session comes back and announces what it should hold.
	r.mu.Lock()
	r.updates = nil
	r.conns[0].Close()
	r.mu.Unlock()
	waitFor(t, "the session going down", func() bool { return !s.State().Established })
	if detail := s.State().Detail; detail == "" || detail == "Connected" {
		t.Fatalf("state %+v", s.State())
	}
	waitFor(t, "the route announced again", func() bool {
		u := r.seen()
		return len(u) == 1 && bytes.HasSuffix(u[0], []byte{0x20, 203, 0, 113, 20}) && s.State().Established
	})

	// Stopping takes the routes back before leaving.
	cancel()
	<-done
	waitFor(t, "the withdrawal on stopping", func() bool {
		u := r.seen()
		return len(u) == 2 && bytes.Equal(u[1], []byte{0, 5, 0x20, 203, 0, 113, 20, 0, 0})
	})
}

func TestSessionSaysWhyItFails(t *testing.T) {
	// The router is a different AS from the one set.
	r := startRouter(t, 65002)
	s := NewSession(testPeer(r.listener.Addr().String(), 65001), dialer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "the AS mismatch", func() bool { return strings.Contains(s.State().Detail, "AS 65002, not AS 65001") })
	if s.State().Established {
		t.Fatal("established with the wrong AS")
	}

	// The router has no such neighbour.
	refusing := startRouter(t, 65001)
	refusing.mu.Lock()
	refusing.refuse = []byte{6, 5}
	refusing.mu.Unlock()
	s2 := NewSession(testPeer(refusing.listener.Addr().String(), 65001), dialer)
	go s2.Run(ctx)
	waitFor(t, "the refusal", func() bool { return strings.Contains(s2.State().Detail, "no such neighbour") })

	// Nothing is listening.
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	address := closed.Addr().String()
	closed.Close()
	s3 := NewSession(testPeer(address, 65001), dialer)
	go s3.Run(ctx)
	waitFor(t, "the failed connection", func() bool { return strings.HasPrefix(s3.State().Detail, "Can't connect to the router") })
}

func TestIPv6OnlyToRoutersThatCarryIt(t *testing.T) {
	// This router's OPEN has no capabilities at all: it gets IPv4 routes with two-octet AS numbers
	// and no IPv6 routes, which would make it drop the session.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var mu sync.Mutex
	var updates [][]byte
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := readMessage(conn); err != nil {
			return
		}
		_, _ = conn.Write(message(typeOpen, []byte{4, 0xfd, 0xe9, 0, 30, 198, 51, 100, 1, 0}))
		_, _ = conn.Write(message(typeKeepalive, nil))
		for {
			kind, body, err := readMessage(conn)
			if err != nil {
				return
			}
			if kind == typeUpdate {
				mu.Lock()
				updates = append(updates, body)
				mu.Unlock()
			}
		}
	}()
	s := NewSession(testPeer(listener.Addr().String(), 65001), dialer)
	s.SetRoutes([]netip.Prefix{netip.MustParsePrefix("2001:db8::10/128"), netip.MustParsePrefix("203.0.113.10/32")})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "the IPv4 route alone", func() bool { return s.State().Established && s.State().Announced == 1 })
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 1 || !bytes.Contains(updates[0], []byte{0x40, 0x02, 0x04, 0x02, 0x01, 0xfd, 0xf2}) {
		t.Fatalf("updates %x", updates)
	}
}

func FuzzParseOpen(f *testing.F) {
	f.Add(openMessage(65010, 90, netip.MustParseAddr("192.0.2.9"))[headerLen:])
	f.Fuzz(func(t *testing.T, body []byte) { _, _ = parseOpen(body) })
}

package bgp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
	"unicode"
)

// Peer is a router to announce to.
type Peer struct {
	// Address is the router's address and port, such as 192.0.2.1:179.
	Address  string
	LocalAS  uint32
	PeerAS   uint32
	RouterID netip.Addr
	// NextHop is given for IPv4 routes and NextHop6 for IPv6: addresses the router discards
	// traffic to. Communities mark every route.
	NextHop     netip.Addr
	NextHop6    netip.Addr
	Communities []Community
}

// State is how a session stands, for people to read.
type State struct {
	Established bool
	// Detail says why it isn't established, or how long it has been.
	Detail string
	Since  time.Time
	// Announced is how many routes the router currently holds from us.
	Announced int
}

// Dialer opens the connection to the router.
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

const (
	holdSeconds    = 90
	connectTimeout = 10 * time.Second
	openTimeout    = 20 * time.Second
	maxRetry       = 2 * time.Minute
)

// minRetry is how soon a session that dropped is tried again. Tests shorten it.
var minRetry = 5 * time.Second

// Session keeps a connection to one router and the routes it should hold. It reconnects by itself
// and announces everything again when it does.
type Session struct {
	peer Peer
	dial Dialer

	mu     sync.Mutex
	want   map[netip.Prefix]bool
	state  State
	notify chan struct{}
}

// NewSession creates a session. Run starts it.
func NewSession(peer Peer, dial Dialer) *Session {
	return &Session{peer: peer, dial: dial, want: map[netip.Prefix]bool{}, notify: make(chan struct{}, 1),
		state: State{Detail: "Not connected yet", Since: time.Now()}}
}

// Peer returns what the session was created with.
func (s *Session) Peer() Peer { return s.peer }

// State returns how the session stands.
func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// SetRoutes replaces the routes the router should hold. The change is sent at once if the
// session is up, and otherwise when it next comes up.
func (s *Session) SetRoutes(prefixes []netip.Prefix) {
	want := make(map[netip.Prefix]bool, len(prefixes))
	for _, p := range prefixes {
		want[p.Masked()] = true
	}
	s.mu.Lock()
	changed := len(want) != len(s.want)
	for p := range want {
		changed = changed || !s.want[p]
	}
	s.want = want
	s.mu.Unlock()
	if changed {
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
}

func (s *Session) setState(established bool, detail string, announced int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Established != established || s.state.Detail != detail {
		s.state.Since = time.Now()
	}
	s.state.Established, s.state.Detail, s.state.Announced = established, detail, announced
}

// Run keeps the session going until ctx ends. When it ends, the connection closes, and the router
// drops what was announced.
func (s *Session) Run(ctx context.Context) {
	retry := minRetry
	for ctx.Err() == nil {
		started := time.Now()
		err := s.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		detail := "Connection closed"
		if err != nil {
			detail = sentence(err)
		}
		s.setState(false, detail, 0)
		// A session that held for a while starts again quickly; one that keeps failing backs off.
		if time.Since(started) > time.Minute {
			retry = minRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
		retry = min(retry*2, maxRetry)
	}
}

func sentence(err error) string {
	text := []rune(err.Error())
	if len(text) == 0 {
		return "Failed"
	}
	text[0] = unicode.ToUpper(text[0])
	return string(text)
}

func readMessage(conn net.Conn) (byte, []byte, error) {
	header := make([]byte, headerLen)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, nil, err
	}
	for _, b := range header[:16] {
		if b != 0xff {
			return 0, nil, errMalformed
		}
	}
	length := int(binary.BigEndian.Uint16(header[16:]))
	if length < headerLen || length > maxMessage {
		return 0, nil, errMalformed
	}
	body := make([]byte, length-headerLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		return 0, nil, err
	}
	return header[18], body, nil
}

func (s *Session) connect(ctx context.Context) error {
	dialCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	conn, err := s.dial(dialCtx, "tcp", s.peer.Address)
	cancel()
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Err != nil {
			err = op.Err
		}
		return fmt.Errorf("can't connect to the router: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	_ = conn.SetDeadline(time.Now().Add(openTimeout))
	if _, err := conn.Write(openMessage(s.peer.LocalAS, holdSeconds, s.peer.RouterID)); err != nil {
		return errors.New("the router closed the connection before the session opened")
	}
	kind, body, err := readMessage(conn)
	if err != nil {
		return errors.New("the router closed the connection before the session opened; check it has this server as a neighbour")
	}
	if kind == typeNotification {
		return errors.New(notificationText(body))
	}
	if kind != typeOpen {
		return errMalformed
	}
	theirs, err := parseOpen(body)
	if err != nil {
		return err
	}
	if theirs.as != s.peer.PeerAS {
		_, _ = conn.Write(message(typeNotification, []byte{2, 2}))
		return fmt.Errorf("the router is AS %d, not AS %d as set here", theirs.as, s.peer.PeerAS)
	}
	hold := time.Duration(min(holdSeconds, int(theirs.hold))) * time.Second
	if theirs.hold != 0 && hold < 3*time.Second {
		_, _ = conn.Write(message(typeNotification, []byte{2, 6}))
		return errors.New("the router's hold time is too short")
	}
	if _, err := conn.Write(message(typeKeepalive, nil)); err != nil {
		return err
	}
	kind, body, err = readMessage(conn)
	if err != nil {
		return errors.New("the router closed the connection while the session opened")
	}
	if kind == typeNotification {
		return errors.New(notificationText(body))
	}
	if kind != typeKeepalive {
		return errMalformed
	}
	_ = conn.SetDeadline(time.Time{})
	// From here stopping is orderly: the routes are taken back before the connection closes.
	stop()

	// Established. One goroutine reads, so the hold timer and the router's errors are seen; this
	// one writes keepalives and route changes.
	received := make(chan error, 1)
	go func() {
		for {
			if hold > 0 {
				_ = conn.SetReadDeadline(time.Now().Add(hold))
			}
			kind, body, err := readMessage(conn)
			switch {
			case err != nil:
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					err = errors.New("heard nothing from the router in time")
				} else {
					err = errors.New("the router closed the connection")
				}
				received <- err
				return
			case kind == typeNotification:
				received <- errors.New(notificationText(body))
				return
			}
			// Keepalives and the router's own routes need no answer.
		}
	}()

	uc := updateContext{localAS: s.peer.LocalAS, internal: s.peer.LocalAS == s.peer.PeerAS, fourOctet: theirs.fourOctet,
		nextHop4: s.peer.NextHop, nextHop6: s.peer.NextHop6, community: s.peer.Communities}
	sent := map[netip.Prefix]bool{}
	sync := func() error {
		s.mu.Lock()
		want := make([]netip.Prefix, 0, len(s.want))
		for p := range s.want {
			want = append(want, p)
		}
		s.mu.Unlock()
		slices.SortFunc(want, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
		_ = conn.SetWriteDeadline(time.Now().Add(openTimeout))
		wanted := map[netip.Prefix]bool{}
		for _, p := range want {
			// A router that doesn't carry IPv6 isn't sent IPv6 routes, which would end the session.
			if p.Addr().Is6() && (!theirs.ipv6 || !s.peer.NextHop6.IsValid()) {
				continue
			}
			if p.Addr().Is4() && !s.peer.NextHop.IsValid() {
				continue
			}
			wanted[p] = true
			if !sent[p] {
				if _, err := conn.Write(uc.announce(p)); err != nil {
					return err
				}
				sent[p] = true
			}
		}
		for p := range sent {
			if !wanted[p] {
				if _, err := conn.Write(withdraw(p)); err != nil {
					return err
				}
				delete(sent, p)
			}
		}
		s.setState(true, "Connected", len(sent))
		return nil
	}
	if err := sync(); err != nil {
		return errors.New("the router closed the connection")
	}
	interval := hold / 3
	if interval <= 0 {
		interval = 30 * time.Second
	}
	keepalive := time.NewTicker(interval)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			// Taking the routes back is said before leaving, and closing says it again.
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			for p := range sent {
				_, _ = conn.Write(withdraw(p))
			}
			_, _ = conn.Write(message(typeNotification, []byte{6, 3})) // cease: peer de-configured
			return nil
		case err := <-received:
			return err
		case <-s.notify:
			if err := sync(); err != nil {
				return errors.New("the router closed the connection")
			}
		case <-keepalive.C:
			_ = conn.SetWriteDeadline(time.Now().Add(openTimeout))
			if _, err := conn.Write(message(typeKeepalive, nil)); err != nil {
				return errors.New("the router closed the connection")
			}
		}
	}
}

// Package trace follows the path to a host over and over, like a traceroute that doesn't stop, to show
// which hop adds delay or loses packets.
package trace

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	udpBasePort = 33434
	probeGap    = 15 * time.Millisecond
	replyWait   = 2500 * time.Millisecond
	protoICMP   = 1
	protoTCP    = 6
	protoUDP    = 17
	protoICMPv6 = 58
)

// ErrNotPermitted means this process can't send raw packets, which tracing needs.
var ErrNotPermitted = errors.New("tracing needs permission to send raw packets (CAP_NET_RAW)")

// Probe is the answer to one packet. Answered is false when nothing came back.
type Probe struct {
	Hop      int
	Address  netip.Addr
	RTT      time.Duration
	Answered bool
}

// Round is one pass along the path.
type Round struct {
	Probes  []Probe
	Reached bool
}

// Tracer sends one round of probes.
type Tracer interface {
	Round(ctx context.Context, target netip.Addr, method string, port, maxHops int) (Round, error)
}

// Engine traces with real packets.
type Engine struct{}

var nextID atomic.Uint32

// reply is what an ICMP message says about a probe it answers.
type reply struct {
	final          bool // From the destination, rather than a router on the way.
	proto          int
	id, seq        int
	srcPort, dPort int
	dest           netip.Addr
}

// parseQuoted reads the original packet quoted inside an ICMP error.
func parseQuoted(data []byte, v6 bool) (reply, bool) {
	var r reply
	var body []byte
	if v6 {
		if len(data) < 48 || data[0]>>4 != 6 {
			return r, false
		}
		r.proto = int(data[6])
		r.dest, _ = netip.AddrFromSlice(data[24:40])
		body = data[40:]
	} else {
		if len(data) < 28 || data[0]>>4 != 4 {
			return r, false
		}
		headerLength := int(data[0]&0x0f) * 4
		if headerLength < 20 || len(data) < headerLength+8 {
			return r, false
		}
		r.proto = int(data[9])
		r.dest, _ = netip.AddrFromSlice(data[16:20])
		body = data[headerLength:]
	}
	switch r.proto {
	case protoICMP, protoICMPv6:
		r.id = int(binary.BigEndian.Uint16(body[4:6]))
		r.seq = int(binary.BigEndian.Uint16(body[6:8]))
	case protoUDP, protoTCP:
		r.srcPort = int(binary.BigEndian.Uint16(body[0:2]))
		r.dPort = int(binary.BigEndian.Uint16(body[2:4]))
	default:
		return r, false
	}
	return r, true
}

// parseReply understands what can come back: an echo reply, or an error quoting a probe.
func parseReply(data []byte, v6 bool) (reply, bool) {
	protocol := protoICMP
	if v6 {
		protocol = protoICMPv6
	}
	message, err := icmp.ParseMessage(protocol, data)
	if err != nil {
		return reply{}, false
	}
	switch body := message.Body.(type) {
	case *icmp.Echo:
		if message.Type != ipv4.ICMPTypeEchoReply && message.Type != ipv6.ICMPTypeEchoReply {
			return reply{}, false
		}
		return reply{final: true, proto: protocol, id: body.ID, seq: body.Seq}, true
	case *icmp.TimeExceeded:
		return parseQuoted(body.Data, v6)
	case *icmp.DstUnreach:
		r, ok := parseQuoted(body.Data, v6)
		r.final = ok // Only the end of the line says so, or a router refusing to go on.
		return r, ok
	}
	return reply{}, false
}

func listen(v6 bool) (*icmp.PacketConn, error) {
	network, address := "ip4:icmp", "0.0.0.0"
	if v6 {
		network, address = "ip6:ipv6-icmp", "::"
	}
	conn, err := icmp.ListenPacket(network, address)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		return nil, ErrNotPermitted
	}
	return conn, err
}

// Round sends one probe per hop, from the nearest outwards, and collects what comes back.
func (Engine) Round(ctx context.Context, target netip.Addr, method string, port, maxHops int) (Round, error) {
	target = target.Unmap()
	v6 := target.Is6()
	conn, err := listen(v6)
	if err != nil {
		return Round{}, err
	}
	defer conn.Close()
	id := int(nextID.Add(1)&0x7fff) | 0x4000
	var mu sync.Mutex
	sent := map[int]time.Time{}
	answers := map[int]Probe{}
	ports := map[int]int{} // Our source port, for finding which hop a UDP or TCP answer is for.
	finalHop := 0
	done := make(chan struct{})
	var finish sync.Once
	record := func(hop int, from netip.Addr, final bool, at time.Time) {
		mu.Lock()
		defer mu.Unlock()
		start, ok := sent[hop]
		if !ok {
			return
		}
		if _, seen := answers[hop]; !seen {
			answers[hop] = Probe{Hop: hop, Address: from.Unmap(), RTT: at.Sub(start), Answered: true}
		}
		// A router refusing to forward also ends the path, but it isn't the destination.
		if final && from.Unmap() == target && (finalHop == 0 || hop < finalHop) {
			finalHop = hop
		}
		if finalHop != 0 {
			for h := 1; h <= finalHop; h++ {
				if _, seen := answers[h]; !seen {
					return
				}
			}
			finish.Do(func() { close(done) })
		}
	}
	listening, stop := context.WithCancel(ctx)
	defer stop()
	var reader sync.WaitGroup
	reader.Add(1)
	go func() {
		defer reader.Done()
		buffer := make([]byte, 1500)
		for listening.Err() == nil {
			if err := conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
				return
			}
			n, peer, err := conn.ReadFrom(buffer)
			if err != nil {
				continue
			}
			at := time.Now()
			from, ok := addrOf(peer)
			if !ok {
				continue
			}
			r, ok := parseReply(buffer[:n], v6)
			if !ok {
				continue
			}
			hop := 0
			switch method {
			case "icmp":
				if (r.proto != protoICMP && r.proto != protoICMPv6) || r.id != id {
					continue
				}
				hop = r.seq
			default:
				wanted := protoUDP
				if method == "tcp" {
					wanted = protoTCP
				}
				if r.proto != wanted || r.dest.Unmap() != target {
					continue
				}
				mu.Lock()
				hop = ports[r.srcPort]
				mu.Unlock()
			}
			if hop > 0 {
				record(hop, from, r.final, at)
			}
		}
	}()
	var senders sync.WaitGroup
	round, cancel := context.WithTimeout(ctx, time.Duration(maxHops)*probeGap+replyWait)
	defer cancel()
	sendFailure := error(nil)
sending:
	for hop := 1; hop <= maxHops; hop++ {
		mu.Lock()
		stopNow := finalHop != 0 && hop > finalHop
		sent[hop] = time.Now()
		mu.Unlock()
		if stopNow {
			mu.Lock()
			delete(sent, hop)
			mu.Unlock()
			break
		}
		var err error
		switch method {
		case "icmp":
			err = sendEcho(conn, target, id, hop)
		case "udp":
			err = sendUDP(target, hop, func(p int) { mu.Lock(); ports[p] = hop; mu.Unlock() })
		case "tcp":
			senders.Add(1)
			hopNow := hop
			go func() {
				defer senders.Done()
				sendTCP(round, target, port, hopNow, func(p int) { mu.Lock(); ports[p] = hopNow; mu.Unlock() }, func(at time.Time) { record(hopNow, target, true, at) })
			}()
		default:
			return Round{}, fmt.Errorf("unknown method %q", method)
		}
		if err != nil {
			// A hop's packet that couldn't leave is the same as a lost one, unless none could.
			if hop == 1 {
				sendFailure = err
				break sending
			}
		}
		select {
		case <-time.After(probeGap):
		case <-done:
		case <-ctx.Done():
			break sending
		}
	}
	if sendFailure != nil {
		stop()
		reader.Wait()
		senders.Wait()
		return Round{}, fmt.Errorf("send: %w", sendFailure)
	}
	select {
	case <-done:
	case <-time.After(replyWait):
	case <-ctx.Done():
	}
	cancel()
	stop()
	reader.Wait()
	senders.Wait()
	mu.Lock()
	defer mu.Unlock()
	return assemble(answers, finalHop, maxHops), nil
}

// assemble lists each hop in order. Without reaching the destination, silence after the last answer
// says nothing more than one row of it does.
func assemble(answers map[int]Probe, finalHop, maxHops int) Round {
	last := finalHop
	if last == 0 {
		for hop := range answers {
			last = max(last, hop)
		}
		if last < maxHops {
			last++
		}
	}
	out := Round{Reached: finalHop != 0, Probes: make([]Probe, 0, last)}
	for hop := 1; hop <= last; hop++ {
		if probe, ok := answers[hop]; ok {
			out.Probes = append(out.Probes, probe)
		} else {
			out.Probes = append(out.Probes, Probe{Hop: hop})
		}
	}
	return out
}

func addrOf(peer net.Addr) (netip.Addr, bool) {
	switch a := peer.(type) {
	case *net.IPAddr:
		addr, ok := netip.AddrFromSlice(a.IP)
		return addr.Unmap(), ok
	case *net.UDPAddr:
		addr, ok := netip.AddrFromSlice(a.IP)
		return addr.Unmap(), ok
	}
	return netip.Addr{}, false
}

func sendEcho(conn *icmp.PacketConn, target netip.Addr, id, hop int) error {
	var kind icmp.Type = ipv4.ICMPTypeEcho
	if target.Is6() {
		kind = ipv6.ICMPTypeEchoRequest
		if err := conn.IPv6PacketConn().SetHopLimit(hop); err != nil {
			return err
		}
	} else if err := conn.IPv4PacketConn().SetTTL(hop); err != nil {
		return err
	}
	payload := make([]byte, 32)
	copy(payload, "NOCOne path monitor")
	data, err := (&icmp.Message{Type: kind, Body: &icmp.Echo{ID: id, Seq: hop, Data: payload}}).Marshal(nil)
	if err != nil {
		return err
	}
	_, err = conn.WriteTo(data, &net.IPAddr{IP: target.AsSlice()})
	return err
}

func sendUDP(target netip.Addr, hop int, note func(int)) error {
	sock, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(target, uint16(udpBasePort+hop))))
	if err != nil {
		return err
	}
	// Closed once the round's answers could have come: errors arrive at the raw socket, not this one.
	go func() {
		time.Sleep(replyWait + time.Second)
		sock.Close()
	}()
	if target.Is6() {
		err = ipv6.NewConn(sock).SetHopLimit(hop)
	} else {
		err = ipv4.NewConn(sock).SetTTL(hop)
	}
	if err != nil {
		return err
	}
	if local, ok := sock.LocalAddr().(*net.UDPAddr); ok {
		note(local.Port)
	}
	_, err = sock.Write(make([]byte, 32))
	return err
}

// sendTCP opens a connection with a short TTL. Reaching the host, or being refused by it, ends the path.
func sendTCP(ctx context.Context, target netip.Addr, port, hop int, note func(int), reached func(time.Time)) {
	dialer := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
		var failed error
		err := raw.Control(func(fd uintptr) {
			if target.Is6() {
				failed = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS, hop)
			} else {
				failed = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TTL, hop)
			}
			if failed != nil {
				return
			}
			// Binding now gives the source port before connecting, to recognise the routers' answers.
			if target.Is6() {
				failed = syscall.Bind(int(fd), &syscall.SockaddrInet6{})
			} else {
				failed = syscall.Bind(int(fd), &syscall.SockaddrInet4{})
			}
			if failed != nil {
				return
			}
			name, err := syscall.Getsockname(int(fd))
			if err != nil {
				failed = err
				return
			}
			switch a := name.(type) {
			case *syscall.SockaddrInet4:
				note(a.Port)
			case *syscall.SockaddrInet6:
				note(a.Port)
			}
		})
		if err != nil {
			return err
		}
		return failed
	}}
	sock, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(target.String(), strconv.Itoa(port)))
	at := time.Now()
	if err == nil {
		sock.Close()
		reached(at)
		return
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		reached(at)
	}
}

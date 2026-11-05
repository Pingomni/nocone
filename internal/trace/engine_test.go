package trace

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// quoted builds the start of an original packet, as a router quotes it back.
func quoted(proto byte, dest [4]byte, first, second uint16) []byte {
	out := make([]byte, 28)
	out[0] = 0x45
	out[9] = proto
	copy(out[16:20], dest[:])
	if proto == protoICMP {
		binary.BigEndian.PutUint16(out[24:], first)
		binary.BigEndian.PutUint16(out[26:], second)
	} else {
		binary.BigEndian.PutUint16(out[20:], first)
		binary.BigEndian.PutUint16(out[22:], second)
	}
	return out
}

func TestReadingWhatComesBack(t *testing.T) {
	dest := [4]byte{192, 0, 2, 9}
	data, err := (&icmp.Message{Type: ipv4.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quoted(protoICMP, dest, 0x4001, 7)}}).Marshal(nil)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := parseReply(data, false)
	if !ok || r.final || r.proto != protoICMP || r.id != 0x4001 || r.seq != 7 || r.dest != netip.AddrFrom4(dest) {
		t.Errorf("exceeded: %+v %v", r, ok)
	}
	data, _ = (&icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 0x4001, Seq: 9}}).Marshal(nil)
	if r, ok = parseReply(data, false); !ok || !r.final || r.id != 0x4001 || r.seq != 9 {
		t.Errorf("echo reply: %+v %v", r, ok)
	}
	// Someone else's ping to us isn't an answer.
	data, _ = (&icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: 1, Seq: 1}}).Marshal(nil)
	if _, ok = parseReply(data, false); ok {
		t.Error("took an echo request as a reply")
	}
	data, _ = (&icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 3, Body: &icmp.DstUnreach{Data: quoted(protoUDP, dest, 50000, 33440)}}).Marshal(nil)
	if r, ok = parseReply(data, false); !ok || !r.final || r.srcPort != 50000 || r.dPort != 33440 {
		t.Errorf("port unreachable: %+v %v", r, ok)
	}
	for _, bad := range [][]byte{nil, {1, 2, 3}} {
		if _, ok := parseReply(bad, false); ok {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, short := range [][]byte{nil, make([]byte, 10), make([]byte, 28)} {
		if _, ok := parseQuoted(short, false); ok {
			t.Errorf("accepted quoted %v", short)
		}
	}
	six := make([]byte, 48)
	six[0], six[6] = 0x60, protoICMPv6
	binary.BigEndian.PutUint16(six[44:], 0x4002)
	binary.BigEndian.PutUint16(six[46:], 3)
	if r, ok := parseQuoted(six, true); !ok || r.id != 0x4002 || r.seq != 3 {
		t.Errorf("v6: %+v %v", r, ok)
	}
}

func TestAssemblingARound(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	answers := map[int]Probe{1: {Hop: 1, Address: a, Answered: true}, 3: {Hop: 3, Address: a, Answered: true}}
	r := assemble(answers, 3, 30)
	if !r.Reached || len(r.Probes) != 3 || r.Probes[1].Answered || !r.Probes[2].Answered {
		t.Errorf("reached: %+v", r)
	}
	r = assemble(answers, 0, 30)
	if r.Reached || len(r.Probes) != 4 || r.Probes[3].Answered {
		t.Errorf("not reached: %+v", r)
	}
	if r = assemble(map[int]Probe{}, 0, 30); len(r.Probes) != 1 || r.Probes[0].Answered {
		t.Errorf("nothing: %+v", r)
	}
	if r = assemble(map[int]Probe{5: {Hop: 5, Answered: true}}, 0, 5); len(r.Probes) != 5 {
		t.Errorf("at the limit: %+v", r)
	}
}

// Sends real packets. Run with NOCONE_TEST_TRACE set to a host, from a binary with CAP_NET_RAW.
func TestARealTrace(t *testing.T) {
	host := os.Getenv("NOCONE_TEST_TRACE")
	target := netip.MustParseAddr("127.0.0.1")
	if host != "" {
		target = netip.MustParseAddr(host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, method := range []string{"icmp", "udp", "tcp"} {
		r, err := Engine{}.Round(ctx, target, method, 443, 30)
		if errors.Is(err, ErrNotPermitted) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		t.Logf("%s reached=%v", method, r.Reached)
		for _, p := range r.Probes {
			t.Logf("  %2d %-40v %v", p.Hop, p.Address, p.RTT.Round(time.Microsecond))
		}
		if host == "" && (!r.Reached || len(r.Probes) != 1 || r.Probes[0].Address != target) {
			t.Errorf("%s on loopback: %+v", method, r)
		}
	}
}

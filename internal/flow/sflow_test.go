package flow

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func words(values ...uint32) []byte {
	var out []byte
	for _, v := range values {
		out = binary.BigEndian.AppendUint32(out, v)
	}
	return out
}

func padded(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// ipv4TCP is an IPv4 packet with a TCP header: a SYN from src to dst.
func ipv4TCP(src, dst string, srcPort, dstPort uint16, flags byte) []byte {
	ip := []byte{0x45, 0, 0, 40, 0, 0, 0x40, 0, 64, 6, 0, 0}
	s, d := netip.MustParseAddr(src).As4(), netip.MustParseAddr(dst).As4()
	ip = append(append(ip, s[:]...), d[:]...)
	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp, srcPort)
	binary.BigEndian.PutUint16(tcp[2:], dstPort)
	tcp[12], tcp[13] = 0x50, flags
	return append(ip, tcp...)
}

func ethernet(ethertype uint16, vlan bool, payload []byte) []byte {
	frame := make([]byte, 12)
	if vlan {
		frame = append(frame, 0x81, 0x00, 0x00, 0x64)
	}
	frame = binary.BigEndian.AppendUint16(frame, ethertype)
	return append(frame, payload...)
}

func rawHeaderRecord(headerProtocol uint32, frameLength uint32, header []byte) []byte {
	body := append(words(headerProtocol, frameLength, 4, uint32(len(header))), padded(header)...)
	return append(words(sflowRawHeader, uint32(len(body))), body...)
}

func flowSample(expanded bool, rate uint32, records ...[]byte) []byte {
	var body []byte
	if expanded {
		body = words(1, 0, 7, rate, 1000, 0, 0, 1, 0, 2, uint32(len(records)))
	} else {
		body = words(1, 7, rate, 1000, 0, 1, 2, uint32(len(records)))
	}
	for _, r := range records {
		body = append(body, r...)
	}
	kind := uint32(sflowFlowSample)
	if expanded {
		kind = sflowExpandedFlowSample
	}
	return append(words(kind, uint32(len(body))), body...)
}

func datagram(samples ...[]byte) []byte {
	out := words(5, 1, 0xc0000201, 0, 1, 1000, uint32(len(samples)))
	for _, s := range samples {
		out = append(out, s...)
	}
	return out
}

func TestSflowSamplesBecomeFlows(t *testing.T) {
	syn := ipv4TCP("198.51.100.7", "203.0.113.10", 40000, 443, 0x02)
	counters := append(words(2, 8), words(0, 0)...) // a counter sample, skipped
	v6 := make([]byte, 40)
	v6[0], v6[6] = 0x60, 17
	copy(v6[8:], netip.MustParseAddr("2001:db8::7").AsSlice())
	copy(v6[24:], netip.MustParseAddr("2001:db8::10").AsSlice())
	v6 = append(v6, 0x00, 0x35, 0xc3, 0x50, 0, 8, 0, 0) // UDP 53 -> 50000
	sampled := append(words(sflowSampledIPv4, 32), append(words(1400, 17), append(append([]byte{198, 51, 100, 9}, 203, 0, 113, 10), words(123, 44321, 0, 0)...)...)...)
	mpls := append([]byte{0, 1, 0x01, 64}, syn...) // one label, marked bottom of stack

	packet := datagram(
		flowSample(false, 2000, rawHeaderRecord(sflowHeaderEthernet, 64, ethernet(0x0800, true, syn))),
		counters,
		flowSample(true, 1000, rawHeaderRecord(sflowHeaderEthernet, 100, ethernet(0x86dd, false, v6))),
		flowSample(false, 500, sampled),
		flowSample(false, 100, rawHeaderRecord(sflowHeaderEthernet, 80, ethernet(0x8847, false, mpls))),
		flowSample(false, 100, rawHeaderRecord(sflowHeaderEthernet, 60, ethernet(0x0806, false, make([]byte, 28)))), // ARP, skipped
		flowSample(false, 0, rawHeaderRecord(sflowHeaderIPv4, 40, syn)),
	)
	got, err := NewDecoder().Decode(packet)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("%d records: %+v", len(got), got)
	}
	// Each sample stands for as many packets as the sampling rate, of the sampled packet's size.
	first := got[0]
	if first.Src.String() != "198.51.100.7" || first.Dst.String() != "203.0.113.10" || first.Protocol != 6 || first.SrcPort != 40000 || first.DstPort != 443 ||
		first.TCPFlags != 0x02 || first.Packets != 2000 || first.Bytes != 64*2000 {
		t.Fatalf("tagged IPv4 %+v", first)
	}
	if second := got[1]; second.Src.String() != "2001:db8::7" || second.Dst.String() != "2001:db8::10" || second.Protocol != 17 || second.SrcPort != 53 || second.DstPort != 50000 || second.Packets != 1000 {
		t.Fatalf("IPv6 %+v", second)
	}
	if third := got[2]; third.Src.String() != "198.51.100.9" || third.SrcPort != 123 || third.DstPort != 44321 || third.Bytes != 1400*500 {
		t.Fatalf("sampled IPv4 %+v", third)
	}
	if fourth := got[3]; fourth.Dst.String() != "203.0.113.10" || fourth.DstPort != 443 || fourth.Packets != 100 {
		t.Fatalf("under MPLS %+v", fourth)
	}
	if fifth := got[4]; fifth.Packets != 1 || fifth.Bytes != 40 {
		t.Fatalf("a rate of zero counts as one: %+v", fifth)
	}
	// NetFlow version 5 still reads as itself.
	if flows, err := NewDecoder().Decode(v5Packet(1, "192.0.2.1", "192.0.2.2", 80, 10, 1000)); err != nil || len(flows) != 1 {
		t.Fatalf("NetFlow v5 after sFlow: %v %v", flows, err)
	}
}

func TestSflowCutShortIsRefusedNotRead(t *testing.T) {
	whole := datagram(flowSample(false, 2000, rawHeaderRecord(sflowHeaderEthernet, 64, ethernet(0x0800, false, ipv4TCP("198.51.100.7", "203.0.113.10", 1, 2, 2)))))
	for cut := range len(whole) {
		records, _ := NewDecoder().Decode(whole[:cut])
		for _, r := range records {
			if !r.Src.IsValid() || !r.Dst.IsValid() {
				t.Fatalf("cut at %d gave %+v", cut, r)
			}
		}
	}
	// A datagram claiming a million samples isn't believed.
	if _, err := NewDecoder().Decode(words(5, 1, 0, 0, 0, 0, 1000000)); err == nil {
		t.Fatal("accepted a million samples")
	}
}

func FuzzSflow(f *testing.F) {
	f.Add(datagram(flowSample(false, 2000, rawHeaderRecord(sflowHeaderEthernet, 64, ethernet(0x0800, true, ipv4TCP("198.51.100.7", "203.0.113.10", 1, 2, 2))))))
	f.Add(datagram(flowSample(true, 1, rawHeaderRecord(sflowHeaderIPv6, 64, make([]byte, 60)))))
	f.Fuzz(func(t *testing.T, packet []byte) { _, _ = decodeSflow(packet) })
}

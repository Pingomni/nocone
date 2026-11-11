package flow

import (
	"encoding/binary"
	"net/netip"
)

// sFlow version 5 (sflow.org). A switch sends one packet in every N it forwards, as the first
// bytes of the packet itself, so each sample stands for N packets of its size. Only flow samples
// are read; interface counters, which SNMP already collects, are skipped.

const (
	sflowFlowSample         = 1
	sflowExpandedFlowSample = 3
	sflowRawHeader          = 1
	sflowSampledIPv4        = 3
	sflowSampledIPv6        = 4
	sflowHeaderEthernet     = 1
	sflowHeaderIPv4         = 11
	sflowHeaderIPv6         = 12
	maxSflowSamples         = 512
)

// isSflow says whether a packet starts as an sFlow version 5 datagram does: a 32-bit 5, where
// NetFlow version 5 has a 16-bit one.
func isSflow(packet []byte) bool {
	return len(packet) >= 8 && binary.BigEndian.Uint32(packet) == 5
}

// reader walks the 32-bit words sFlow is made of. After running out it returns zeros and stays failed.
type reader struct {
	b      []byte
	failed bool
}

func (r *reader) u32() uint32 {
	if len(r.b) < 4 {
		r.failed, r.b = true, nil
		return 0
	}
	v := binary.BigEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *reader) take(n int) []byte {
	if n < 0 || len(r.b) < n {
		r.failed, r.b = true, nil
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

// opaque takes n bytes and the padding that rounds them up to a word.
func (r *reader) opaque(n int) []byte {
	out := r.take(n)
	if pad := (4 - n%4) % 4; pad > 0 && !r.failed {
		r.take(min(pad, len(r.b)))
	}
	return out
}

func decodeSflow(packet []byte) ([]Record, error) {
	r := &reader{b: packet}
	r.u32() // version
	switch r.u32() {
	case 1:
		r.take(4)
	case 2:
		r.take(16)
	default:
		return nil, errMalformed
	}
	r.u32() // sub-agent
	r.u32() // sequence
	r.u32() // uptime
	samples := int(r.u32())
	if r.failed || samples > maxSflowSamples {
		return nil, errMalformed
	}
	var out []Record
	for range samples {
		kind := r.u32()
		body := r.take(int(r.u32()))
		if r.failed {
			return out, errMalformed
		}
		// The top 20 bits name an enterprise; zero is the standard's own formats.
		if kind>>12 != 0 || (kind != sflowFlowSample && kind != sflowExpandedFlowSample) {
			continue
		}
		out = sflowSample(body, kind == sflowExpandedFlowSample, out)
		if len(out) > maxRecordsPerPacket {
			break
		}
	}
	return out, nil
}

func sflowSample(body []byte, expanded bool, out []Record) []Record {
	r := &reader{b: body}
	r.u32() // sequence
	r.u32() // source
	if expanded {
		r.u32()
	}
	rate := uint64(r.u32())
	r.u32() // pool
	r.u32() // drops
	r.u32() // input
	r.u32() // output
	if expanded {
		r.u32()
		r.u32()
	}
	records := int(r.u32())
	if r.failed || records > 64 {
		return out
	}
	if rate == 0 {
		rate = 1
	}
	for range records {
		format := r.u32()
		data := r.take(int(r.u32()))
		if r.failed {
			return out
		}
		var rec Record
		var length uint64
		ok := false
		switch format {
		case sflowRawHeader:
			rec, length, ok = sflowHeader(data)
		case sflowSampledIPv4:
			rec, length, ok = sflowSampledIP(data, 4)
		case sflowSampledIPv6:
			rec, length, ok = sflowSampledIP(data, 16)
		}
		if !ok {
			continue
		}
		rec.Packets = rate
		rec.Bytes = addCapped(0, mulCapped(length, rate))
		// One sample is one packet, however many ways the switch describes it.
		return append(out, rec)
	}
	return out
}

func mulCapped(a, b uint64) uint64 {
	const limit = 1 << 62
	if a != 0 && b > limit/a {
		return limit
	}
	return a * b
}

// sflowSampledIP reads the short form some agents send instead of the packet's own header.
func sflowSampledIP(data []byte, addrLen int) (Record, uint64, bool) {
	r := &reader{b: data}
	length := uint64(r.u32())
	protocol := r.u32()
	src, okSrc := netip.AddrFromSlice(r.take(addrLen))
	dst, okDst := netip.AddrFromSlice(r.take(addrLen))
	srcPort, dstPort, flags := r.u32(), r.u32(), r.u32()
	if r.failed || !okSrc || !okDst {
		return Record{}, 0, false
	}
	return Record{Src: src, Dst: dst, Protocol: uint8(protocol), SrcPort: uint16(srcPort), DstPort: uint16(dstPort), TCPFlags: uint8(flags)}, length, true
}

// sflowHeader reads a sampled packet's first bytes: Ethernet, any VLAN tags and MPLS labels, then
// IPv4 or IPv6 and the ports and TCP flags behind it.
func sflowHeader(data []byte) (Record, uint64, bool) {
	r := &reader{b: data}
	protocol := r.u32()
	frame := uint64(r.u32())
	r.u32() // stripped
	header := r.opaque(int(r.u32()))
	if r.failed {
		return Record{}, 0, false
	}
	switch protocol {
	case sflowHeaderIPv4, sflowHeaderIPv6:
	case sflowHeaderEthernet:
		if len(header) < 14 {
			return Record{}, 0, false
		}
		ethertype := binary.BigEndian.Uint16(header[12:])
		header = header[14:]
		for range 4 {
			if ethertype != 0x8100 && ethertype != 0x88a8 && ethertype != 0x9100 {
				break
			}
			if len(header) < 4 {
				return Record{}, 0, false
			}
			ethertype = binary.BigEndian.Uint16(header[2:])
			header = header[4:]
		}
		switch ethertype {
		case 0x0800, 0x86dd:
		case 0x8847, 0x8848:
			// MPLS: labels until the one marked as the bottom, then IP, told apart by its first digit.
			for range 8 {
				if len(header) < 4 {
					return Record{}, 0, false
				}
				bottom := header[2]&1 == 1
				header = header[4:]
				if bottom {
					break
				}
			}
		default:
			return Record{}, 0, false
		}
	default:
		return Record{}, 0, false
	}
	rec, ok := parseIP(header)
	return rec, frame, ok
}

func parseIP(b []byte) (Record, bool) {
	if len(b) < 1 {
		return Record{}, false
	}
	var rec Record
	var next uint8
	fragment := false
	switch b[0] >> 4 {
	case 4:
		ihl := int(b[0]&0x0f) * 4
		if ihl < 20 || len(b) < ihl {
			return Record{}, false
		}
		rec.Src = netip.AddrFrom4([4]byte(b[12:16]))
		rec.Dst = netip.AddrFrom4([4]byte(b[16:20]))
		next = b[9]
		fragment = binary.BigEndian.Uint16(b[6:])&0x1fff != 0
		b = b[ihl:]
	case 6:
		if len(b) < 40 {
			return Record{}, false
		}
		rec.Src = netip.AddrFrom16([16]byte(b[8:24]))
		rec.Dst = netip.AddrFrom16([16]byte(b[24:40]))
		next = b[6]
		b = b[40:]
		// Extension headers: skip the common ones to reach the transport.
		for range 6 {
			if next != 0 && next != 43 && next != 60 && next != 44 {
				break
			}
			if len(b) < 8 {
				rec.Protocol = next
				return rec, true
			}
			length := (int(b[1]) + 1) * 8
			if next == 44 {
				length = 8
				fragment = fragment || binary.BigEndian.Uint16(b[2:])&0xfff8 != 0
			}
			next = b[0]
			if len(b) < length {
				rec.Protocol = next
				return rec, true
			}
			b = b[length:]
		}
	default:
		return Record{}, false
	}
	rec.Protocol = next
	// Only a packet's first fragment has its ports.
	if fragment {
		return rec, true
	}
	switch next {
	case 6:
		if len(b) >= 14 {
			rec.SrcPort, rec.DstPort, rec.TCPFlags = binary.BigEndian.Uint16(b), binary.BigEndian.Uint16(b[2:]), b[13]
		}
	case 17, 132:
		if len(b) >= 4 {
			rec.SrcPort, rec.DstPort = binary.BigEndian.Uint16(b), binary.BigEndian.Uint16(b[2:])
		}
	}
	return rec, true
}

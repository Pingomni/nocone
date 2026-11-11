// Package flow receives NetFlow v5, NetFlow v9 and IPFIX, and keeps each device's top talkers.
package flow

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

// Record is one flow as reported by an exporter, with sampling already accounted for.
type Record struct {
	Src, Dst netip.Addr
	Protocol uint8
	SrcPort  uint16
	DstPort  uint16
	// TCPFlags are the flags seen over the flow, ORed together.
	TCPFlags uint8
	Bytes    uint64
	Packets  uint64
}

// Field numbers shared by NetFlow v9 and IPFIX.
const (
	fieldBytes    = 1
	fieldPackets  = 2
	fieldProtocol = 4
	fieldTCPFlags = 6
	fieldSrcPort  = 7
	fieldSrcV4    = 8
	fieldDstPort  = 11
	fieldDstV4    = 12
	fieldSrcV6    = 27
	fieldDstV6    = 28
	fieldSampling = 34
)

const (
	maxTemplatesPerExporter = 512
	maxTemplateFields       = 128
	maxRecordsPerPacket     = 5000
	v5HeaderSize            = 24
	v5RecordSize            = 48
	v5MaxRecords            = 30
	varLength               = 0xFFFF
)

var errMalformed = errors.New("malformed flow packet")

type templateField struct {
	id, length uint16
}

type templateKey struct {
	domain uint32
	id     uint16
}

// Decoder parses packets from one exporter, whose templates it remembers.
// Packets come from the network unauthenticated, so nothing in them is trusted for a size.
type Decoder struct {
	templates map[templateKey][]templateField
	// sampling holds the rate an exporter announced, per observation domain.
	sampling map[uint32]uint64
}

// NewDecoder creates a Decoder.
func NewDecoder() *Decoder {
	return &Decoder{templates: map[templateKey][]templateField{}, sampling: map[uint32]uint64{}}
}

// Decode returns the flows in a packet. Data for a template not seen yet can't be read, and is skipped.
func (d *Decoder) Decode(packet []byte) ([]Record, error) {
	if len(packet) < 2 {
		return nil, errMalformed
	}
	if isSflow(packet) {
		return decodeSflow(packet)
	}
	switch binary.BigEndian.Uint16(packet) {
	case 5:
		return decodeV5(packet)
	case 9:
		return d.decodeV9(packet)
	case 10:
		return d.decodeIPFIX(packet)
	}
	return nil, errMalformed
}

func decodeV5(packet []byte) ([]Record, error) {
	if len(packet) < v5HeaderSize {
		return nil, errMalformed
	}
	count := int(binary.BigEndian.Uint16(packet[2:]))
	if count > v5MaxRecords || len(packet) < v5HeaderSize+count*v5RecordSize {
		return nil, errMalformed
	}
	// The top two bits give the sampling mode and the rest its interval.
	sampling := uint64(binary.BigEndian.Uint16(packet[22:]) & 0x3FFF)
	if sampling == 0 {
		sampling = 1
	}
	out := make([]Record, 0, count)
	for i := range count {
		r := packet[v5HeaderSize+i*v5RecordSize:]
		out = append(out, Record{
			Src:      netip.AddrFrom4([4]byte(r[0:4])),
			Dst:      netip.AddrFrom4([4]byte(r[4:8])),
			Packets:  uint64(binary.BigEndian.Uint32(r[16:])) * sampling,
			Bytes:    uint64(binary.BigEndian.Uint32(r[20:])) * sampling,
			SrcPort:  binary.BigEndian.Uint16(r[32:]),
			DstPort:  binary.BigEndian.Uint16(r[34:]),
			TCPFlags: r[37],
			Protocol: r[38],
		})
	}
	return out, nil
}

func (d *Decoder) decodeV9(packet []byte) ([]Record, error) {
	const headerSize = 20
	if len(packet) < headerSize {
		return nil, errMalformed
	}
	return d.decodeSets(packet[headerSize:], binary.BigEndian.Uint32(packet[16:]), 0, 1, false)
}

func (d *Decoder) decodeIPFIX(packet []byte) ([]Record, error) {
	const headerSize = 16
	if len(packet) < headerSize {
		return nil, errMalformed
	}
	total := int(binary.BigEndian.Uint16(packet[2:]))
	if total < headerSize || total > len(packet) {
		return nil, errMalformed
	}
	return d.decodeSets(packet[headerSize:total], binary.BigEndian.Uint32(packet[12:]), 2, 3, true)
}

// decodeSets walks the sets of a packet. The two formats differ only in their template set numbers
// and in IPFIX's enterprise fields and variable lengths.
func (d *Decoder) decodeSets(body []byte, domain uint32, templateSet, optionsSet uint16, ipfix bool) ([]Record, error) {
	var out []Record
	for len(body) >= 4 {
		id := binary.BigEndian.Uint16(body)
		length := int(binary.BigEndian.Uint16(body[2:]))
		if length < 4 || length > len(body) {
			return out, errMalformed
		}
		set := body[4:length]
		body = body[length:]
		switch {
		case !ipfix && id == 0, ipfix && id == templateSet:
			if err := d.readTemplates(set, domain, ipfix); err != nil {
				return out, err
			}
		case !ipfix && id == 1, ipfix && id == optionsSet:
			d.readOptionsTemplates(set, domain, ipfix)
		case id >= 256:
			out = d.readData(set, domain, id, out, ipfix)
			if len(out) > maxRecordsPerPacket {
				return out[:maxRecordsPerPacket], nil
			}
		}
	}
	return out, nil
}

func (d *Decoder) store(key templateKey, fields []templateField) {
	if _, known := d.templates[key]; !known && len(d.templates) >= maxTemplatesPerExporter {
		return
	}
	d.templates[key] = fields
}

func (d *Decoder) readTemplates(set []byte, domain uint32, ipfix bool) error {
	for len(set) >= 4 {
		id := binary.BigEndian.Uint16(set)
		count := int(binary.BigEndian.Uint16(set[2:]))
		set = set[4:]
		if count == 0 { // an IPFIX template withdrawal
			delete(d.templates, templateKey{domain, id})
			continue
		}
		if id < 256 || count > maxTemplateFields {
			return errMalformed
		}
		fields, rest, err := readFields(set, count, ipfix)
		if err != nil {
			return err
		}
		set = rest
		d.store(templateKey{domain, id}, fields)
	}
	return nil
}

func readFields(set []byte, count int, ipfix bool) ([]templateField, []byte, error) {
	fields := make([]templateField, 0, count)
	for range count {
		if len(set) < 4 {
			return nil, nil, errMalformed
		}
		id, length := binary.BigEndian.Uint16(set), binary.BigEndian.Uint16(set[2:])
		set = set[4:]
		enterprise := false
		if ipfix && id&0x8000 != 0 {
			if len(set) < 4 {
				return nil, nil, errMalformed
			}
			set = set[4:]
			enterprise = true
		}
		if enterprise {
			id = 0 // someone's own field, which must not be mistaken for a standard one
		}
		fields = append(fields, templateField{id: id, length: length})
	}
	return fields, set, nil
}

// readOptionsTemplates learns where an exporter reports its sampling rate. Options templates are the
// same shape in both formats but for a header, and scope fields are read as any others.
func (d *Decoder) readOptionsTemplates(set []byte, domain uint32, ipfix bool) {
	for len(set) >= 6 {
		id := binary.BigEndian.Uint16(set)
		first, second := int(binary.BigEndian.Uint16(set[2:])), int(binary.BigEndian.Uint16(set[4:]))
		set = set[6:]
		count := first
		if !ipfix {
			count = first/4 + second/4 // v9 gives scope and option lengths in bytes
		}
		if id < 256 || count == 0 || count > maxTemplateFields {
			return
		}
		fields, rest, err := readFields(set, count, ipfix)
		if err != nil {
			return
		}
		set = rest
		d.store(templateKey{domain, id}, fields)
	}
}

func (d *Decoder) readData(set []byte, domain uint32, id uint16, out []Record, ipfix bool) []Record {
	fields, known := d.templates[templateKey{domain, id}]
	if !known {
		return out
	}
	for len(set) > 0 {
		rec := Record{}
		isFlow, hasAddress := false, false
		start := len(set)
		for _, f := range fields {
			length := int(f.length)
			if f.length == varLength {
				if !ipfix || len(set) < 1 {
					return out
				}
				length = int(set[0])
				set = set[1:]
				if length == 255 {
					if len(set) < 2 {
						return out
					}
					length = int(binary.BigEndian.Uint16(set))
					set = set[2:]
				}
			}
			if length > len(set) {
				return out // the rest is padding, or the record is cut short
			}
			value := set[:length]
			set = set[length:]
			switch f.id {
			case fieldBytes:
				rec.Bytes, isFlow = readUint(value), true
			case fieldPackets:
				rec.Packets = readUint(value)
			case fieldProtocol:
				rec.Protocol = uint8(readUint(value))
			case fieldDstPort:
				rec.DstPort = uint16(readUint(value))
			case fieldSrcPort:
				rec.SrcPort = uint16(readUint(value))
			case fieldTCPFlags:
				rec.TCPFlags = uint8(readUint(value))
			case fieldSrcV4, fieldSrcV6:
				if addr, ok := netip.AddrFromSlice(value); ok {
					rec.Src, hasAddress = addr, true
				}
			case fieldDstV4, fieldDstV6:
				if addr, ok := netip.AddrFromSlice(value); ok {
					rec.Dst = addr
				}
			case fieldSampling:
				if rate := readUint(value); rate > 0 {
					d.sampling[domain] = rate
				}
			}
		}
		if len(set) == start {
			return out // a template of nothing but empty fields would never finish
		}
		if isFlow && hasAddress && rec.Dst.IsValid() {
			if rate := d.sampling[domain]; rate > 1 {
				rec.Bytes *= rate
				rec.Packets *= rate
			}
			out = append(out, rec)
			if len(out) > maxRecordsPerPacket {
				return out
			}
		}
	}
	return out
}

func readUint(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

package flow

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

type writer struct{ b []byte }

func (w *writer) u8(v uint8)   { w.b = append(w.b, v) }
func (w *writer) u16(v uint16) { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32) { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) ip(s string) {
	a := netip.MustParseAddr(s).AsSlice()
	w.b = append(w.b, a...)
}

// V5Packet builds a NetFlow v5 packet of one flow.
func v5Packet(sampling uint16, src, dst string, port uint16, packets, bytes uint32) []byte {
	w := &writer{}
	w.u16(5)
	w.u16(1)
	for range 4 {
		w.u32(0) // uptime, seconds, nanoseconds, sequence
	}
	w.u8(0)
	w.u8(0)
	w.u16(sampling)
	w.ip(src)
	w.ip(dst)
	w.u32(0) // next hop
	w.u16(0)
	w.u16(0)
	w.u32(packets)
	w.u32(bytes)
	w.u32(0)
	w.u32(0)
	w.u16(1234)
	w.u16(port)
	w.u8(0)
	w.u8(0)
	w.u8(6) // TCP
	w.u8(0)
	for len(w.b) < v5HeaderSize+v5RecordSize {
		w.u8(0)
	}
	return w.b
}

func templateAndData(version uint16, templateSet uint16, withData bool) []byte {
	w := &writer{}
	w.u16(version)
	if version == 9 {
		w.u16(2)
		w.u32(0)
		w.u32(0)
		w.u32(0)
		w.u32(7)
	} else {
		w.u16(0) // total length, filled in below
		w.u32(0)
		w.u32(0)
		w.u32(7)
	}
	w.u16(templateSet)
	w.u16(4 + 4 + 6*4)
	w.u16(300)
	w.u16(6)
	for _, f := range [][2]uint16{{fieldSrcV4, 4}, {fieldDstV4, 4}, {fieldProtocol, 1}, {fieldDstPort, 2}, {fieldBytes, 8}, {fieldPackets, 4}} {
		w.u16(f[0])
		w.u16(f[1])
	}
	if withData {
		w.u16(300)
		w.u16(4 + 23)
		w.ip("10.0.0.1")
		w.ip("10.0.0.2")
		w.u8(17)
		w.u16(53)
		w.u32(0)
		w.u32(1500)
		w.u32(3)
	}
	if version == 10 {
		binary.BigEndian.PutUint16(w.b[2:], uint16(len(w.b)))
	}
	return w.b
}

func TestDecodeV5AppliesSampling(t *testing.T) {
	got, err := NewDecoder().Decode(v5Packet(10, "192.0.2.1", "198.51.100.2", 443, 5, 1000))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Src.String() != "192.0.2.1" || got[0].DstPort != 443 || got[0].Protocol != 6 || got[0].Bytes != 10000 || got[0].Packets != 50 {
		t.Fatalf("got %+v", got)
	}
}

func TestDecodeTemplatesThenData(t *testing.T) {
	for name, c := range map[string]struct{ version, set uint16 }{"v9": {9, 0}, "IPFIX": {10, 2}} {
		t.Run(name, func(t *testing.T) {
			d := NewDecoder()
			got, err := d.Decode(templateAndData(c.version, c.set, true))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Src.String() != "10.0.0.1" || got[0].Protocol != 17 || got[0].DstPort != 53 || got[0].Bytes != 1500 || got[0].Packets != 3 {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestDataBeforeItsTemplateIsSkipped(t *testing.T) {
	packet := templateAndData(9, 0, true)
	// Change the template set to an unknown type, so that only the data set is understood.
	binary.BigEndian.PutUint16(packet[20:], 200)
	got, err := NewDecoder().Decode(packet)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestEnterpriseFieldIsntMistakenForAStandardOne(t *testing.T) {
	w := &writer{}
	w.u16(10)
	w.u16(0)
	w.u32(0)
	w.u32(0)
	w.u32(1)
	w.u16(2)
	w.u16(4 + 4 + 4 + 4 + 8 + 4)
	w.u16(300)
	w.u16(3 + 1)
	w.u16(fieldSrcV4)
	w.u16(4)
	w.u16(fieldDstV4)
	w.u16(4)
	w.u16(0x8000 | fieldBytes) // vendor's own field number 1
	w.u16(8)
	w.u32(9999)
	w.u16(fieldPackets)
	w.u16(4)
	w.u16(300)
	w.u16(4 + 20)
	w.ip("10.0.0.1")
	w.ip("10.0.0.2")
	w.u32(0)
	w.u32(77)
	w.u32(1)
	binary.BigEndian.PutUint16(w.b[2:], uint16(len(w.b)))
	got, err := NewDecoder().Decode(w.b)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("a vendor's field was read as a byte count: %+v", got)
	}
}

func TestVariableLengthFields(t *testing.T) {
	w := &writer{}
	w.u16(10)
	w.u16(0)
	w.u32(0)
	w.u32(0)
	w.u32(1)
	w.u16(2)
	w.u16(4 + 4 + 4*4)
	w.u16(300)
	w.u16(4)
	for _, f := range [][2]uint16{{fieldSrcV4, 4}, {fieldDstV4, 4}, {82, varLength}, {fieldBytes, 4}} {
		w.u16(f[0])
		w.u16(f[1])
	}
	w.u16(300)
	w.u16(4 + 4 + 4 + 1 + 3 + 4)
	w.ip("10.0.0.1")
	w.ip("10.0.0.2")
	w.u8(3)
	w.b = append(w.b, "eth"...)
	w.u32(500)
	binary.BigEndian.PutUint16(w.b[2:], uint16(len(w.b)))
	got, err := NewDecoder().Decode(w.b)
	if err != nil || len(got) != 1 || got[0].Bytes != 500 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestTemplatesAreBounded(t *testing.T) {
	d := NewDecoder()
	for id := range maxTemplatesPerExporter + 50 {
		w := &writer{}
		w.u16(9)
		w.u16(1)
		w.u32(0)
		w.u32(0)
		w.u32(0)
		w.u32(1)
		w.u16(0)
		w.u16(4 + 4 + 4)
		w.u16(uint16(256 + id))
		w.u16(1)
		w.u16(fieldBytes)
		w.u16(4)
		if _, err := d.Decode(w.b); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.templates) > maxTemplatesPerExporter {
		t.Fatalf("%d templates held", len(d.templates))
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(v5Packet(1, "192.0.2.1", "198.51.100.2", 443, 5, 1000))
	f.Add(templateAndData(9, 0, true))
	f.Add(templateAndData(10, 2, true))
	f.Fuzz(func(t *testing.T, packet []byte) {
		d := NewDecoder()
		for range 2 { // the second pass reads data with any templates from the first
			if records, err := d.Decode(packet); err == nil && len(records) > maxRecordsPerPacket+1 {
				t.Fatalf("%d records", len(records))
			}
		}
	})
}

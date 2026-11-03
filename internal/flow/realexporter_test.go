package flow

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// capture writes a pcap of TCP packets from one address to another, with a known total size.
func capture(t *testing.T, packets, payload int) string {
	t.Helper()
	le := binary.LittleEndian
	out := le.AppendUint32(nil, 0xa1b2c3d4)
	out = le.AppendUint16(out, 2)
	out = le.AppendUint16(out, 4)
	out = le.AppendUint32(out, 0)
	out = le.AppendUint32(out, 0)
	out = le.AppendUint32(out, 65535)
	out = le.AppendUint32(out, 1) // Ethernet
	start := uint32(time.Now().Unix()) - 5
	for i := range packets {
		frame := make([]byte, 14+20+20+payload)
		binary.BigEndian.PutUint16(frame[12:], 0x0800)
		ip := frame[14:]
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:], uint16(20+20+payload))
		ip[8] = 64
		ip[9] = 6
		copy(ip[12:], []byte{10, 20, 30, 40})
		copy(ip[16:], []byte{10, 20, 30, 50})
		tcp := ip[20:]
		binary.BigEndian.PutUint16(tcp, 40000)
		binary.BigEndian.PutUint16(tcp[2:], 8443)
		binary.BigEndian.PutUint32(tcp[4:], uint32(i+1))
		tcp[12] = 5 << 4
		tcp[13] = 0x10
		out = le.AppendUint32(out, start+uint32(i%4))
		out = le.AppendUint32(out, 0)
		out = le.AppendUint32(out, uint32(len(frame)))
		out = le.AppendUint32(out, uint32(len(frame)))
		out = append(out, frame...)
	}
	file := filepath.Join(t.TempDir(), "flows.pcap")
	if err := os.WriteFile(file, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// A real exporter, softflowd, reads a capture and sends what it found. Set NOCONE_TEST_SOFTFLOWD to its path.
func TestRealExporter(t *testing.T) {
	binary := os.Getenv("NOCONE_TEST_SOFTFLOWD")
	if binary == "" {
		t.Skip("NOCONE_TEST_SOFTFLOWD isn't set")
	}
	const packets, payload = 40, 500
	pcap := capture(t, packets, payload)
	for _, version := range []int{5, 9, 10} {
		t.Run("version "+strconv.Itoa(version), func(t *testing.T) {
			conn, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-r", pcap, "-d", "-v", strconv.Itoa(version), "-n", conn.LocalAddr().String(), "-c", filepath.Join(t.TempDir(), "ctl"), "-p", filepath.Join(t.TempDir(), "pid"))
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("softflowd: %v\n%s", err, output)
			}
			d := NewDecoder()
			buf := make([]byte, 65535)
			var bytes, pkts uint64
			found := false
			if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			for {
				n, _, err := conn.ReadFrom(buf)
				if err != nil {
					break
				}
				records, err := d.Decode(buf[:n])
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				for _, r := range records {
					if r.Src.String() == "10.20.30.40" && r.Dst.String() == "10.20.30.50" && r.Protocol == 6 {
						found = true
						if r.DstPort != 8443 {
							t.Errorf("port %d", r.DstPort)
						}
						bytes += r.Bytes
						pkts += r.Packets
					}
				}
			}
			if !found {
				t.Fatalf("no flow decoded\n%s", output)
			}
			if pkts != packets || bytes != packets*(20+20+payload) {
				t.Fatalf("%d packets and %d bytes, want %d and %d", pkts, bytes, packets, packets*(20+20+payload))
			}
		})
	}
}

// Package simulator answers SNMP v2c requests like a small switch, for development and tests.
package simulator

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Config describes one simulated device.
type Config struct {
	Addr      string // UDP listen address; port 0 picks a free one
	Community string
	Name      string
	Location  string
	Ports     int
	DownPorts []int // 1-based interface indexes reported as down
	PeakBps   float64
	// BulkLimit makes the agent ignore bulk requests asking for more than this many repetitions, as
	// poor agents do. Zero means no limit. A negative value ignores all bulk requests.
	BulkLimit int
	// Recording replaces the built-in data with a capture in snmprec format.
	Recording string
	// Neighbours are reported over LLDP.
	Neighbours []Neighbour
	// Rich adds health, inventory and routing data, for demos.
	Rich bool
}

// Neighbour is one LLDP entry.
type Neighbour struct {
	LocalPort  int
	RemoteName string
	RemotePort string
}

type oidValue struct {
	oid   []uint32
	name  string
	kind  gosnmp.Asn1BER
	value func() any
}

// Device is a running simulated device.
type Device struct {
	cfg     Config
	conn    net.PacketConn
	started time.Time

	mu        sync.Mutex
	table     []oidValue
	inOctets  []uint64
	outOctets []uint64
	lastTick  time.Time
	dropAll   bool
	ifOffset  int
}

// Start begins answering requests until ctx is cancelled.
func Start(ctx context.Context, cfg Config) (*Device, error) {
	conn, err := net.ListenPacket("udp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	d := &Device{cfg: cfg, conn: conn, started: time.Now(), lastTick: time.Now(),
		inOctets: make([]uint64, cfg.Ports), outOctets: make([]uint64, cfg.Ports)}
	if cfg.Recording != "" {
		table, err := loadRecording(cfg.Recording)
		if err != nil {
			conn.Close()
			return nil, err
		}
		d.table = table
	} else {
		d.buildTable()
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	go d.serve()
	return d, nil
}

// Port returns the UDP port the device listens on.
func (d *Device) Port() int { return d.conn.LocalAddr().(*net.UDPAddr).Port }

// Renumber changes every interface index by offset, as some devices do on reboot.
// Names and counters stay with their interfaces.
func (d *Device) Renumber(offset int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ifOffset = offset
	d.buildTable()
}

// SetReachable makes the device stop or resume answering, as if it had gone offline.
func (d *Device) SetReachable(up bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropAll = !up
}

func (d *Device) isDown(index int) bool {
	for _, p := range d.cfg.DownPorts {
		if p == index {
			return true
		}
	}
	return false
}

// advance grows the traffic counters by the time elapsed, following a daily curve per port.
func (d *Device) advance(now time.Time) {
	if d.cfg.Recording != "" {
		return
	}
	elapsed := now.Sub(d.lastTick).Seconds()
	if elapsed <= 0 {
		return
	}
	d.lastTick = now
	hour := float64(now.UTC().Hour()) + float64(now.UTC().Minute())/60
	curve := 0.6 + 0.4*math.Sin((hour-8)/24*2*math.Pi)
	for i := range d.inOctets {
		if d.isDown(i + 1) {
			continue
		}
		share := d.cfg.PeakBps / float64(i+2) // lower-numbered ports carry more
		d.inOctets[i] += uint64(share * curve * elapsed / 8)
		d.outOctets[i] += uint64(share * curve * 0.6 * elapsed / 8)
	}
}

func (d *Device) buildTable() {
	var t []oidValue
	add := func(oid string, kind gosnmp.Asn1BER, value func() any) {
		parts := strings.Split(oid, ".")
		nums := make([]uint32, len(parts))
		for i, p := range parts {
			n, _ := strconv.ParseUint(p, 10, 32)
			nums[i] = uint32(n)
		}
		t = append(t, oidValue{oid: nums, name: "." + oid, kind: kind, value: value})
	}
	str := func(s string) func() any { return func() any { return s } }
	num := func(n int) func() any { return func() any { return n } }

	add("1.3.6.1.2.1.1.1.0", gosnmp.OctetString, str("NOCOne simulated switch, "+strconv.Itoa(d.cfg.Ports)+" ports"))
	add("1.3.6.1.2.1.1.2.0", gosnmp.ObjectIdentifier, str(".1.3.6.1.4.1.8072.3.2.10"))
	add("1.3.6.1.2.1.1.3.0", gosnmp.TimeTicks, func() any { return uint32(time.Since(d.started).Seconds() * 100) })
	add("1.3.6.1.2.1.1.4.0", gosnmp.OctetString, str("noc@example.net"))
	add("1.3.6.1.2.1.1.5.0", gosnmp.OctetString, str(d.cfg.Name))
	add("1.3.6.1.2.1.1.6.0", gosnmp.OctetString, str(d.cfg.Location))
	for i := 1; i <= d.cfg.Ports; i++ {
		index, status := i, 1
		if d.isDown(i) {
			status = 2
		}
		suffix := "." + strconv.Itoa(index+d.ifOffset)
		name := fmt.Sprintf("Ethernet%d", index)
		add("1.3.6.1.2.1.2.2.1.2"+suffix, gosnmp.OctetString, str(name))
		add("1.3.6.1.2.1.2.2.1.3"+suffix, gosnmp.Integer, num(6))
		add("1.3.6.1.2.1.2.2.1.4"+suffix, gosnmp.Integer, num(1500))
		add("1.3.6.1.2.1.2.2.1.5"+suffix, gosnmp.Gauge32, func() any { return uint(4294967295) })
		add("1.3.6.1.2.1.2.2.1.6"+suffix, gosnmp.OctetString, func() any { return []byte{0x02, 0x00, 0x5e, 0x00, 0x00, byte(index)} })
		add("1.3.6.1.2.1.2.2.1.9"+suffix, gosnmp.TimeTicks, func() any { return uint32(100) })
		add("1.3.6.1.2.1.2.2.1.7"+suffix, gosnmp.Integer, num(1))
		add("1.3.6.1.2.1.2.2.1.8"+suffix, gosnmp.Integer, num(status))
		add("1.3.6.1.2.1.2.2.1.13"+suffix, gosnmp.Counter32, func() any { return uint(7) })
		add("1.3.6.1.2.1.2.2.1.15"+suffix, gosnmp.Counter32, func() any { return uint(2) })
		add("1.3.6.1.2.1.2.2.1.19"+suffix, gosnmp.Counter32, func() any { return uint(9) })
		add("1.3.6.1.2.1.31.1.1.1.8"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] / 5000 })
		add("1.3.6.1.2.1.31.1.1.1.9"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] / 9000 })
		add("1.3.6.1.2.1.31.1.1.1.12"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] / 5000 })
		add("1.3.6.1.2.1.31.1.1.1.13"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] / 9000 })
		add("1.3.6.1.2.1.31.1.1.1.16"+suffix, gosnmp.Integer, num(2))
		add("1.3.6.1.2.1.31.1.1.1.17"+suffix, gosnmp.Integer, num(1))
		add("1.3.6.1.2.1.4.31.3.1.6.2"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] / 3 })
		add("1.3.6.1.2.1.4.31.3.1.33.2"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] / 3 })
		add("1.3.6.1.2.1.10.7.2.1.3"+suffix, gosnmp.Counter32, func() any { return uint(index) })
		add("1.3.6.1.2.1.10.7.2.1.19"+suffix, gosnmp.Integer, num(3))
		add("1.3.6.1.2.1.17.1.4.1.2."+strconv.Itoa(index), gosnmp.Integer, num(index+d.ifOffset))
		add("1.3.6.1.2.1.17.7.1.4.5.1.1."+strconv.Itoa(index), gosnmp.Gauge32, func() any { return uint(10) })
		add("1.3.6.1.2.1.2.2.1.14"+suffix, gosnmp.Counter32, func() any { return uint(0) })
		add("1.3.6.1.2.1.2.2.1.20"+suffix, gosnmp.Counter32, func() any { return uint(0) })
		add("1.3.6.1.2.1.31.1.1.1.1"+suffix, gosnmp.OctetString, str(name))
		add("1.3.6.1.2.1.31.1.1.1.6"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] })
		add("1.3.6.1.2.1.31.1.1.1.7"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] / 500 })
		add("1.3.6.1.2.1.31.1.1.1.10"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] })
		add("1.3.6.1.2.1.31.1.1.1.11"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] / 500 })
		add("1.3.6.1.2.1.31.1.1.1.15"+suffix, gosnmp.Gauge32, func() any { return uint(10000) })
		add("1.3.6.1.2.1.31.1.1.1.18"+suffix, gosnmp.OctetString, str(fmt.Sprintf("Uplink to rack %d", index)))
	}
	for oid, perSecond := range map[string]int64{"1.3.6.1.2.1.4.3.0": 900, "1.3.6.1.2.1.4.10.0": 800, "1.3.6.1.2.1.6.10.0": 500, "1.3.6.1.2.1.6.11.0": 400, "1.3.6.1.2.1.7.1.0": 90, "1.3.6.1.2.1.7.4.0": 80, "1.3.6.1.2.1.5.1.0": 3, "1.3.6.1.2.1.5.14.0": 2, "1.3.6.1.2.1.11.1.0": 40, "1.3.6.1.2.1.11.2.0": 40} {
		add(oid, gosnmp.Counter32, func() any { return uint(int64(time.Since(d.started).Seconds()) * perSecond) })
	}
	add("1.3.6.1.2.1.6.9.0", gosnmp.Gauge32, func() any { return uint(12) })
	// VLAN 10 is untagged on port 1 and tagged on port 2, and VLAN 20 is tagged on port 2, so port 2 is a trunk.
	add("1.3.6.1.2.1.17.7.1.4.3.1.2.10", gosnmp.OctetString, func() any { return []byte{0xC0} })
	add("1.3.6.1.2.1.17.7.1.4.3.1.2.20", gosnmp.OctetString, func() any { return []byte{0x40} })
	add("1.3.6.1.2.1.17.7.1.4.3.1.4.10", gosnmp.OctetString, func() any { return []byte{0x80} })
	add("1.3.6.1.2.1.17.7.1.4.3.1.4.20", gosnmp.OctetString, func() any { return []byte{0x00} })
	add("1.3.6.1.2.1.25.3.3.1.2.1", gosnmp.Integer, func() any {
		return 25 + int(10*math.Sin(float64(time.Now().Unix())/300))
	})
	for i, n := range d.cfg.Neighbours {
		suffix := fmt.Sprintf(".0.%d.%d", n.LocalPort, i+1)
		add("1.0.8802.1.1.2.1.4.1.1.7"+suffix, gosnmp.OctetString, str(n.RemotePort))
		add("1.0.8802.1.1.2.1.4.1.1.9"+suffix, gosnmp.OctetString, str(n.RemoteName))
	}
	if d.cfg.Rich {
		d.addRich(add, str, num)
	}
	sort.Slice(t, func(a, b int) bool { return compareOID(t[a].oid, t[b].oid) < 0 })
	d.table = t
}

// addRich adds a realistic spread of standard-MIB data.
func (d *Device) addRich(add func(string, gosnmp.Asn1BER, func() any), str func(string) func() any, num func(int) func() any) {
	const hrStorage, physical, sensor = "1.3.6.1.2.1.25.2.3.1", "1.3.6.1.2.1.47.1.1.1.1", "1.3.6.1.2.1.99.1.1.1"
	for _, s := range []struct {
		index            int
		kind, name       string
		alloc, size, use int
	}{{1, "1.3.6.1.2.1.25.2.1.2", "Physical memory", 1024, 8388608, 3355443}, {2, "1.3.6.1.2.1.25.2.1.4", "/", 4096, 25000000, 11000000}, {3, "1.3.6.1.2.1.25.2.1.4", "/var/log", 4096, 1000000, 930000}} {
		suffix := "." + strconv.Itoa(s.index)
		add(hrStorage+".2"+suffix, gosnmp.ObjectIdentifier, str("."+s.kind))
		add(hrStorage+".3"+suffix, gosnmp.OctetString, str(s.name))
		add(hrStorage+".4"+suffix, gosnmp.Integer, num(s.alloc))
		add(hrStorage+".5"+suffix, gosnmp.Integer, num(s.size))
		add(hrStorage+".6"+suffix, gosnmp.Integer, num(s.use))
	}
	for _, p := range []struct {
		index, class int
		name, serial string
	}{{1, 3, "Chassis", "SN" + d.cfg.Name}, {2, 6, "Power supply 1", "PSU1"}, {3, 7, "Fan tray", "FAN1"}, {4, 8, "CPU temperature", ""}, {5, 8, "Inlet temperature", ""}} {
		suffix := "." + strconv.Itoa(p.index)
		add(physical+".2"+suffix, gosnmp.OctetString, str(p.name))
		add(physical+".5"+suffix, gosnmp.Integer, num(p.class))
		add(physical+".7"+suffix, gosnmp.OctetString, str(p.name))
		add(physical+".11"+suffix, gosnmp.OctetString, str(p.serial))
		add(physical+".12"+suffix, gosnmp.OctetString, str("NOCOne Labs"))
		add(physical+".13"+suffix, gosnmp.OctetString, str("SIM-"+p.name))
	}
	for _, s := range []struct{ index, kind, scale, precision, value, status int }{{4, 8, 9, 1, 472, 1}, {5, 8, 9, 1, 268, 1}} {
		suffix := "." + strconv.Itoa(s.index)
		add(sensor+".1"+suffix, gosnmp.Integer, num(s.kind))
		add(sensor+".2"+suffix, gosnmp.Integer, num(s.scale))
		add(sensor+".3"+suffix, gosnmp.Integer, num(s.precision))
		add(sensor+".4"+suffix, gosnmp.Integer, num(s.value))
		add(sensor+".5"+suffix, gosnmp.Integer, num(s.status))
	}
	ip := func(a, b, c, e byte) func() any { return func() any { return fmt.Sprintf("%d.%d.%d.%d", a, b, c, e) } }
	const bgp, ipAddr, arp, vlan = "1.3.6.1.2.1.15.3.1", "1.3.6.1.2.1.4.20.1", "1.3.6.1.2.1.4.22.1", "1.3.6.1.2.1.17.7.1.4.3.1"
	for _, p := range []struct {
		addr      string
		last      byte
		state, as int
	}{{"198.51.100.1", 1, 6, 64500}, {"198.51.100.5", 5, 1, 64501}} {
		suffix := "." + p.addr
		add(bgp+".2"+suffix, gosnmp.Integer, num(p.state))
		add(bgp+".3"+suffix, gosnmp.Integer, num(2))
		add(bgp+".7"+suffix, gosnmp.IPAddress, ip(198, 51, 100, p.last))
		add(bgp+".9"+suffix, gosnmp.Integer, num(p.as))
		add(bgp+".16"+suffix, gosnmp.Gauge32, func() any { return uint(86400) })
	}
	add(ipAddr+".1.192.0.2.10", gosnmp.IPAddress, ip(192, 0, 2, 10))
	add(ipAddr+".2.192.0.2.10", gosnmp.Integer, num(1))
	add(ipAddr+".3.192.0.2.10", gosnmp.IPAddress, ip(255, 255, 255, 0))
	add(arp+".2.1.192.0.2.20", gosnmp.OctetString, func() any { return string([]byte{0, 0x11, 0x22, 0x33, 0x44, 0x55}) })
	add(arp+".3.1.192.0.2.20", gosnmp.IPAddress, ip(192, 0, 2, 20))
	add(arp+".4.1.192.0.2.20", gosnmp.Integer, num(3))
	add(vlan+".1.10", gosnmp.OctetString, str("Servers"))
	add(vlan+".1.20", gosnmp.OctetString, str("Voice"))
}

// loadRecording reads an snmprec file: one "oid|type|value" per line, with the type numbers
// of the ASN.1 tags and an "x" suffix for hex-encoded values.
func loadRecording(path string) ([]oidValue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var table []oidValue
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("%s:%d: expected oid|type|value", path, i+1)
		}
		oid := strings.TrimPrefix(parts[0], ".")
		kind, value, err := decodeRecorded(parts[1], parts[2])
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, i+1, err)
		}
		table = append(table, oidValue{oid: parseOID(oid), name: "." + oid, kind: kind, value: func() any { return value }})
	}
	sort.Slice(table, func(a, b int) bool { return compareOID(table[a].oid, table[b].oid) < 0 })
	return table, nil
}

func decodeRecorded(tag, text string) (gosnmp.Asn1BER, any, error) {
	isHex := strings.HasSuffix(tag, "x")
	number, err := strconv.Atoi(strings.TrimSuffix(tag, "x"))
	if err != nil {
		return 0, nil, fmt.Errorf("bad type %q", tag)
	}
	if isHex {
		raw, err := hex.DecodeString(text)
		if err != nil {
			return 0, nil, err
		}
		text = string(raw)
	}
	asUint := func() (uint64, error) { return strconv.ParseUint(text, 10, 64) }
	switch gosnmp.Asn1BER(number) {
	case gosnmp.Integer:
		n, err := strconv.Atoi(text)
		return gosnmp.Integer, n, err
	case gosnmp.OctetString:
		return gosnmp.OctetString, text, nil
	case gosnmp.ObjectIdentifier:
		return gosnmp.ObjectIdentifier, "." + strings.TrimPrefix(text, "."), nil
	case gosnmp.IPAddress:
		return gosnmp.IPAddress, text, nil
	case gosnmp.Counter32:
		n, err := asUint()
		return gosnmp.Counter32, uint(n), err
	case gosnmp.Gauge32:
		n, err := asUint()
		return gosnmp.Gauge32, uint(n), err
	case gosnmp.TimeTicks:
		n, err := asUint()
		return gosnmp.TimeTicks, uint32(n), err
	case gosnmp.Counter64:
		n, err := asUint()
		return gosnmp.Counter64, n, err
	}
	return 0, nil, fmt.Errorf("unsupported type %q", tag)
}

func compareOID(a, b []uint32) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

func parseOID(s string) []uint32 {
	parts := strings.Split(strings.TrimPrefix(s, "."), ".")
	out := make([]uint32, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil
		}
		out = append(out, uint32(n))
	}
	return out
}

func (d *Device) serve() {
	buf := make([]byte, 65535)
	decoder := &gosnmp.GoSNMP{Version: gosnmp.Version2c}
	for {
		n, addr, err := d.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		req, err := decoder.SnmpDecodePacket(buf[:n])
		if err != nil || req.Community != d.cfg.Community {
			continue // a real agent ignores bad communities too
		}
		d.mu.Lock()
		if d.dropAll {
			d.mu.Unlock()
			continue
		}
		d.advance(time.Now())
		res := d.respond(req)
		d.mu.Unlock()
		if res == nil {
			continue // a poor agent stays silent
		}
		data, err := res.MarshalMsg()
		if err != nil {
			continue
		}
		_, _ = d.conn.WriteTo(data, addr)
	}
}

func (d *Device) respond(req *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
	var vars []gosnmp.SnmpPDU
	switch req.PDUType {
	case gosnmp.GetRequest:
		for _, v := range req.Variables {
			vars = append(vars, d.exact(v.Name))
		}
	case gosnmp.GetNextRequest:
		for _, v := range req.Variables {
			vars = append(vars, d.next(v.Name))
		}
	case gosnmp.GetBulkRequest:
		for _, v := range req.Variables {
			if d.cfg.BulkLimit < 0 || (d.cfg.BulkLimit > 0 && int(req.MaxRepetitions) > d.cfg.BulkLimit) {
				return nil
			}
			cur := v.Name
			for range req.MaxRepetitions {
				item := d.next(cur)
				vars = append(vars, item)
				if item.Type == gosnmp.EndOfMibView {
					break
				}
				cur = item.Name
			}
		}
	}
	return &gosnmp.SnmpPacket{
		Version:   req.Version,
		Community: req.Community,
		PDUType:   gosnmp.GetResponse,
		RequestID: req.RequestID,
		Variables: vars,
		Logger:    req.Logger,
	}
}

func (d *Device) exact(name string) gosnmp.SnmpPDU {
	want := parseOID(name)
	i := sort.Search(len(d.table), func(i int) bool { return compareOID(d.table[i].oid, want) >= 0 })
	if i < len(d.table) && compareOID(d.table[i].oid, want) == 0 {
		return gosnmp.SnmpPDU{Name: d.table[i].name, Type: d.table[i].kind, Value: d.table[i].value()}
	}
	return gosnmp.SnmpPDU{Name: name, Type: gosnmp.NoSuchObject}
}

func (d *Device) next(name string) gosnmp.SnmpPDU {
	want := parseOID(name)
	i := sort.Search(len(d.table), func(i int) bool { return compareOID(d.table[i].oid, want) > 0 })
	if i < len(d.table) {
		return gosnmp.SnmpPDU{Name: d.table[i].name, Type: d.table[i].kind, Value: d.table[i].value()}
	}
	return gosnmp.SnmpPDU{Name: name, Type: gosnmp.EndOfMibView}
}

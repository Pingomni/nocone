// Package simulator answers SNMP v2c requests like a small switch, for development and tests.
package simulator

import (
	"context"
	"fmt"
	"math"
	"net"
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
}

// Start begins answering requests until ctx is cancelled.
func Start(ctx context.Context, cfg Config) (*Device, error) {
	conn, err := net.ListenPacket("udp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	d := &Device{cfg: cfg, conn: conn, started: time.Now(), lastTick: time.Now(),
		inOctets: make([]uint64, cfg.Ports), outOctets: make([]uint64, cfg.Ports)}
	d.buildTable()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	go d.serve()
	return d, nil
}

// Port returns the UDP port the device listens on.
func (d *Device) Port() int { return d.conn.LocalAddr().(*net.UDPAddr).Port }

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
		suffix := "." + strconv.Itoa(index)
		name := fmt.Sprintf("Ethernet%d", index)
		add("1.3.6.1.2.1.2.2.1.2"+suffix, gosnmp.OctetString, str(name))
		add("1.3.6.1.2.1.2.2.1.3"+suffix, gosnmp.Integer, num(6))
		add("1.3.6.1.2.1.2.2.1.5"+suffix, gosnmp.Gauge32, func() any { return uint(4294967295) })
		add("1.3.6.1.2.1.2.2.1.7"+suffix, gosnmp.Integer, num(1))
		add("1.3.6.1.2.1.2.2.1.8"+suffix, gosnmp.Integer, num(status))
		add("1.3.6.1.2.1.2.2.1.14"+suffix, gosnmp.Counter32, func() any { return uint(0) })
		add("1.3.6.1.2.1.2.2.1.20"+suffix, gosnmp.Counter32, func() any { return uint(0) })
		add("1.3.6.1.2.1.31.1.1.1.1"+suffix, gosnmp.OctetString, str(name))
		add("1.3.6.1.2.1.31.1.1.1.6"+suffix, gosnmp.Counter64, func() any { return d.inOctets[index-1] })
		add("1.3.6.1.2.1.31.1.1.1.10"+suffix, gosnmp.Counter64, func() any { return d.outOctets[index-1] })
		add("1.3.6.1.2.1.31.1.1.1.15"+suffix, gosnmp.Gauge32, func() any { return uint(10000) })
		add("1.3.6.1.2.1.31.1.1.1.18"+suffix, gosnmp.OctetString, str(fmt.Sprintf("Uplink to rack %d", index)))
	}
	add("1.3.6.1.2.1.25.3.3.1.2.1", gosnmp.Integer, func() any {
		return 25 + int(10*math.Sin(float64(time.Now().Unix())/300))
	})
	sort.Slice(t, func(a, b int) bool { return compareOID(t[a].oid, t[b].oid) < 0 })
	d.table = t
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
		Version:   gosnmp.Version2c,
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

package poller

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/snmp"
)

const (
	// RFC 3635, EtherLike-MIB.
	oidDot3Stats = "1.3.6.1.2.1.10.7.2.1"
	// RFC 4293, IP-MIB. Rows are <column>.<IP version>.<ifIndex>, and 2 is IPv6.
	oidIPv6InOctets  = "1.3.6.1.2.1.4.31.3.1.6.2"
	oidIPv6OutOctets = "1.3.6.1.2.1.4.31.3.1.33.2"
	// RFC 4188, BRIDGE-MIB.
	oidBasePortIfIndex = "1.3.6.1.2.1.17.1.4.1.2"
	// RFC 4363, Q-BRIDGE-MIB.
	oidPvid            = "1.3.6.1.2.1.17.7.1.4.5.1.1"
	oidVlanEgress      = "1.3.6.1.2.1.17.7.1.4.3.1.2"
	oidVlanUntagged    = "1.3.6.1.2.1.17.7.1.4.3.1.4"
	oidMikroTikStats   = "1.3.6.1.4.1.14988.1.1.14.1.1"
	mikroTikEnterprise = "1.3.6.1.4.1.14988"

	// portExtrasEvery is how often the larger per-port tables are read, as they change slowly or are
	// only ever looked at as trends, and a router has better things to do than walk them each minute.
	portExtrasEvery = 5 * time.Minute

	duplexHalf = 2
	duplexFull = 3
)

// dot3Columns names the Ethernet error counters in dot3StatsTable.
var dot3Columns = map[int]string{
	2: "alignment", 3: "fcs", 4: "single_collision", 5: "multiple_collision", 6: "sqe", 7: "deferred",
	8: "late_collision", 9: "excessive_collision", 10: "mac_transmit", 11: "carrier", 13: "too_long", 16: "mac_receive", 18: "symbol",
}

// mikroTikColumns gives the same counters from MIKROTIK-MIB's mtxrInterfaceStatsTable, which RouterOS
// offers instead of dot3StatsTable. Its index is the ifIndex.
var mikroTikColumns = map[int]string{
	46: "alignment", 45: "fcs", 79: "single_collision", 78: "multiple_collision", 81: "deferred",
	82: "late_collision", 77: "excessive_collision", 53: "carrier", 41: "too_long",
}

func lastIndex(oid string) (int, bool) {
	i := strings.LastIndexByte(oid, '.')
	if i < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(oid[i+1:])
	return n, err == nil
}

// collectIPv6 reads IPv6 traffic per port. Most devices without it answer with nothing.
func collectIPv6(c *snmp.Client, ports map[int]*PortData) {
	for _, table := range []struct {
		oid string
		set func(*PortData, uint64)
	}{
		{oidIPv6InOctets, func(p *PortData, v uint64) { p.IP6In = v }},
		{oidIPv6OutOctets, func(p *PortData, v uint64) { p.IP6Out = v }},
	} {
		rows, err := c.Walk(table.oid)
		if err != nil {
			return
		}
		for _, row := range rows {
			index, ok := lastIndex(row.OID)
			if !ok {
				continue
			}
			if p := ports[index]; p != nil {
				table.set(p, row.Uint64())
			}
		}
	}
	for _, p := range ports {
		p.HasIPv6 = p.IP6In > 0 || p.IP6Out > 0
	}
}

// collectEthernet reads Ethernet errors and duplex, using a device's own table if the standard one is empty.
func collectEthernet(c *snmp.Client, sysObjectID string, ports map[int]*PortData) {
	rows, err := c.Walk(oidDot3Stats)
	if err != nil {
		return
	}
	found := false
	for _, row := range rows {
		column, indexText, ok := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(row.OID, "."), oidDot3Stats+"."), ".")
		if !ok {
			continue
		}
		col, err1 := strconv.Atoi(column)
		index, err2 := strconv.Atoi(indexText)
		if err1 != nil || err2 != nil || ports[index] == nil {
			continue
		}
		found = true
		p := ports[index]
		if col == 19 {
			switch int(row.Uint64()) {
			case duplexHalf:
				p.Duplex = "half"
			case duplexFull:
				p.Duplex = "full"
			}
			continue
		}
		if name, ok := dot3Columns[col]; ok {
			if p.Ethernet == nil {
				p.Ethernet = map[string]uint64{}
			}
			p.Ethernet[name] = row.Uint64()
		}
	}
	if found || !strings.HasPrefix(sysObjectID, mikroTikEnterprise) {
		return
	}
	for column, name := range mikroTikColumns {
		rows, err := c.Walk(oidMikroTikStats + "." + strconv.Itoa(column))
		if err != nil {
			return
		}
		for _, row := range rows {
			index, ok := lastIndex(row.OID)
			if !ok || ports[index] == nil {
				continue
			}
			if ports[index].Ethernet == nil {
				ports[index].Ethernet = map[string]uint64{}
			}
			ports[index].Ethernet[name] = row.Uint64()
		}
	}
}

// membersOf reads a Q-BRIDGE port list, where each bit is a bridge port and the first byte's top bit is port 1.
func membersOf(list []byte) []int {
	var out []int
	for i, b := range list {
		for bit := 0; bit < 8; bit++ {
			if b&(0x80>>bit) != 0 {
				out = append(out, i*8+bit+1)
			}
		}
	}
	return out
}

// writtenPortLists reports whether a device gives its port lists as text, such as "493,4104,4106",
// instead of a bit for each port. Junos does. It is decided over all of a device's lists at once:
// one list alone could be a bitmap whose bytes happen to read as digits, but a device's worth of
// bitmaps always holds bytes that aren't.
func writtenPortLists(rows []snmp.Var) bool {
	seen := false
	for _, row := range rows {
		list, ok := row.Value.([]byte)
		if !ok {
			continue
		}
		for _, b := range list {
			if (b < '0' || b > '9') && b != ',' && b != ' ' {
				return false
			}
			seen = true
		}
	}
	return seen
}

// membersWritten reads a port list given as numbers separated by commas.
func membersWritten(list []byte) []int {
	var out []int
	for _, field := range strings.FieldsFunc(string(list), func(r rune) bool { return r == ',' || r == ' ' }) {
		if n, err := strconv.Atoi(field); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

// bridgePorts maps a bridge's own port numbers to interfaces.
func bridgePorts(c *snmp.Client) map[int]int {
	rows, err := c.Walk(oidBasePortIfIndex)
	if err != nil {
		return nil
	}
	out := make(map[int]int, len(rows))
	for _, row := range rows {
		if base, ok := lastIndex(row.OID); ok {
			out[base] = int(row.Uint64())
		}
	}
	return out
}

// collectVLANs works out each port's native VLAN, and whether it's a trunk: one carrying tagged traffic
// or more than one VLAN.
func collectVLANs(c *snmp.Client, bridge map[int]int, ports map[int]*PortData) {
	if len(bridge) == 0 {
		return
	}
	rows, err := c.Walk(oidPvid)
	if err != nil {
		return
	}
	for _, row := range rows {
		base, ok := lastIndex(row.OID)
		if !ok {
			continue
		}
		if p := ports[bridge[base]]; p != nil {
			p.PVID = int(row.Uint64())
		}
	}
	egress, err := c.Walk(oidVlanEgress)
	if err != nil || len(egress) == 0 {
		return
	}
	untagged, err := c.Walk(oidVlanUntagged)
	if err != nil {
		return
	}
	members := membersOf
	if writtenPortLists(egress) {
		members = membersWritten
	}
	plain := map[string]map[int]bool{}
	for _, row := range untagged {
		list, ok := row.Value.([]byte)
		if !ok {
			continue
		}
		set := map[int]bool{}
		for _, base := range members(list) {
			set[base] = true
		}
		plain[vlanSuffix(row.OID, oidVlanUntagged)] = set
	}
	vlans := map[int]int{}
	tagged := map[int]bool{}
	memberOf := map[int][]device.PortVLAN{}
	for _, row := range egress {
		list, ok := row.Value.([]byte)
		if !ok {
			continue
		}
		suffix := vlanSuffix(row.OID, oidVlanEgress)
		for _, base := range members(list) {
			vlans[base]++
			isTagged := !plain[suffix][base]
			if isTagged {
				tagged[base] = true
			}
			if id, ok := lastIndex(row.OID); ok {
				memberOf[base] = append(memberOf[base], device.PortVLAN{ID: id, Tagged: isTagged})
			}
		}
	}
	for base, count := range vlans {
		if p := ports[bridge[base]]; p != nil {
			p.Trunk = count > 1 || tagged[base]
			p.VLANsKnown = true
			p.VLANs = memberOf[base]
			sort.Slice(p.VLANs, func(i, j int) bool { return p.VLANs[i].ID < p.VLANs[j].ID })
		}
	}
}

func vlanSuffix(oid, table string) string {
	return strings.TrimPrefix(strings.TrimPrefix(oid, "."), table)
}

// collectPortExtras reads the larger tables when they're due, and keeps a device's bridge map so that
// MAC address rows can be tied to their ports.
func (c *Collector) collectPortExtras(ctx context.Context, client *snmp.Client, deviceID string, data *DeviceData, now time.Time) {
	c.mu.Lock()
	if last, ok := c.extrasRun[deviceID]; ok && now.Sub(last) < portExtrasEvery {
		c.mu.Unlock()
		return
	}
	c.extrasRun[deviceID] = now
	c.mu.Unlock()
	ports := make(map[int]*PortData, len(data.Ports))
	for i := range data.Ports {
		ports[data.Ports[i].Index] = &data.Ports[i]
	}
	if ctx.Err() != nil {
		return
	}
	collectEthernet(client, data.SysObjectID, ports)
	if ctx.Err() != nil {
		return
	}
	bridge := bridgePorts(client)
	c.mu.Lock()
	c.bridges[deviceID] = bridge
	c.mu.Unlock()
	collectVLANs(client, bridge, ports)
	slog.Debug("read port extras", "device", deviceID, "bridge_ports", len(bridge))
}

// bridgePortName ties MAC address rows to their ports, as the table only gives a bridge port number.
func (c *Collector) bridgePortName(deviceID string, base int, names map[int]string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return names[c.bridges[deviceID][base]]
}

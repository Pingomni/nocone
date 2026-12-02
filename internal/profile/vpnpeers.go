package profile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Pingomni/nocone/internal/snmp"
)

// A firewall lists its IPsec tunnels by a number that changes every time one is renegotiated, and a
// tunnel that's down isn't listed at all. So tunnels are gathered by the address of the far end: one
// reading for each peer, which the poller keeps and marks down when the peer is no longer listed.

const (
	oidCiscoIPsecTunnel = "1.3.6.1.4.1.9.9.171.1.3.2.1" // cipSecTunnelTable
	oidCiscoIKETunnel   = "1.3.6.1.4.1.9.9.171.1.2.3.1" // cikeTunnelTable
	oidMikroTikIKE      = "1.3.6.1.4.1.14988.1.1.20.2.1"
	// VPNPeerRole marks a reading that stands for a far end, so that it's kept when it goes away.
	VPNPeerRole = "peer"
)

type vpnPeer struct {
	address, local, identity, version string
	tunnels                           int
	uptime, in, out                   float64
	established, counted              bool
}

// column walks one column of a table, which costs a slow firewall far less than the whole table.
func column(w Walker, table string, n int) (map[string]snmp.Var, error) {
	oid := table + "." + strconv.Itoa(n)
	vars, err := w.Walk(oid)
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", oid, err)
	}
	out := make(map[string]snmp.Var, len(vars))
	for _, v := range vars {
		if index, ok := strings.CutPrefix(strings.TrimPrefix(v.OID, "."), oid+"."); ok {
			out[index] = v
		}
	}
	return out, nil
}

func addressOf(v snmp.Var) string {
	if raw, ok := v.Value.([]byte); ok {
		if text := formatIP(raw, ""); text != "" {
			return text
		}
	}
	return strings.TrimSpace(rawText(v))
}

func readCiscoVPNPeers(w Walker, s Spec) ([]Entity, error) {
	remote, err := column(w, oidCiscoIPsecTunnel, 5)
	if err != nil {
		return nil, err
	}
	peers := map[string]*vpnPeer{}
	at := func(address string) *vpnPeer {
		if peers[address] == nil {
			peers[address] = &vpnPeer{address: address, established: true}
		}
		return peers[address]
	}
	// The rest only adds detail, so a column the firewall won't give doesn't lose the peers.
	optional := func(table string, n int) map[string]snmp.Var {
		if len(remote) == 0 && table == oidCiscoIPsecTunnel {
			return nil
		}
		got, _ := column(w, table, n)
		return got
	}
	local, active := optional(oidCiscoIPsecTunnel, 4), optional(oidCiscoIPsecTunnel, 10)
	in, out := optional(oidCiscoIPsecTunnel, 27), optional(oidCiscoIPsecTunnel, 40)
	// Firewall software often leaves the 64-bit counters out and fills only the 32-bit ones.
	if len(in) == 0 && len(out) == 0 {
		in, out = optional(oidCiscoIPsecTunnel, 26), optional(oidCiscoIPsecTunnel, 39)
	}
	for index, v := range remote {
		address := addressOf(v)
		if address == "" {
			continue
		}
		p := at(address)
		p.tunnels++
		_, hasIn := in[index]
		_, hasOut := out[index]
		p.counted = p.counted || hasIn || hasOut
		p.in += numeric(in[index])
		p.out += numeric(out[index])
		p.uptime = max(p.uptime, numeric(active[index])/100)
		if p.local == "" {
			p.local = addressOf(local[index])
		}
	}
	// The key exchange is listed apart. It names the peer, and shows one that has no data tunnel yet.
	if ike, err := column(w, oidCiscoIKETunnel, 8); err == nil && len(ike) > 0 {
		names, ikeActive := optional(oidCiscoIKETunnel, 9), optional(oidCiscoIKETunnel, 16)
		for index, v := range ike {
			address := addressOf(v)
			if address == "" {
				continue
			}
			p := at(address)
			if name := strings.TrimSpace(rawText(names[index])); name != "" && name != address {
				p.identity = name
			}
			if p.tunnels == 0 {
				p.uptime = max(p.uptime, numeric(ikeActive[index])/100)
			}
		}
	}
	return vpnEntities(s, peers), nil
}

// VPNNetworkRole marks a pair of networks a tunnel carries. It's kept for a while after the tunnel
// goes, so that a peer that's down still says which networks are cut off.
const VPNNetworkRole = "peer_network"

const oidCiscoIPsecEndpoint = "1.3.6.1.4.1.9.9.171.1.3.3.1" // cipSecEndPtTable

// networkText writes an end point as people do: an address, a range, or a network with its prefix.
func networkText(kind string, first, second snmp.Var) string {
	a, b := addressOf(first), addressOf(second)
	switch kind {
	case "2":
		if b != "" && b != a {
			return a + "-" + b
		}
	case "3":
		if mask, ok := second.Value.([]byte); ok && (len(mask) == 4 || len(mask) == 16) {
			bits := 0
			for _, octet := range mask {
				for ; octet&0x80 != 0; octet <<= 1 {
					bits++
				}
			}
			if bits == 0 {
				return "any"
			}
			return a + "/" + strconv.Itoa(bits)
		}
	}
	return a
}

// readCiscoVPNNetworks lists which networks each site-to-site tunnel carries, by far end.
func readCiscoVPNNetworks(w Walker, s Spec) ([]Entity, error) {
	peers, err := column(w, oidCiscoIPsecTunnel, 5)
	if err != nil {
		return nil, err
	}
	if len(peers) == 0 {
		return nil, nil
	}
	cols := map[int]map[string]snmp.Var{}
	for _, n := range []int{3, 4, 5, 9, 10, 11} {
		if cols[n], err = column(w, oidCiscoIPsecEndpoint, n); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	var out []Entity
	for index := range cols[4] {
		tunnel, _, _ := strings.Cut(index, ".")
		peer := addressOf(peers[tunnel])
		local := networkText(rawText(cols[3][index]), cols[4][index], cols[5][index])
		remote := networkText(rawText(cols[9][index]), cols[10][index], cols[11][index])
		key := s.ID + ":" + peer + "|" + local + "|" + remote
		if peer == "" || local == "" || remote == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Entity{Kind: s.Kind, Key: key, Name: local + " to " + remote, Attrs: map[string]string{"role": VPNNetworkRole, "peer": peer, "local": local, "remote": remote}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func readMikroTikVPNPeers(w Walker, s Spec) ([]Entity, error) {
	rows, _, err := walkTable(w, oidMikroTikIKE)
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", oidMikroTikIKE, err)
	}
	peers := map[string]*vpnPeer{}
	for _, row := range rows {
		address := addressOf(row[16])
		// A dynamic address means a remote user who dialled in, who comes and goes.
		_, dynamic := row[19]
		if address == "" || (dynamic && addressOf(row[19]) != "") {
			continue
		}
		p := peers[address]
		if p == nil {
			p = &vpnPeer{address: address, counted: true}
			peers[address] = p
		}
		p.established = p.established || rawText(row[7]) == "2"
		p.tunnels += int(numeric(row[11]))
		p.out += numeric(row[20])
		p.in += numeric(row[21])
		p.uptime = max(p.uptime, numeric(row[8])/100)
		if p.identity == "" {
			if identity := strings.TrimSpace(rawText(row[10])); identity != address {
				p.identity = identity
			}
		}
		if p.local == "" {
			p.local = addressOf(row[13])
		}
		if v := rawText(row[6]); v != "" && v != "0" {
			p.version = "IKEv" + v
		}
	}
	return vpnEntities(s, peers), nil
}

func vpnEntities(s Spec, peers map[string]*vpnPeer) []Entity {
	out := make([]Entity, 0, len(peers))
	for _, p := range peers {
		e := Entity{Kind: s.Kind, Key: s.ID + ":" + p.address, Name: "VPN " + p.address, Unit: "bps", State: "ok", StateText: "Up",
			Attrs: map[string]string{"type": "site-to-site", "role": VPNPeerRole, "remote": p.address, "tunnels": strconv.Itoa(p.tunnels), "up_for_s": strconv.FormatFloat(p.uptime, 'f', 0, 64)}}
		switch {
		case !p.established:
			e.State, e.StateText = "warning", "Negotiating"
		case p.tunnels == 0:
			e.StateText = "Up, no data tunnel"
		}
		for key, value := range map[string]string{"local": p.local, "identity": p.identity, "protocol": p.version} {
			if value != "" {
				e.Attrs[key] = value
			}
		}
		if p.counted {
			// Traffic both ways, as bits. Stored as a rate, so the page shows how busy the tunnel is.
			total := (p.in + p.out) * 8
			e.Value, e.Counter = &total, true
			e.Attrs["in_bytes"], e.Attrs["out_bytes"] = strconv.FormatFloat(p.in, 'f', 0, 64), strconv.FormatFloat(p.out, 'f', 0, 64)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

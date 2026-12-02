package profile

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Reading a router's whole routing table could mean close to a million rows, so these read only what
// matters: how many routes there are, the default route, and how many prefixes each BGP peer sends.
const (
	oidInetRouteNumber = "1.3.6.1.2.1.4.24.6.0" // IP-FORWARD-MIB inetCidrRouteNumber
	oidCidrRouteNumber = "1.3.6.1.2.1.4.24.3.0" // ipCidrRouteNumber, the older table's count
	// inetCidrRouteIfIndex for 0.0.0.0/0 and ::/0, prefix length included. The rest of the index is the
	// policy and next hop.
	oidInetDefault4 = "1.3.6.1.2.1.4.24.7.1.7.1.4.0.0.0.0.0"
	oidInetDefault6 = "1.3.6.1.2.1.4.24.7.1.7.2.16.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0"
	// ipCidrRouteIfIndex for 0.0.0.0 mask 0.0.0.0. The rest is the TOS and next hop.
	oidCidrDefault = "1.3.6.1.2.1.4.24.4.1.5.0.0.0.0.0.0.0.0"
	// ipRouteNextHop for 0.0.0.0, from the oldest table, which some agents still only have.
	oidOldDefault = "1.3.6.1.2.1.4.21.1.7.0.0.0.0"

	// BGP4-V2-MIB-JUNIPER: the peer table gives each peer's index, and prefix counters are kept by it.
	oidJnxPeerIndex    = "1.3.6.1.4.1.2636.5.1.1.2.1.1.1.14"
	oidJnxPeerRemote   = "1.3.6.1.4.1.2636.5.1.1.2.1.1.1.11"
	oidJnxPeerRemoteAS = "1.3.6.1.4.1.2636.5.1.1.2.1.1.1.13"
	oidJnxPrefixes     = "1.3.6.1.4.1.2636.5.1.1.2.6.2.1"
	// CISCO-BGP4-MIB cbgpPeer2AddrFamilyPrefixTable, by peer address and family.
	oidCiscoPrefixes = "1.3.6.1.4.1.9.9.187.1.2.8.1"
)

func runBuiltin(w Walker, s Spec) ([]Entity, error) {
	switch s.Builtin {
	case "routes":
		return readRoutes(w, s)
	case "juniper-bgp-prefixes":
		return readJuniperPrefixes(w, s)
	case "cisco-bgp-prefixes":
		return readCiscoPrefixes(w, s)
	case "cisco-vpn-peers":
		return readCiscoVPNPeers(w, s)
	case "cisco-vpn-networks":
		return readCiscoVPNNetworks(w, s)
	case "mikrotik-vpn-peers":
		return readMikroTikVPNPeers(w, s)
	}
	return nil, fmt.Errorf("unknown builtin %q", s.Builtin)
}

func readRoutes(w Walker, s Spec) ([]Entity, error) {
	var out []Entity
	counts, err := w.Get(oidInetRouteNumber, oidCidrRouteNumber, oidOldDefault)
	if err != nil {
		return nil, err
	}
	total := -1.0
	for _, oid := range []string{oidInetRouteNumber, oidCidrRouteNumber} {
		if v, ok := counts[oid]; ok && v.Exists() && total < 0 {
			total = numeric(v)
		}
	}
	if total >= 0 {
		out = append(out, Entity{Kind: s.Kind, Key: s.ID + ":count", Name: "Routes", Value: &total, Unit: "routes", Attrs: map[string]string{"role": "count"}})
	}
	var hops []string
	add := func(hop string) {
		if hop != "" && !slices.Contains(hops, hop) {
			hops = append(hops, hop)
		}
	}
	for _, table := range []struct {
		oid  string
		skip func([]int) []int // drops the index parts before the next hop
	}{
		{oidInetDefault4, policyThen}, {oidInetDefault6, policyThen},
		{oidCidrDefault, func(p []int) []int { return p[min(1, len(p)):] }},
	} {
		vars, err := w.Walk(table.oid)
		if err != nil {
			continue
		}
		for _, v := range vars {
			rest, ok := strings.CutPrefix(strings.TrimPrefix(v.OID, "."), table.oid+".")
			if !ok {
				continue
			}
			parts := intParts(rest)
			if table.oid == oidCidrDefault {
				add(addressText(table.skip(parts)))
			} else {
				add(typedAddress(table.skip(parts)))
			}
		}
	}
	if v, ok := counts[oidOldDefault]; ok && v.Exists() && len(hops) == 0 {
		if raw, isBytes := v.Value.([]byte); isBytes {
			add(formatIP(raw, ""))
		} else if text := fmt.Sprint(v.Value); text != "" {
			add(text)
		}
	}
	// Only a device that routes at all has a default route to lose.
	if total < 0 && len(hops) == 0 {
		return out, nil
	}
	def := Entity{Kind: s.Kind, Key: s.ID + ":default", Name: "Default route", Unit: "", Attrs: map[string]string{"role": "default"}}
	n := float64(len(hops))
	def.Value = &n
	if len(hops) > 0 {
		def.State, def.StateText = "ok", "Via "+strings.Join(hops, ", ")
		def.Attrs["next_hops"] = strings.Join(hops, " ")
	} else {
		def.State, def.StateText = "critical", "Missing"
	}
	return append(out, def), nil
}

// policyThen skips inetCidrRoutePolicy, an OID written as its length and parts, to the next hop.
func policyThen(p []int) []int {
	if len(p) < 1 || 1+p[0] > len(p) {
		return nil
	}
	return p[1+p[0]:]
}

// typedAddress reads an InetAddressType, length and address from an index.
func typedAddress(p []int) string {
	if len(p) < 2 || 2+p[1] > len(p) {
		return ""
	}
	return addressText(p[2 : 2+p[1]])
}

func addressText(p []int) string {
	raw := make([]byte, 0, len(p))
	for _, b := range p {
		if b < 0 || b > 255 {
			return ""
		}
		raw = append(raw, byte(b))
	}
	if len(raw) != 4 && len(raw) != 16 {
		return ""
	}
	if text := formatIP(raw, ""); text != "0.0.0.0" && text != "0:0:0:0:0:0:0:0" {
		return text
	}
	return "" // a connected default, as on a point-to-point link
}

func intParts(text string) []int {
	fields := strings.Split(text, ".")
	out := make([]int, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func family(afi, safi int) string {
	name := map[int]string{1: "IPv4", 2: "IPv6", 25: "L2VPN"}[afi]
	if name == "" {
		name = "AFI " + strconv.Itoa(afi)
	}
	switch safi {
	case 1:
		return name + " unicast"
	case 2:
		return name + " multicast"
	case 128:
		return name + " VPN"
	case 70:
		return name + " EVPN"
	}
	return fmt.Sprintf("%s SAFI %d", name, safi)
}

func prefixEntity(s Spec, key, peer, as, fam string, received, accepted, advertised, active *float64) Entity {
	e := Entity{Kind: s.Kind, Key: s.ID + ":" + key, Name: peer + " " + fam, Unit: "prefixes", Attrs: map[string]string{"peer": peer, "family": fam}}
	if as != "" {
		e.Attrs["remote_as"] = as
	}
	set := func(name string, v *float64) {
		if v != nil {
			e.Attrs[name] = strconv.FormatFloat(*v, 'f', 0, 64)
		}
	}
	set("received", received)
	set("accepted", accepted)
	set("advertised", advertised)
	set("active", active)
	e.Value = accepted
	if e.Value == nil {
		e.Value = received
	}
	return e
}

func readJuniperPrefixes(w Walker, s Spec) ([]Entity, error) {
	peers, err := w.Walk(oidJnxPeerIndex)
	if err != nil || len(peers) == 0 {
		return nil, err
	}
	remotes, _ := w.Walk(oidJnxPeerRemote)
	ases, _ := w.Walk(oidJnxPeerRemoteAS)
	address := map[string]string{} // peer table row -> remote address
	for _, v := range remotes {
		row := strings.TrimPrefix(strings.TrimPrefix(v.OID, "."), oidJnxPeerRemote+".")
		if raw, ok := v.Value.([]byte); ok {
			address[row] = formatIP(raw, "")
		}
	}
	as := map[string]string{}
	for _, v := range ases {
		as[strings.TrimPrefix(strings.TrimPrefix(v.OID, "."), oidJnxPeerRemoteAS+".")] = strconv.FormatFloat(numeric(v), 'f', 0, 64)
	}
	type peerInfo struct{ address, as string }
	byIndex := map[string]peerInfo{}
	for _, v := range peers {
		row := strings.TrimPrefix(strings.TrimPrefix(v.OID, "."), oidJnxPeerIndex+".")
		byIndex[strconv.FormatFloat(numeric(v), 'f', 0, 64)] = peerInfo{address[row], as[row]}
	}
	rows, order, err := walkTable(w, oidJnxPrefixes)
	if err != nil {
		return nil, err
	}
	var out []Entity
	for _, index := range order {
		parts := intParts(index)
		if len(parts) != 3 {
			continue
		}
		info := byIndex[strconv.Itoa(parts[0])]
		if info.address == "" {
			info.address = "peer " + strconv.Itoa(parts[0])
		}
		row := rows[index]
		out = append(out, prefixEntity(s, index, info.address, info.as, family(parts[1], parts[2]), cellNumber(row, 7), cellNumber(row, 8), cellNumber(row, 10), cellNumber(row, 11)))
	}
	return out, nil
}

func readCiscoPrefixes(w Walker, s Spec) ([]Entity, error) {
	rows, order, err := walkTable(w, oidCiscoPrefixes)
	if err != nil {
		return nil, err
	}
	var out []Entity
	for _, index := range order {
		parts := intParts(index)
		// type, length, address, AFI, SAFI
		if len(parts) < 4 || len(parts) != 2+parts[1]+2 {
			continue
		}
		peer := addressText(parts[2 : 2+parts[1]])
		if peer == "" {
			continue
		}
		row := rows[index]
		out = append(out, prefixEntity(s, index, peer, "", family(parts[len(parts)-2], parts[len(parts)-1]), nil, cellNumber(row, 1), cellNumber(row, 6), nil))
	}
	return out, nil
}

func cellNumber(row rowData, col int) *float64 {
	v, ok := row[col]
	if !ok || !v.Exists() {
		return nil
	}
	n := numeric(v)
	return &n
}

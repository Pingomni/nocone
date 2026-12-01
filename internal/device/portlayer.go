package device

import (
	"regexp"
	"strings"
)

// Cisco's firewalls (ASA and Threat Defense) report every data interface the same way: type 53,
// with a connector, and named by whatever the administrator called it. Nothing on one row tells a
// front-panel port from a sub-interface or a port-channel. Taken together the rows do: a
// sub-interface has its parent's MAC address, and a port the firewall hasn't been given a name for
// keeps its hardware name. Layers are worked out from that.
const (
	LayerPhysical = "physical"
	LayerSub      = "sub"
	LayerLAG      = "lag"
)

var (
	hardwarePortName = regexp.MustCompile(`(?i)^((fast|gigabit|tengigabit|twentyfivegig|fortygigabit|hundredgig)?e(thernet)?|management|mgmt)\s?\d+(/\d+)*$`)
	lagPortName      = regexp.MustCompile(`(?i)^(po|port-?channel|bond|lag|trunk|ae|bundle)[-_ ]?\w*`)
)

// A bundle's speed is the sum of its members', which is rarely a speed one port comes in.
var onePortSpeeds = map[int64]bool{10e6: true, 100e6: true, 1e9: true, 2.5e9: true, 5e9: true, 10e9: true, 25e9: true, 40e9: true, 50e9: true, 100e9: true}

const ciscoFirewallDescr = "Adaptive Security Appliance"

// markLayers sets Layer on the ports of a Cisco firewall. Other devices are left alone: their
// interface types can be trusted.
func markLayers(ports []Port) {
	firewall := false
	for _, p := range ports {
		if p.IfType == 53 && strings.HasPrefix(p.Descr, ciscoFirewallDescr) {
			firewall = true
			break
		}
	}
	if !firewall {
		return
	}
	groups := map[string][]int{}
	var order []string
	for i, p := range ports {
		if p.IfType != 53 {
			continue
		}
		mac := strings.ToLower(p.MAC)
		if mac == "" || strings.Trim(mac, "0:") == "" {
			if hardwarePortName.MatchString(p.Name) {
				ports[i].Layer = LayerPhysical
			}
			continue
		}
		if _, ok := groups[mac]; !ok {
			order = append(order, mac)
		}
		groups[mac] = append(groups[mac], i)
	}
	for _, mac := range order {
		members := groups[mac]
		// The parent keeps its hardware name when it has no name of its own; otherwise it's the
		// first, since the firewall lists an interface before what is built on it.
		parent := members[0]
		for _, i := range members {
			if hardwarePortName.MatchString(ports[i].Name) {
				parent = i
				break
			}
		}
		for _, i := range members {
			if i != parent {
				ports[i].Layer = LayerSub
			}
		}
		p := &ports[parent]
		switch {
		case hardwarePortName.MatchString(p.Name):
			p.Layer = LayerPhysical
		case lagPortName.MatchString(p.Name) || (p.SpeedBps > 0 && !onePortSpeeds[p.SpeedBps]):
			p.Layer = LayerLAG
		default:
			p.Layer = LayerPhysical
		}
	}
}

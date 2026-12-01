package device

import "testing"

// A Firepower 2110 as it reports itself: a port-channel with sub-interfaces, two ports with
// sub-interfaces of their own, two ports used alone, and the unused ports under their hardware names.
func TestCiscoFirewallPortLayers(t *testing.T) {
	const asa = "Adaptive Security Appliance 'x' interface"
	port := func(index int, name, mac string, speed int64) Port {
		return Port{IfIndex: index, Name: name, MAC: mac, SpeedBps: speed, IfType: 53, Descr: asa}
	}
	ports := []Port{
		{IfIndex: 3, Name: "management", MAC: "00:00:00:00:00:01", IfType: 6, Descr: asa},
		port(7, "PO-CORE", "aa:00:00:00:00:0f", 1e9), port(8, "User_Zone", "aa:00:00:00:00:0f", 1e9), port(9, "Inside_2", "aa:00:00:00:00:0f", 1e9),
		port(12, "UPLINKS", "aa:00:00:00:00:10", 1e9), port(13, "Abissnet-WAN", "aa:00:00:00:00:10", 1e9),
		port(14, "Ethernet1/2", "aa:00:00:00:00:11", 1e9),
		port(15, "ALBTELECOM", "aa:00:00:00:00:12", 1e9), port(16, "ALBTELECOM-DATA", "aa:00:00:00:00:12", 1e9),
		port(25, "HA_State_Link", "aa:00:00:00:00:13", 1e9), port(26, "HA_Link", "aa:00:00:00:00:14", 1e9),
		port(31, "ptp-fw", "aa:00:00:00:00:0f", 1e9),
		port(40, "Outside", "aa:00:00:00:00:20", 2e9), port(41, "Outside-vlan", "aa:00:00:00:00:20", 2e9),
		port(50, "Ethernet1/9", "aa:00:00:00:00:30", 1e9), port(51, "Guests", "aa:00:00:00:00:30", 1e9),
	}
	markLayers(ports)
	want := map[string]string{
		"management": "", "PO-CORE": LayerLAG, "User_Zone": LayerSub, "Inside_2": LayerSub, "ptp-fw": LayerSub,
		"UPLINKS": LayerPhysical, "Abissnet-WAN": LayerSub, "Ethernet1/2": LayerPhysical,
		"ALBTELECOM": LayerPhysical, "ALBTELECOM-DATA": LayerSub, "HA_State_Link": LayerPhysical, "HA_Link": LayerPhysical,
		// Twice a port's speed is a bundle of two.
		"Outside": LayerLAG, "Outside-vlan": LayerSub,
		// A parent with no name of its own keeps its hardware name, wherever it's listed.
		"Ethernet1/9": LayerPhysical, "Guests": LayerSub,
	}
	for _, p := range ports {
		if p.Layer != want[p.Name] {
			t.Errorf("%s: got %q, want %q", p.Name, p.Layer, want[p.Name])
		}
	}

	// A Juniper's logical units are type 53 too, and share their port's MAC. They're left alone.
	juniper := []Port{{IfIndex: 1, Name: "xe-0/0/1", IfType: 6, MAC: "bb:00:00:00:00:01"}, {IfIndex: 2, Name: "xe-0/0/1.0", IfType: 53, MAC: "bb:00:00:00:00:01"}}
	markLayers(juniper)
	if juniper[0].Layer != "" || juniper[1].Layer != "" {
		t.Errorf("juniper marked: %+v", juniper)
	}
}

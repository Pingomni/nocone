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

	// Named ports are placed between the ports that kept their hardware names, where the count fits.
	panel := []Port{
		port(7, "PO-CORE", "aa:00:00:00:00:0f", 1e9), port(8, "User_Zone", "aa:00:00:00:00:0f", 1e9),
		port(12, "UPLINKS", "aa:00:00:00:00:10", 1e9), port(13, "Abissnet-WAN", "aa:00:00:00:00:10", 1e9),
		port(14, "Ethernet1/2", "aa:00:00:00:00:11", 1e9),
		port(15, "ALBTELECOM", "aa:00:00:00:00:12", 1e9), port(16, "ALBTELECOM-DATA", "aa:00:00:00:00:12", 1e9),
		port(20, "Ethernet1/4", "aa:00:00:00:00:21", 1e9), port(21, "Ethernet1/7", "aa:00:00:00:00:22", 1e9), port(24, "Ethernet1/10", "aa:00:00:00:00:23", 1e9),
		port(25, "HA_State_Link", "aa:00:00:00:00:13", 1e9), port(26, "HA_Link", "aa:00:00:00:00:14", 1e9),
		port(27, "Ethernet1/13", "aa:00:00:00:00:24", 1e9), port(30, "Ethernet1/16", "aa:00:00:00:00:25", 1e9),
		port(31, "ptp-fw", "aa:00:00:00:00:0f", 1e9), port(33, "Late", "aa:00:00:00:00:31", 1e9),
	}
	markLayers(panel)
	// 1/5 and 1/6 are the port-channel's own ports, which aren't listed; nothing is put there. A
	// port after the last known one, and the port-channel itself, aren't placed.
	places := map[string]string{"UPLINKS": "Ethernet1/1", "ALBTELECOM": "Ethernet1/3", "HA_State_Link": "Ethernet1/11", "HA_Link": "Ethernet1/12"}
	for _, p := range panel {
		if p.Position != places[p.Name] {
			t.Errorf("%s: placed at %q, want %q", p.Name, p.Position, places[p.Name])
		}
	}
	// Two named ports where one fits: neither is guessed.
	crowded := []Port{port(5, "A", "aa:00:00:00:01:01", 1e9), port(6, "B", "aa:00:00:00:01:02", 1e9), port(7, "Ethernet1/2", "aa:00:00:00:01:03", 1e9)}
	markLayers(crowded)
	if crowded[0].Position != "" || crowded[1].Position != "" {
		t.Errorf("guessed: %+v", crowded[:2])
	}

	// A Juniper's logical units are type 53 too, and share their port's MAC. They're left alone.
	juniper := []Port{{IfIndex: 1, Name: "xe-0/0/1", IfType: 6, MAC: "bb:00:00:00:00:01"}, {IfIndex: 2, Name: "xe-0/0/1.0", IfType: 53, MAC: "bb:00:00:00:00:01"}}
	markLayers(juniper)
	if juniper[0].Layer != "" || juniper[1].Layer != "" {
		t.Errorf("juniper marked: %+v", juniper)
	}
}

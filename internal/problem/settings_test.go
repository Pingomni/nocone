package problem

import (
	"strings"
	"testing"
)

func TestLimitsChangeWhatIsFound(t *testing.T) {
	busy := up("a")
	cpu := 85.0
	busy.CPU = &cpu
	s := Snapshot{Devices: []deviceData{busy}}
	if _, ok := findingOf(Analyse(s, true, at), "cpu"); ok {
		t.Fatal("85% CPU under the default limit")
	}
	s.Limits = Limits{"cpu_percent": 80}
	if _, ok := findingOf(Analyse(s, true, at), "cpu"); !ok {
		t.Fatal("85% CPU over a limit of 80")
	}
	// A check turned off finds nothing; others still do.
	found := Analyse(s, true, at)
	kept := Settings{Disabled: []string{"cpu"}}.apply(found)
	if _, ok := findingOf(kept, "cpu"); ok {
		t.Fatal("disabled check")
	}
	if len(kept) != len(found)-1 {
		t.Fatalf("dropped %d findings", len(found)-len(kept))
	}
	// Path checks are found by prefix, and loops cover their whole-network finding too.
	if checkOf("path_unreachable") != "paths" || checkOf("path_loop") != "l3_loop" || checkOf("l2_loop_network") != "l2_loop" {
		t.Fatal("check of kind")
	}
}

func TestEveryFindingKindHasACheck(t *testing.T) {
	for _, kind := range []string{"address_stolen", "alert_flap", "arp_flap", "bgp_down", "cpu", "devices_together", "hardware", "hardware_log", "ipam_conflict", "ipam_full",
		"link_flap", "login_failures", "mass_ports_down", "network_traffic_drop", "optical_drop", "path_loss", "ping_loss", "port_discards", "port_errors", "ports_many_devices",
		"restarts", "rogue_dhcp", "routing_change", "routing_flap", "saturated", "subscriber_drop", "traffic_drop", "unreachable", "unstable", "l2_loop", "l3_loop", "l3_loop_network"} {
		if checkOf(kind) == "" {
			t.Errorf("%s has no check", kind)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	s := Settings{Disabled: []string{"cpu", "cpu"}, Limits: map[string]float64{"cpu_percent": 90, "flap_changes": 8}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(s.Disabled) != 1 || len(s.Limits) != 1 || s.Limits["flap_changes"] != 8 {
		t.Fatalf("%+v", s) // a limit at its default isn't kept
	}
	for _, bad := range []Settings{
		{Disabled: []string{"nonsense"}},
		{Limits: map[string]float64{"nonsense": 1}},
		{Limits: map[string]float64{"cpu_percent": 101}},
		{Limits: map[string]float64{"ping_loss_warning": 50, "ping_loss_serious": 40}},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	bad := Settings{Limits: map[string]float64{"login_failures": 500}}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "serious") {
		t.Errorf("warning above the default serious limit: %v", err)
	}
}

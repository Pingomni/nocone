package problem

import (
	"strings"
	"testing"
	"time"
)

func TestStolenAddressesAndARPFlapping(t *testing.T) {
	s := Snapshot{
		Devices: []deviceData{up("cisco"), up("juniper")},
		Stolen:  []stolenAddress{{Address: "158.173.160.226", OwnerID: "cisco", Owner: "cisco", Interface: "BD40", MAC: "00:0c:29:70:6d:aa", SeenBy: "juniper"}},
		ARPFlaps: []arpFlap{
			{DeviceID: "juniper", Address: "158.173.160.226", Changes: 6, MACs: []string{"00:0c:29:70:6d:aa", "70:7d:b9:bb:17:bf"}},
			{DeviceID: "juniper", Address: "10.0.0.9", Changes: 4, MACs: []string{"aa:aa:aa:aa:aa:aa", "bb:bb:bb:bb:bb:bb"}},
		},
	}
	got := Analyse(s, true, at)
	stolen, ok := findingOf(got, "address_stolen")
	if !ok || stolen.DeviceID != "cisco" || stolen.Evidence[0] != "158.173.160.226 (BD40) is answered by 00:0c:29:70:6d:aa, seen by juniper" {
		t.Fatalf("stolen: %+v", stolen)
	}
	// The flapping that the stolen address explains isn't reported twice.
	n := 0
	for _, f := range got {
		if f.Kind == "arp_flap" {
			n++
			if !strings.Contains(f.Title, "10.0.0.9") || f.Evidence[0] != "4 changes in the last hour between aa:aa:aa:aa:aa:aa and bb:bb:bb:bb:bb:bb" {
				t.Errorf("flap: %+v", f)
			}
		}
	}
	if n != 1 {
		t.Fatalf("flaps: %s", kinds(got))
	}
}

func TestRogueDHCPServers(t *testing.T) {
	d := up("sw")
	lines := []logLine{
		{"sw", "dhcp,critical,error dhcp alert on bridge1: discovered unknown dhcp server, mac 64:D1:54:AA:BB:CC, ip 192.168.88.1", at.Add(-10 * time.Minute)},
		{"sw", "%DHCP_SNOOPING-5-DHCP_SNOOPING_UNTRUSTED_PORT: DHCP_SNOOPING drop message on untrusted port, message type: DHCPOFFER, MAC sa: 0011.2233.4455", at.Add(-5 * time.Minute)},
		{"sw", "dhcp lease 10.0.0.9 assigned to aa:bb:cc:dd:ee:ff", at.Add(-time.Minute)},
		{"sw", "dhcp alert on bridge1: discovered unknown dhcp server, mac 64:D1:54:00:00:01", at.Add(-3 * time.Hour)},
	}
	got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at)
	f, ok := findingOf(got, "rogue_dhcp")
	evidence := strings.Join(f.Evidence, "|")
	if !ok || !strings.Contains(evidence, "2 messages in the last hour") || !strings.Contains(evidence, "From 64:d1:54:aa:bb:cc, 0011.2233.4455") || strings.Contains(evidence, "00:00:01") {
		t.Fatalf("%+v", got)
	}
	if got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines[2:3]}, true, at); len(got) != 0 {
		t.Fatalf("a lease: %s", kinds(got))
	}
}

package poller

import (
	"strings"
	"testing"
)

func TestSubscriberSessionsAreNotPorts(t *testing.T) {
	ports := []PortData{
		{Index: 1, Name: "ether1", Type: 6},
		{Index: 2, Name: "pppoe-out1", Type: ifTypePPP},
		{Index: 3, Name: "<pppoe-anna>", Type: ifTypePPP},
		{Index: 4, Name: "Virtual-Access2.1", Type: ifTypePPP},
		{Index: 5, Name: "vlan1100-PPPOE", Type: 135},
	}
	var names []string
	for _, p := range withoutSessions(ports) {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "ether1,pppoe-out1,vlan1100-PPPOE" {
		t.Fatal(names)
	}
}

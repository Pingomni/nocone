package device

import "testing"

func TestSoftwareIsReadFromDescriptions(t *testing.T) {
	for descr, want := range map[string][2]string{
		"RouterOS CCR2116-12G-4S+ 7.25.1": {"RouterOS", "7.25.1"},
		"RouterOS RB4011iGS+":             {"RouterOS", ""},
		"Juniper Networks, Inc. mx960 internet router, kernel JUNOS 19.4R3.11, Build date: 2020-10-08 21:09:51 UTC":                     {"Junos", "19.4R3.11"},
		"Cisco IOS Software [Fuji], ASR920 Software (PPC_LINUX_IOSD-UNIVERSALK9_NPE-M), Version 16.9.3, RELEASE SOFTWARE (fc2)\r\nmore": {"Cisco IOS XE", "16.9.3"},
		"Cisco IOS Software, C2960 Software (C2960-LANBASEK9-M), Version 15.0(2)SE11, RELEASE SOFTWARE (fc3)":                           {"Cisco IOS", "15.0(2)SE11"},
		"Cisco NX-OS(tm) n9000, Software (n9000-dk9), Version 9.3(8), RELEASE SOFTWARE":                                                 {"Cisco NX-OS", "9.3(8)"},
		"Linux <host> 6.8.0-147-generic #147-Ubuntu SMP PREEMPT_DYNAMIC Thu Sep 24 11:33:16 UTC 2026 x86_64":                            {"Linux", "6.8"},
		"Cisco Firepower Threat Defense, Version 7.2.5 (Build 208), ASA Version 9.18(3)56":                                              {"Cisco Firepower Threat Defense", "7.2.5"},
		"Integrated Lights-Out 5 2.14 Feb 11 2020":                                                                                      {"HPE iLO 5", "2.14"},
		"Dell Networking N4064, 6.3.3.10, Linux 3.6.5-601418ec":                                                                         {"Dell Networking OS", "6.3.3.10"},
		"ExampleOS 9.1 on X-5000":      {"", "9.1"},
		"Acme switch firmware v2.4.10": {"", "2.4.10"},
		"Thing (version 3.2)":          {"", "3.2"},
		"A box":                        {"", ""},
	} {
		if os, version := Software(descr); os != want[0] || version != want[1] {
			t.Errorf("%q gave %q %q, want %q %q", descr, os, version, want[0], want[1])
		}
	}
}

func TestHardware(t *testing.T) {
	for _, c := range []struct {
		vendor, name string
		attrs        map[string]string
		want         string
	}{
		{"Cisco", "Chassis", map[string]string{"model": "ASR-920-24SZ-M", "description": "Cisco ASR920 Series"}, "ASR-920-24SZ-M"},
		{"Cisco", "Chassis", map[string]string{"model": "FPR-2110"}, "FPR-2110"},
		{"MikroTik", "ARM64", map[string]string{"description": "RouterOS 7.25.1 on CCR2116-12G-4S+"}, "CCR2116-12G-4S+"},
		{"Juniper", "CHAS-BP3-MX960-S", map[string]string{"model": "750-047849", "description": "Juniper MX960 Internet Backbone Router"}, "MX960 Internet Backbone Router"},
		{"Juniper", "Juniper Virtual Chassis Switch", map[string]string{"description": "Juniper Virtual Chassis Switch"}, "Virtual Chassis Switch"},
		{"", "Chassis", map[string]string{}, ""},
	} {
		if got := Hardware(c.vendor, c.name, c.attrs); got != c.want {
			t.Errorf("%v: got %q, want %q", c.attrs, got, c.want)
		}
	}
}

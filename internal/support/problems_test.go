package support

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func find(problems []Problem, what string) *Problem {
	for i := range problems {
		if strings.Contains(problems[i].What, what) {
			return &problems[i]
		}
	}
	return nil
}

func TestProblems(t *testing.T) {
	devices := []DeviceReport{
		{ID: "slow-ftd", SNMPVersion: "2c", SysObjectID: "1.3.6.1.4.1.9.1.2404", Status: "up",
			Poll:     DevicePoll{IntervalS: 60, DeadlineMs: 54000, LastMs: 50000, PartsMs: []PartTime{{"system_and_ports", 38000}}},
			Errors:   map[string]int{"poll device: context deadline exceeded": 18},
			Tables:   DeviceTables{Failed: []TableFailed{{Table: "cisco-memory", Kind: "memory", Failure: "timeout"}}},
			Readings: []DeviceReadings{{Kind: "sensor", Type: "temperature", Count: 4, Stale: 4}}},
		{ID: "down-one", SNMPVersion: "2c", SysObjectID: "1.3.6.1.4.1.9", Status: "down", StatusReason: "Not responding",
			Poll:     DevicePoll{Late: true},
			Readings: []DeviceReadings{{Kind: "sensor", Count: 3, Stale: 3}}},
		{ID: "never", SNMPVersion: "2c", Status: "up"},
		{ID: "no-oid", SNMPVersion: "2c", Status: "up", Profile: "tape-library", Tables: DeviceTables{WithRows: []TableRows{{Table: "sml-changer", Kind: "status", Rows: 1}}}},
		{ID: "maint", SNMPVersion: "2c", Status: "down", InMaintenance: true},
	}
	models := []Model{{SysObjectID: "1.3.6.1.4.1.99999", Description: "Mystery box\nmore", Devices: 2}}
	extra := []Problem{{Level: "critical", Area: "https", What: "The HTTPS certificate has expired"}}
	got := Problems(devices, models, extra)

	if got[0].Level != "critical" {
		t.Fatalf("worst first, got %+v", got[0])
	}
	for _, c := range []struct {
		what, device string
	}{
		{"more than 80% of their time limit", "slow-ftd"},
		{"context deadline exceeded", "slow-ftd"},
		{"Table cisco-memory (memory) fails: timeout", "slow-ftd"},
		{"All sensor temperature readings stopped updating", "slow-ftd"},
		{"Device down: Not responding", "down-one"},
		{"Not polled for more than three intervals", "down-one"},
		{"never answered SNMP", "never"},
	} {
		p := find(got, c.what)
		if p == nil || len(p.Devices) == 0 || p.Devices[0] != c.device {
			t.Errorf("%q for %s: got %+v", c.what, c.device, p)
		}
	}
	if p := find(got, "readings stopped updating"); p != nil && len(p.Devices) != 1 {
		t.Errorf("a down device's readings shouldn't be listed as stopped: %+v", p)
	}
	if p := find(got, "No profile knows 1.3.6.1.4.1.99999 (Mystery box)"); p == nil || p.Count != 2 {
		t.Errorf("unsupported model: %+v", p)
	}
	if p := find(got, "never answered SNMP"); p == nil || len(p.Devices) != 1 {
		t.Errorf("a device that gave rows has answered: %+v", p)
	}
	if find(got, "HTTPS certificate has expired") == nil {
		t.Error("server checks missing")
	}
	for _, p := range got {
		for _, d := range p.Devices {
			if d == "maint" {
				t.Errorf("a device in maintenance listed: %+v", p)
			}
		}
	}
}

func TestNameShape(t *testing.T) {
	for in, want := range map[string]string{
		"Ethernet1/2": "EthernetN/N", "GigabitEthernet0/0/1": "GigabitEthernetN/N/N", "ge-0/0/1.100": "ge-N/N/N.N",
		"Port-channel12": "Port-channelN", "Internal-Data0/1": "Internal-DataN/N", "ether5": "etherN", "": "(no name)",
		"ALBTELECOM-INTERNET": "(custom name)", "User_Zone": "(custom name)", "Voip_Printer": "(custom name)", "uplink to bank": "(custom name)",
	} {
		if got := nameShape(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDescrForm(t *testing.T) {
	for _, c := range [][3]string{
		{"User_Zone", "Adaptive Security Appliance 'User_Zone' interface", "Adaptive Security Appliance '<name>' interface"},
		{"Ethernet1/4", "Ethernet1/4", "same as name"},
		{"ge-0/0/1", "", "none"},
		{"uplink", "Ethernet1/3", "a different name: EthernetN/N"},
		{"uplink", "link to the bank", "other"},
	} {
		if got := descrForm(c[0], c[1]); got != c[2] {
			t.Errorf("%q/%q: got %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if macLabel(0) != "a" || macLabel(25) != "z" || macLabel(26) != "aa" || macLabel(27) != "ab" {
		t.Errorf("mac labels: %s %s %s %s", macLabel(0), macLabel(25), macLabel(26), macLabel(27))
	}
}

func TestTablesOf(t *testing.T) {
	now := time.Now().Unix()
	raw, _ := json.Marshal(map[string]part{
		"cisco-cpu":    {K: "processor", N: 16, T: now},
		"ups-battery":  {K: "power", T: now},
		"cisco-memory": {K: "memory", E: "timeout", T: now},
		"old-profile":  {K: "sensor", N: 3, T: now - 30*24*3600},
		"custom-x":     {K: "custom", N: 1, T: now},
	})
	tables := tablesOf(raw)
	if len(tables.WithRows) != 1 || tables.WithRows[0].Rows != 16 {
		t.Fatalf("with rows: %+v", tables.WithRows)
	}
	if len(tables.Empty) != 1 || tables.Empty[0] != "ups-battery" {
		t.Fatalf("empty: %+v", tables.Empty)
	}
	if len(tables.Failed) != 1 || tables.Failed[0].Failure != "timeout" {
		t.Fatalf("failed: %+v", tables.Failed)
	}
}

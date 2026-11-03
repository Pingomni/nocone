package poller

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/snmp"
)

// These run against a real Net-SNMP agent, unlike the simulator tests. Set NOCONE_TEST_SNMPD to
// its host:port, with the community labpublic and the users from docs/testing-real-agents.md.
func realAgent(t *testing.T) (string, int) {
	t.Helper()
	address := os.Getenv("NOCONE_TEST_SNMPD")
	if address == "" {
		t.Skip("NOCONE_TEST_SNMPD isn't set")
	}
	host, portText, ok := strings.Cut(address, ":")
	port, err := strconv.Atoi(portText)
	if !ok || err != nil {
		t.Fatalf("bad NOCONE_TEST_SNMPD %q", address)
	}
	return host, port
}

func TestRealAgentEveryVersion(t *testing.T) {
	host, port := realAgent(t)
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, creds := range map[string]snmp.Credentials{
		"v1":             {Version: "1", Community: "labpublic"},
		"v2c":            {Version: "2c", Community: "labpublic"},
		"v3 SHA256, AES": {Version: "3", Username: "labuser", AuthProto: "SHA256", AuthPass: "authpass-lab-1", PrivProto: "AES", PrivPass: "privpass-lab-1"},
		"v3 SHA":         {Version: "3", Username: "labsha", AuthProto: "SHA", AuthPass: "authpass-lab-2"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			c := NewCollector(3*time.Second, 1, lib)
			r := c.Collect(ctx, Target{ID: "real", Host: host, Port: port, Interval: 60, SNMP: creds})
			if r.Status != "up" || r.Data == nil {
				t.Fatalf("status %s: %s", r.Status, r.Reason)
			}
			if r.Data.SysName != "lab-netsnmp" || r.Data.SysLocation != "Scratch lab" || r.Data.UptimeSec <= 0 {
				t.Fatalf("system data %+v", r.Data)
			}
			if len(r.Data.Ports) == 0 {
				t.Fatal("no interfaces")
			}
			if r.Data.CPU == nil {
				t.Error("no CPU reading")
			}
			if r.ProfileID != "linux" {
				t.Fatalf("identified as %q from %s", r.ProfileID, r.Data.SysObjectID)
			}
			kinds := map[string]int{}
			for _, spec := range r.Specs {
				kinds[spec.Kind] += len(spec.Rows)
			}
			t.Logf("ports %d, cpu %v, %v", len(r.Data.Ports), r.Data.CPU, kinds)
			for _, kind := range []string{"storage", "load", "ip_address"} {
				if kinds[kind] == 0 {
					t.Errorf("no %s data from a real agent", kind)
				}
			}
		})
	}
}

func TestRealAgentRefusesWrongCredentials(t *testing.T) {
	host, port := realAgent(t)
	for name, creds := range map[string]snmp.Credentials{
		"community":      {Version: "2c", Community: "wrong"},
		"v3 password":    {Version: "3", Username: "labuser", AuthProto: "SHA256", AuthPass: "wrong-password", PrivProto: "AES", PrivPass: "privpass-lab-1"},
		"v3 privacy":     {Version: "3", Username: "labuser", AuthProto: "SHA256", AuthPass: "authpass-lab-1", PrivProto: "AES", PrivPass: "wrong-password"},
		"v3 user":        {Version: "3", Username: "nobody", AuthProto: "SHA256", AuthPass: "authpass-lab-1", PrivProto: "AES", PrivPass: "privpass-lab-1"},
		"v3 auth method": {Version: "3", Username: "labuser", AuthProto: "SHA", AuthPass: "authpass-lab-1", PrivProto: "AES", PrivPass: "privpass-lab-1"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			c := NewCollector(time.Second, 1, nil)
			r := c.Collect(ctx, Target{ID: "real", Host: host, Port: port, Interval: 60, SNMP: creds})
			if r.Status == "up" {
				t.Fatalf("accepted %+v", r)
			}
		})
	}
}

func TestRealAgentCountersMoveBetweenPolls(t *testing.T) {
	host, port := realAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := NewCollector(3*time.Second, 1, nil)
	target := Target{ID: "real", Host: host, Port: port, Interval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "labpublic"}}
	first := c.Collect(ctx, target)
	if first.Status != "up" {
		t.Fatalf("%+v", first)
	}
	sum := func(r Result) (total uint64, bits int) {
		for _, p := range r.Data.Ports {
			total += p.InOct
			if p.CounterBits > bits {
				bits = p.CounterBits
			}
		}
		return
	}
	before, bits := sum(first)
	if bits != 64 {
		t.Errorf("counter width %d; Net-SNMP has 64-bit counters", bits)
	}
	// Polling over loopback is itself traffic, so the counters must move once the agent's
	// few-second cache of them expires.
	deadline := time.Now().Add(20 * time.Second)
	for {
		time.Sleep(time.Second)
		second := c.Collect(ctx, target)
		if second.Status != "up" {
			t.Fatalf("%+v", second)
		}
		if after, _ := sum(second); after > before {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("counters never moved from %d", before)
		}
	}
}

// What computers report about hardware, processes and software, from a real agent.
func TestRealAgentReportsProcessesAndHardware(t *testing.T) {
	host, port := realAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	lib, err := profile.Load()
	if err != nil {
		t.Fatal(err)
	}
	c := NewCollector(3*time.Second, 1, lib)
	result := c.Collect(ctx, Target{ID: "real-hr", Host: host, Port: port, Interval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "labpublic"}})
	if result.Status != "up" {
		t.Fatalf("%+v", result)
	}
	found := map[string][]profile.Entity{}
	for _, spec := range result.Specs {
		found[spec.Kind] = append(found[spec.Kind], spec.Rows...)
	}
	for _, kind := range []string{"process", "hr_device", "package"} {
		t.Logf("%s: %d rows", kind, len(found[kind]))
		if len(found[kind]) == 0 {
			t.Errorf("no %s rows", kind)
		}
	}
	for _, row := range found["process"] {
		if row.Name == "" || row.Attrs["pid"] == "" || row.Attrs["status"] == "" {
			t.Errorf("incomplete process: %+v", row)
		}
		// Arguments can hold passwords, and Net-SNMP on Linux reports them in the path as well.
		for _, leaked := range []string{"params", "path"} {
			if _, found := row.Attrs[leaked]; found {
				t.Errorf("process %q has %s: %+v", row.Name, leaked, row.Attrs)
			}
		}
		if strings.Contains(row.Name, " ") && strings.Contains(row.Name, "--") {
			t.Errorf("process name holds arguments: %q", row.Name)
		}
	}
}

package problem

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLogPrefilterKeepsWhatTheChecksWant(t *testing.T) {
	pre := regexp.MustCompile("(?i)" + logPrefilter)
	for _, line := range []string{
		"%BGP-5-ADJCHANGE: neighbor 10.0.0.2 Down BGP Notification sent",
		"rpd[1234]: BGP_STATE_CHANGED: BGP peer 10.0.0.9 (External AS 64512) changed state from Established to Idle",
		"%OSPF-5-ADJCHG: Process 1, Nbr 10.1.1.1 on Gi0/1 from FULL to DOWN, Neighbor Down: Dead timer expired",
		"sshd[99]: Failed password for root from 203.0.113.7 port 51234 ssh2",
		"login failure for user admin from 198.51.100.4 via ssh",
		"%PLATFORM_ENV-1-PWR: Power supply 2 failed",
		"Fan tray 1 has stopped",
	} {
		if !pre.MatchString(line) {
			t.Errorf("filtered out: %s", line)
		}
	}
}

func TestSyslogChecks(t *testing.T) {
	d := up("r")
	var lines []logLine
	add := func(n int, ago time.Duration, format string, args ...any) {
		for i := range n {
			lines = append(lines, logLine{"r", fmt.Sprintf(format, append(args, i)...), at.Add(-ago + time.Duration(i)*time.Second)})
		}
	}
	// A BGP peer flapping, and another going down once.
	for i := range 4 {
		add(1, 50*time.Minute-time.Duration(i)*10*time.Minute, "%%BGP-5-ADJCHANGE: neighbor 10.0.0.2 Down Hold timer expired%.0d")
		add(1, 49*time.Minute-time.Duration(i)*10*time.Minute, "%%BGP-5-ADJCHANGE: neighbor 10.0.0.2 Up%.0d")
	}
	add(1, 5*time.Minute, "%%BGP-5-ADJCHANGE: neighbor 10.0.0.3 Down%.0d")
	// Flapping long ago doesn't count.
	add(10, 3*time.Hour, "%%OSPF-5-ADJCHG: Nbr 10.9.9.9 from FULL to DOWN %d")
	// Password guessing.
	add(30, 10*time.Minute, "sshd[1]: Failed password for invalid user oracle from 203.0.113.7 port %d ssh2")
	add(5, 9*time.Minute, "sshd[1]: Failed password for root from 198.51.100.4 port %d ssh2")
	// A power supply.
	add(1, 20*time.Minute, "%%PLATFORM_ENV-1-PWR: Power supply 2 failed%.0d")
	// Noise.
	add(50, time.Minute, "%%SYS-5-CONFIG_I: Configured from console by admin %d")
	add(3, time.Minute, "interface ge-0/0/1 is up %d")

	got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at)
	flap, ok := findingOf(got, "routing_flap")
	if !ok || len(flap.Evidence) != 1 || !strings.HasPrefix(flap.Evidence[0], "10.0.0.2: 8 changes in the last hour") {
		t.Fatalf("flap: %+v", flap)
	}
	login, ok := findingOf(got, "login_failures")
	evidence := strings.Join(login.Evidence, "|")
	if !ok || login.Severity != "warning" || !strings.Contains(evidence, "35 failed logins in 15 minutes") || !strings.Contains(evidence, "From 203.0.113.7 (30), 198.51.100.4 (5)") || !strings.Contains(evidence, "As oracle (30), root (5)") {
		t.Fatalf("logins: %+v", login)
	}
	hw, ok := findingOf(got, "hardware_log")
	if !ok || len(hw.Evidence) != 1 || !strings.Contains(hw.Evidence[0], "Power supply 2 failed") {
		t.Fatalf("hardware: %+v", hw)
	}
	if len(got) != 3 {
		t.Fatalf("found %s", kinds(got))
	}

	// A few failed logins are people mistyping.
	lines = nil
	add(5, time.Minute, "Failed password for admin from 10.0.0.5 port %d ssh2")
	if got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at); len(got) != 0 {
		t.Fatalf("a few: %s", kinds(got))
	}
}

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

	// Junos writes each attempt twice, as sshd's sentence and as an event with fields. It is
	// counted once. A line where sshd left the name out doesn't make "from" a user.
	lines = nil
	add(30, 10*time.Minute, "sshd[1]: Failed password for root from 203.0.113.7 port %d ssh2")
	add(30, 10*time.Minute, `SSHD_LOGIN_FAILED [junos@2636.1.1.1.2.21 username="root" source-address="203.0.113.7"]%.0d`)
	add(4, 5*time.Minute, "sshd[1]: Invalid user  from 203.0.113.9 port %d")
	login, ok = findingOf(Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at), "login_failures")
	evidence = strings.Join(login.Evidence, "|")
	if !ok || !strings.Contains(evidence, "34 failed logins") || !strings.Contains(evidence, "As root (30)") || strings.Contains(evidence, "from (") || !strings.Contains(evidence, "From 203.0.113.7 (30), 203.0.113.9 (4)") {
		t.Fatalf("both forms: %+v", login)
	}
	// Password guessing with names that sound like hardware isn't a hardware fault, when the
	// attempts are counted and when they are too old to count.
	lines = nil
	add(3, 5*time.Minute, "sshd[1]: Failed password for fanshu from 203.0.113.7 port %d ssh2")
	add(3, 40*time.Minute, "sshd[1]: Failed password for fan from 203.0.113.7 port %d ssh2")
	add(3, 40*time.Minute, "sshd[1]: Failed password for invalid user psu from 203.0.113.7 port %d ssh2")
	add(3, 5*time.Minute, "kernel: transfer failed on fanout queue %d")
	if got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at); len(got) != 0 {
		t.Fatalf("names that sound like hardware: %s", kinds(got))
	}
	lines = nil
	add(1, 5*time.Minute, "chassisd: Fan Tray 2 Fan 1 failed%.0d")
	add(1, 5*time.Minute, "%%ENVMON-3-PSU: failure of PSU 1%.0d")
	if hw, ok := findingOf(Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at), "hardware_log"); !ok || len(hw.Evidence) != 2 {
		t.Fatalf("real hardware faults: %+v", hw)
	}

	// Messages dated ahead of now, from a device whose clock ran fast, aren't recent.
	lines = nil
	add(40, -30*time.Minute, "sshd[1]: Failed password for root from 203.0.113.7 port %d ssh2")
	if got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at); len(got) != 0 {
		t.Fatalf("messages from the future: %s", kinds(got))
	}

	// A Junos chassis alarm, written as an event and sent again while it lasts, is said once and in words.
	lines = nil
	for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute} {
		add(1, ago, `CHASSISD_SNMP_TRAP6 [junos@2636.1.1.1.2.21 trap="Power Supply failed" argument1="jnxContentsContainerIndex" value1="2" argument2="jnxContentsL1Index" value2="1" argument5="jnxContentsDescr" value5="PEM 0" argument6="jnxOperatingState" value6="6"]%.0d`)
		add(1, ago, `CHASSISD_SNMP_TRAP6 [junos@2636.1.1.1.2.21 trap="Power Supply Input failed" argument1="jnxContentsContainerIndex" value1="2" argument5="jnxContentsDescr" value5="PEM 1" argument6="jnxOperatingState" value6="2"]%.0d`)
	}
	if hw, ok := findingOf(Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at), "hardware_log"); !ok || strings.Join(hw.Evidence, "|") != "Power Supply failed: PEM 0|Power Supply Input failed: PEM 1" {
		t.Fatalf("chassis alarm: %+v", hw)
	}

	// A device that sends only the events is read from their fields.
	lines = nil
	add(30, 10*time.Minute, `SSHD_LOGIN_FAILED [junos@2636.1.1.1.2.21 username="deploy" source-address="192.0.2.44"]%.0d`)
	login, ok = findingOf(Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at), "login_failures")
	evidence = strings.Join(login.Evidence, "|")
	if !ok || !strings.Contains(evidence, "30 failed logins") || !strings.Contains(evidence, "From 192.0.2.44 (30)") || !strings.Contains(evidence, "As deploy (30)") {
		t.Fatalf("events only: %+v", login)
	}

	// A few failed logins are people mistyping.
	lines = nil
	add(5, time.Minute, "Failed password for admin from 10.0.0.5 port %d ssh2")
	if got := Analyse(Snapshot{Devices: []deviceData{d}, Logs: lines}, true, at); len(got) != 0 {
		t.Fatalf("a few: %s", kinds(got))
	}
}

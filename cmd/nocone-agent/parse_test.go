package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseSystemd(t *testing.T) {
	got := parseSystemd(`cron.service loaded active running Regular background program processing daemon
nginx.service loaded failed failed A high performance web server
apt-daily.service loaded inactive dead Daily apt download activities
sshd.socket loaded active listening sshd socket
bad line
`)
	if len(got) != 2 || got[0].Name != "nginx" || got[0].State != "critical" || got[1].Name != "cron" || got[1].State != "ok" {
		t.Fatalf("got %+v", got)
	}
}

func TestFailedServicesSurviveTheLimit(t *testing.T) {
	var b strings.Builder
	for i := range maxServices + 50 {
		fmt.Fprintf(&b, "svc%d.service loaded active running x\n", i)
	}
	b.WriteString("broken.service loaded failed failed x\n")
	got := parseSystemd(b.String())
	if len(got) != maxServices || got[0].Name != "broken" {
		t.Fatalf("%d items, first %+v", len(got), got[0])
	}
}

func TestParseWindowsServices(t *testing.T) {
	got := parseWindowsServices(`
SERVICE_NAME: W32Time
DISPLAY_NAME: Windows Time
        TYPE               : 20  WIN32_SHARE_PROCESS
        STATE              : 4  RUNNING
                                (STOPPABLE, NOT_PAUSABLE, IGNORES_SHUTDOWN)

SERVICE_NAME: Spooler
DISPLAY_NAME: Print Spooler
        TYPE               : 110  WIN32_OWN_PROCESS
        STATE              : 1  STOPPED
`)
	if len(got) != 1 || got[0].Name != "W32Time" || got[0].State != "ok" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseDF(t *testing.T) {
	got := parseDF(`Filesystem   1024-blocks    Used   Avail Capacity  Mounted on
/dev/ada0p2     1000000  250000  750000    25%    /
zroot/my data   2000000 1000000 1000000    50%    /mnt/my data
broken
`)
	if len(got) != 1 || got[0].Name != "/" || *got[0].Value != 25 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseFreeBSDMemory(t *testing.T) {
	got := parseFreeBSDMemory("8589934592\n4096\n1048576\n524288\n0\n")
	if len(got) != 1 || *got[0].Value < 24.9 || *got[0].Value > 25.1 || got[0].Attrs["total_mb"] != "8192" {
		t.Fatalf("got %+v", got)
	}
	if parseFreeBSDMemory("nonsense") != nil {
		t.Fatal("accepted nonsense")
	}
}

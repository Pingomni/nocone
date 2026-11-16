package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestConfigurationIsReadStrictly(t *testing.T) {
	cfg, err := parseConfig(`
# comments and blank lines are fine
command mail_queue = /usr/sbin/postqueue -p | tail -1
command temp = cat /sys/class/thermal/thermal_zone0/temp
log ssh_failures = /var/log/auth.log ~ Failed password for
timeout = 3s
`)
	if err != nil || len(cfg.commands) != 2 || len(cfg.logs) != 1 || cfg.timeout != 3*time.Second || cfg.commands[0].command != "/usr/sbin/postqueue -p | tail -1" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if !cfg.logs[0].pattern.MatchString("Jan 1 sshd: Failed password for root") {
		t.Fatal("the log pattern doesn't match")
	}
	for _, bad := range []string{"command = ls", "command bad name = ls", "command x =", "log x = /var/log/a", "log x = /a ~ (", "timeout = 1h", "service x = y", "command x = a\ncommand x = b", "nothing here"} {
		if _, err := parseConfig(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if cfg, err := loadConfig(filepath.Join(t.TempDir(), "none.conf")); err != nil || len(cfg.commands) != 0 {
		t.Fatal("a missing file isn't simply no configuration")
	}
	if runtime.GOOS != "windows" {
		path := filepath.Join(t.TempDir(), "agent.conf")
		_ = os.WriteFile(path, []byte("command x = echo 1\n"), 0o666)
		_ = os.Chmod(path, 0o666)
		if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "others can change it") {
			t.Fatalf("a file anyone can change was accepted: %v", err)
		}
	}
}

func TestCommandOutputBecomesAMeasure(t *testing.T) {
	cases := map[string]struct {
		out   string
		value float64
		unit  string
		text  string
	}{
		"plain":     {"42\n", 42, "", ""},
		"with unit": {"12.5 ms", 12.5, "ms", ""},
		"negative":  {"-3", -3, "", ""},
		"text":      {"running fine\nmore", 0, "", "running fine"},
	}
	for name, c := range cases {
		it := commandItem("x", []byte(c.out), nil)
		if c.text != "" {
			if it.Value != nil || it.StateText != c.text {
				t.Errorf("%s: %+v", name, it)
			}
			continue
		}
		if it.Value == nil || *it.Value != c.value || it.Unit != c.unit || it.Kind != "custom" || it.Key != "cmd:x" {
			t.Errorf("%s: %+v", name, it)
		}
	}
	if it := commandItem("x", nil, errors.New("exit status 1")); it.State != "critical" || !strings.HasPrefix(it.StateText, "Failed") {
		t.Fatalf("a failed command: %+v", it)
	}
	if runtime.GOOS != "windows" {
		items := runCommands(config{timeout: time.Second, commands: []commandSpec{{"two", "echo 2"}, {"slow", "sleep 5"}}})
		if *items[0].Value != 2 || items[1].State != "critical" || !strings.Contains(items[1].StateText, "longer") {
			t.Fatalf("ran %+v", items)
		}
	}
}

func TestLogsAreCountedFromWhereReadingStopped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.log")
	_ = os.WriteFile(path, []byte("old Failed password line\n"), 0o644)
	state := filepath.Join(dir, "state", "logs.json")
	spec, _ := parseConfig("log fails = " + path + " ~ Failed password")
	w := newLogWatcher(state)
	// What was there before is history, not news.
	if got := w.collect(spec.logs); *got[0].Value != 0 {
		t.Fatalf("first look counted %v", *got[0].Value)
	}
	appendTo := func(text string) {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		_, _ = f.WriteString(text)
		_ = f.Close()
	}
	appendTo("Failed password for root\naccepted key\nFailed password for admin\nhalf a li")
	got := w.collect(spec.logs)
	if *got[0].Value != 2 || got[0].StateText != "Failed password for admin" {
		t.Fatalf("after two failures: %+v", got[0])
	}
	// A restarted agent carries on from where it was, and finishes the half-written line.
	w = newLogWatcher(state)
	appendTo("ne with Failed password\n")
	if got := w.collect(spec.logs); *got[0].Value != 1 {
		t.Fatalf("after a restart: %v", *got[0].Value)
	}
	// A rotated log is read from its start.
	_ = os.Remove(path)
	_ = os.WriteFile(path, []byte("Failed password again\n"), 0o644)
	if got := w.collect(spec.logs); *got[0].Value != 1 {
		t.Fatalf("after rotation: %v", *got[0].Value)
	}
	if got := w.collect([]logSpec{{name: "gone", path: filepath.Join(dir, "missing.log"), pattern: spec.logs[0].pattern}}); got[0].State != "critical" {
		t.Fatalf("a missing log: %+v", got[0])
	}
}

package faults

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeGroupsWhatOnlyDiffersInDetail(t *testing.T) {
	a := Normalize(`poll device 7f3c1a52-0b1e-4c7d-9a44-1c2d3e4f5a6b: dial udp 10.20.30.40:161: i/o timeout after 3000ms`)
	b := Normalize(`poll device 11111111-2222-3333-4444-555555555555: dial udp 192.168.1.9:1161: i/o timeout after 12ms`)
	if a != b {
		t.Fatalf("the same fault on two devices reads differently:\n%s\n%s", a, b)
	}
	if Normalize("write metrics: connection refused") == Normalize("write metrics: context deadline exceeded") {
		t.Fatal("two different faults read the same")
	}
	// A new release renames every built file, and the fault is still the same one.
	if Normalize("at render (https://noc.example/assets/index-C3x9aB2k.js:10:5)") != Normalize("at render (https://noc.example/assets/index-Zq81LmP0.js:44:9)") {
		t.Fatal("a browser fault changes with each build")
	}
}

func TestMaskTakesOutAddressesAndKeepsTimes(t *testing.T) {
	got := Mask("Linux core-router-paris 5.4 reached 10.1.2.3 and 2001:db8::1 at 12:30:05, contact noc@customer.example")
	for _, leak := range []string{"core-router-paris", "10.1.2.3", "2001:db8::1", "noc@customer.example"} {
		if strings.Contains(got, leak) {
			t.Fatalf("%q is still in %q", leak, got)
		}
	}
	if !strings.Contains(got, "12:30:05") {
		t.Fatalf("a time was taken for an address: %q", got)
	}
}

func TestHandlerRecordsWarningsAndErrorsOnce(t *testing.T) {
	rec := NewRecorder()
	log := slog.New(rec.Handler(slog.NewJSONHandler(io.Discard, nil)))
	log.Info("server started")
	for _, device := range []string{"a", "b", "c"} {
		log.Error("poll device", "device", device, "error", errors.New("value out of range: underflow"))
	}
	log.Error("poll device", "device", "a", "error", errors.New("connection refused"))
	log.With("listener", "syslog-udp").Warn("listener stopped", "error", "address in use")

	if len(rec.pending) != 3 {
		t.Fatalf("want 3 distinct faults, got %d: %+v", len(rec.pending), rec.pending)
	}
	var underflow *pending
	for _, p := range rec.pending {
		if strings.Contains(p.title, "underflow") {
			underflow = p
		}
	}
	if underflow == nil || underflow.count != 3 || underflow.level != "error" || underflow.title != "poll device: value out of range: underflow" {
		t.Fatalf("the repeated fault wasn't counted as one: %+v", underflow)
	}
	// The latest occurrence is kept in full, so the device it happened on can be found.
	if !strings.Contains(underflow.detail, `"device": "c"`) {
		t.Fatalf("detail lacks the device: %s", underflow.detail)
	}
	if lines := rec.Recent(); len(lines) != 5 || lines[0].Message != "poll device" || lines[4].Level != "warning" {
		t.Fatalf("recent lines: %+v", lines)
	}
}

func TestRecorderHoldsOnlySoManyFaults(t *testing.T) {
	rec := NewRecorder()
	rec.fallback = slog.New(slog.NewJSONHandler(io.Discard, nil))
	for i := 0; i < maxPending+50; i++ {
		rec.Record(Server, "error", "fault "+strings.Repeat("x", i), "t", "")
	}
	if len(rec.pending) != maxPending || rec.dropped != 50 {
		t.Fatalf("pending %d, dropped %d", len(rec.pending), rec.dropped)
	}
}

func TestLastCrashIsRecordedAtTheNextStart(t *testing.T) {
	dir := t.TempDir()
	rec := NewRecorder()
	if err := rec.WatchCrashes(dir); err != nil {
		t.Fatal(err)
	}
	if len(rec.pending) != 0 {
		t.Fatal("a first start recorded a crash")
	}
	trace := "panic: runtime error: index out of range [3] with length 2\n\ngoroutine 81 [running]:\ngithub.com/Pingomni/nocone/internal/poller.(*Poller).pollOne(0xc000123400)\n\t/src/internal/poller/poller.go:210 +0x1a5\n"
	if err := os.WriteFile(filepath.Join(dir, "crash.log"), []byte(trace), 0o600); err != nil {
		t.Fatal(err)
	}
	next := NewRecorder()
	if err := next.WatchCrashes(dir); err != nil {
		t.Fatal(err)
	}
	if len(next.pending) != 1 {
		t.Fatalf("crash not recorded: %+v", next.pending)
	}
	for _, p := range next.pending {
		if p.source != Crash || !strings.HasPrefix(p.title, "The server stopped: panic: runtime error: index out of range") || !strings.Contains(p.detail, "pollOne") {
			t.Fatalf("crash: %+v", p)
		}
	}
	// Read once: the start after that has nothing to report.
	if left, _ := os.ReadFile(filepath.Join(dir, "crash.log")); len(left) != 0 {
		t.Fatalf("crash file not cleared: %q", left)
	}
}

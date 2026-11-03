package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type store struct {
	srv    *httptest.Server
	status atomic.Int32
	mu     sync.Mutex
	got    []string
}

func newStore(t *testing.T) *store {
	t.Helper()
	s := &store{}
	s.status.Store(http.StatusNoContent)
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := int(s.status.Load())
		if code/100 == 2 {
			body, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.got = append(s.got, string(body))
			s.mu.Unlock()
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func sampleNamed(name string) []Sample {
	return []Sample{{Name: name, Labels: map[string]string{"device": "d"}, Value: 1, At: time.Unix(1700000000, 0)}}
}

func TestOutageIsSpooledAndReplayedInOrder(t *testing.T) {
	s := newStore(t)
	d, err := NewDurable(New(s.srv.URL), t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.status.Store(http.StatusServiceUnavailable)
	for _, name := range []string{"first", "second", "third"} {
		if err := d.Write(ctx, sampleNamed(name)); err != nil {
			t.Fatalf("an outage should spool, not fail: %v", err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if d.Spooled.Load() != 3 {
		t.Fatalf("spooled %d", d.Spooled.Load())
	}
	d.Replay(ctx) // still down: nothing is lost
	if len(d.files()) != 3 {
		t.Fatalf("%d files after a failed replay", len(d.files()))
	}
	s.status.Store(http.StatusNoContent)
	d.Replay(ctx)
	if len(d.files()) != 0 || len(s.got) != 3 {
		t.Fatalf("%d left, %d delivered", len(d.files()), len(s.got))
	}
	for i, name := range []string{"first", "second", "third"} {
		if !strings.Contains(s.got[i], name) || !strings.Contains(s.got[i], "1700000000000") {
			t.Fatalf("batch %d: %s", i, s.got[i])
		}
	}
	if d.pending() {
		t.Fatal("still marked as pending")
	}
}

func TestSpoolDropsOldestAtItsLimit(t *testing.T) {
	s := newStore(t)
	s.status.Store(http.StatusServiceUnavailable)
	d, err := NewDurable(New(s.srv.URL), t.TempDir(), 200)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := range 10 {
		if err := d.Write(ctx, sampleNamed("batch_"+string(rune('a'+i)))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	var total int64
	names := []string{}
	for _, file := range d.files() {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
		data, _ := os.ReadFile(file)
		names = append(names, string(data))
	}
	if total > 200 || d.Dropped.Load() == 0 {
		t.Fatalf("%d bytes held, %d dropped", total, d.Dropped.Load())
	}
	if !strings.Contains(names[len(names)-1], "batch_j") {
		t.Fatalf("newest wasn't kept: %v", names)
	}
}

func TestRejectedDataIsntRetriedForever(t *testing.T) {
	s := newStore(t)
	s.status.Store(http.StatusBadRequest)
	d, err := NewDurable(New(s.srv.URL), t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Write(context.Background(), sampleNamed("bad")); err == nil {
		t.Fatal("a refusal should be reported")
	}
	if len(d.files()) != 0 {
		t.Fatal("data the store refuses was kept to retry")
	}
}

func TestSpoolSurvivesARestart(t *testing.T) {
	s := newStore(t)
	s.status.Store(http.StatusServiceUnavailable)
	dir := t.TempDir()
	d, err := NewDurable(New(s.srv.URL), dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Write(context.Background(), sampleNamed("kept")); err != nil {
		t.Fatal(err)
	}
	// A half-written file from a crash is ignored.
	if err := os.WriteFile(filepath.Join(dir, "99.prom.tmp"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.status.Store(http.StatusNoContent)
	again, err := NewDurable(New(s.srv.URL), dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !again.pending() {
		t.Fatal("the spool wasn't noticed after a restart")
	}
	again.Replay(context.Background())
	if len(s.got) != 1 || !strings.Contains(s.got[0], "kept") {
		t.Fatalf("got %v", s.got)
	}
}

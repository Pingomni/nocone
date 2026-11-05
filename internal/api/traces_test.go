package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/problem"
	"github.com/Pingomni/nocone/internal/trace"
)

// fakePath plays back a network: which hops answer, and how fast.
type fakePath struct {
	mu   sync.Mutex
	hops []string
	lost func(hop int) bool
	ms   int
}

func (f *fakePath) Round(_ context.Context, target netip.Addr, _ string, _, _ int) (trace.Round, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := trace.Round{}
	for i, ip := range f.hops {
		hop := i + 1
		if f.lost != nil && f.lost(hop) {
			out.Probes = append(out.Probes, trace.Probe{Hop: hop})
			continue
		}
		out.Probes = append(out.Probes, trace.Probe{Hop: hop, Address: netip.MustParseAddr(ip), RTT: time.Duration(f.ms*hop) * time.Millisecond, Answered: true})
		if ip == target.String() {
			out.Reached = true
		}
	}
	return out, nil
}

type fakeNames struct{}

func (fakeNames) LookupAddr(_ context.Context, addr string) ([]string, error) {
	if addr == "198.51.100.1" {
		return []string{"gw.example."}, nil
	}
	return nil, nil
}

type sampleSink struct {
	mu   sync.Mutex
	list []metrics.Sample
}

func (s *sampleSink) Write(_ context.Context, samples []metrics.Sample) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, samples...)
	return nil
}

func TestMonitoredPaths(t *testing.T) {
	var pool *pgxpool.Pool
	path := &fakePath{hops: []string{"198.51.100.1", "198.51.100.2", "198.51.100.9"}, ms: 5}
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		s.traceEngine = path
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	wipe := func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM trace_targets; DELETE FROM problems`)
			return err
		})
	}
	wipe()
	t.Cleanup(wipe)
	send := func(method, url, body string, want int) string {
		t.Helper()
		status, reply := call(t, method, base+url, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, url, status, reply)
		}
		return reply
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(send(http.MethodPost, "/traces", `{"name":"Google","host":"198.51.100.9","interval_s":5,"enabled":true}`, 200)), &saved); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, "/traces", `{"name":"Google","host":"198.51.100.8","enabled":true}`, 400)
	send(http.MethodPost, "/traces", `{"host":"169.254.169.254","enabled":true}`, 400)
	send(http.MethodPost, "/traces", `{"host":"8.8.8.8","method":"gre","enabled":true}`, 400)

	sink := &sampleSink{}
	worker := trace.NewWorker(pool, sink, path, fakeNames{})
	now := time.Now()
	tick := func(times int) {
		t.Helper()
		for range times {
			now = now.Add(5 * time.Second)
			if err := worker.Tick(ctx, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	type detail struct {
		Target    trace.Target        `json:"target"`
		Hops      []trace.HopStat     `json:"hops"`
		Changes   []trace.RouteChange `json:"changes"`
		Diagnosis trace.Diagnosis     `json:"diagnosis"`
	}
	get := func() detail {
		t.Helper()
		var d detail
		if err := json.Unmarshal([]byte(send(http.MethodGet, "/traces/"+saved.ID, "", 200)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	tick(1)
	d := get()
	if d.Target.State != "waiting" || len(d.Hops) != 3 || d.Hops[0].Name != "gw.example" || !d.Hops[2].Final || d.Target.Address != "198.51.100.9" {
		t.Fatalf("first round: %+v", d)
	}
	// Each hop's samples go to the metric store under this tenant.
	sink.mu.Lock()
	found := 0
	for _, s := range sink.list {
		if s.Name == "nocone_trace_rtt_ms" && s.Labels["tenant"] == tenant && s.Labels["target"] == saved.ID {
			found++
		}
	}
	sink.mu.Unlock()
	if found != 3 {
		t.Fatalf("samples: %d", found)
	}
	// A path that isn't due isn't traced again.
	if err := worker.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	if d = get(); d.Hops[0].Sent != 1 {
		t.Fatalf("ran early: %+v", d.Hops[0])
	}
	tick(14)
	d = get()
	if d.Target.State != "ok" || d.Target.FinalLoss != 0 || d.Target.FinalAvg == nil || *d.Target.FinalAvg != 15 || !strings.Contains(d.Target.Diagnosis, "healthy") {
		t.Fatalf("healthy: %+v", d.Target)
	}

	// A router ignoring probes: lost at hop 2, not at the end. Not a problem.
	path.mu.Lock()
	path.lost = func(hop int) bool { return hop == 2 }
	path.mu.Unlock()
	tick(15)
	d = get()
	if d.Target.State != "ok" || d.Hops[1].Loss != 50 || len(d.Diagnosis.Ignored) != 1 || d.Diagnosis.Ignored[0] != 2 || d.Hops[1].IP != "198.51.100.2" {
		t.Fatalf("ignored loss: %+v %+v", d.Diagnosis, d.Hops[1])
	}

	// Real loss from hop 2 onward, and it becomes a problem once it has lasted.
	var count int
	path.mu.Lock()
	path.lost = func(hop int) bool { return hop >= 2 && count%2 == 0 }
	path.mu.Unlock()
	for range 40 {
		path.mu.Lock()
		count++
		path.mu.Unlock()
		tick(1)
	}
	d = get()
	if d.Target.State != "loss" || d.Diagnosis.Hop != 2 || !strings.Contains(d.Target.Diagnosis, "starting at hop 2") {
		t.Fatalf("real loss: %+v %+v", d.Target, d.Diagnosis)
	}
	problems := problem.NewStore(pool)
	if _, err := problems.Scan(ctx, tenant, "", now); err != nil {
		t.Fatal(err)
	}
	if list := send(http.MethodGet, "/problems", "", 200); strings.Contains(list, "path_loss") {
		t.Fatalf("opened too soon: %s", list)
	}
	if _, err := problems.Scan(ctx, tenant, "", now.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if list := send(http.MethodGet, "/problems", "", 200); !strings.Contains(list, "path_loss") || !strings.Contains(list, "starting at hop 2") {
		t.Fatalf("problem: %s", list)
	}

	// A route that settles elsewhere is noted, once.
	path.mu.Lock()
	path.lost = nil
	path.hops = []string{"198.51.100.1", "198.51.100.3", "198.51.100.9"}
	path.mu.Unlock()
	tick(6)
	d = get()
	if len(d.Changes) != 1 || d.Changes[0].Was[1] != "198.51.100.2" || d.Changes[0].Now[1] != "198.51.100.3" {
		t.Fatalf("route: %+v", d.Changes)
	}

	// Never reaching it, for long enough to say so.
	path.mu.Lock()
	path.hops = []string{"198.51.100.1", "198.51.100.3", "198.51.100.4"}
	path.mu.Unlock()
	tick(1)
	if d = get(); d.Target.State == "unreachable" {
		t.Fatalf("one missed round: %+v", d.Target)
	}
	tick(10)
	if d = get(); d.Target.State != "unreachable" || !strings.Contains(d.Target.Diagnosis, "198.51.100.4") {
		t.Fatalf("unreachable: %+v", d.Target)
	}

	// Paused means no more rounds.
	send(http.MethodPut, "/traces/"+saved.ID, `{"name":"Google","host":"198.51.100.9","interval_s":5,"enabled":false}`, 200)
	before := get().Hops[0].Sent
	tick(3)
	if get().Hops[0].Sent != before {
		t.Fatal("ran while paused")
	}

	// Other requests.
	send(http.MethodGet, "/traces/"+saved.ID+"?range=nonsense", "", 400)
	send(http.MethodGet, "/traces/"+saved.ID+"/series?hop=abc", "", 400)
	send(http.MethodPost, "/traces/"+saved.ID+"/run", "", 204)
	path.mu.Lock()
	path.hops = []string{"198.51.100.1", "198.51.100.9"}
	path.mu.Unlock()
	if once := send(http.MethodPost, "/traces/once", `{"host":"198.51.100.9"}`, 200); !strings.Contains(once, `"name":""`) || !strings.Contains(once, `"address":"198.51.100.9"`) {
		t.Fatalf("once: %s", once)
	}
	send(http.MethodPost, "/traces/once", `{"host":"bad host"}`, 400)

	// A viewer reads but doesn't change anything, or send probes.
	if err := auth.CreateUser(ctx, pool, "Acme", "trace-viewer", "", "viewer", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "trace-viewer", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/traces/"+saved.ID, "", viewer); status != 200 {
		t.Fatalf("viewer read: %d", status)
	}
	for _, c := range [][2]string{{http.MethodPost, "/traces"}, {http.MethodPost, "/traces/once"}, {http.MethodPost, "/traces/" + saved.ID + "/run"}, {http.MethodDelete, "/traces/" + saved.ID}} {
		if status, _ := call(t, c[0], base+c[1], `{"host":"8.8.8.8"}`, viewer); status != 403 {
			t.Fatalf("viewer %s %s: %d", c[0], c[1], status)
		}
	}
	// Scoped users see none of it, even by going to the database directly.
	scoped := db.WithDeviceScope(ctx, []string{"00000000-0000-0000-0000-000000000001"})
	if list, err := trace.NewStore(pool).List(scoped, tenant); err != nil || len(list) != 0 {
		t.Fatalf("scoped: %v %+v", err, list)
	}
	// Another customer can't see it or reach it.
	if err := auth.CreateUser(ctx, pool, "Other", "trace-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "trace-other", "correct horse battery")
	if status, body := call(t, http.MethodGet, base+"/traces", "", other); status != 200 || strings.Contains(body, saved.ID) {
		t.Fatalf("other list: %d %s", status, body)
	}
	for _, c := range [][2]string{{http.MethodGet, "/traces/" + saved.ID}, {http.MethodGet, "/traces/" + saved.ID + "/series?hop=1"}, {http.MethodDelete, "/traces/" + saved.ID}, {http.MethodPost, "/traces/" + saved.ID + "/run"}} {
		if status, _ := call(t, c[0], base+c[1], "", other); status != 404 {
			t.Fatalf("other %s %s: %d", c[0], c[1], status)
		}
	}
	send(http.MethodDelete, "/traces/"+saved.ID, "", 204)
	send(http.MethodGet, "/traces/"+saved.ID, "", 404)
}

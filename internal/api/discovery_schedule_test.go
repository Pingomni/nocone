package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

func TestDiscoverySchedules(t *testing.T) {
	var server *Server
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) { server, pool = s, p })
	ctx := context.Background()
	base := srv.URL + "/api/v1/discovery/schedules"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	for _, bad := range []string{
		`{"target":"192.0.2.0/30","every_minutes":5,"credentials":[{"version":"2c","community":"secret-one"}]}`,
		`{"target":"10.0.0.0/8","credentials":[{"version":"2c","community":"secret-one"}]}`,
		`{"target":"192.0.2.0/30"}`,
	} {
		if status, body := call(t, http.MethodPost, base, bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	// TEST-NET addresses never answer, so the runs add nothing and finish within a few seconds.
	status, body := call(t, http.MethodPost, base, `{"target":"192.0.2.0/30","credentials":[{"version":"2c","community":"secret-one"}]}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("add: %d %s", status, body)
	}
	var created struct{ ID string }
	_ = json.Unmarshal([]byte(body), &created)

	// The community is stored sealed, and never sent back.
	var stored []byte
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT credentials FROM discovery_schedules WHERE id = $1`, created.ID).Scan(&stored)
	}); err != nil || len(stored) == 0 || strings.Contains(string(stored), "secret-one") {
		t.Fatalf("stored credentials: %v, %d bytes", err, len(stored))
	}
	_, body = call(t, http.MethodGet, base, "", admin)
	if strings.Contains(body, "secret-one") || !strings.Contains(body, `"every_minutes":60`) || !strings.Contains(body, `"enabled":true`) {
		t.Fatalf("list: %s", body)
	}

	// The scheduler runs it at once, as it has never run, and only once while it's running.
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { server.discovery.RunSchedules(runCtx); close(done) }()
	var jobs string
	for range 100 {
		_, jobs = call(t, http.MethodGet, srv.URL+"/api/v1/discovery", "", admin)
		if strings.Contains(jobs, `"scheduled":true`) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	<-done
	if strings.Count(jobs, `"scheduled":true`) != 1 || !strings.Contains(jobs, `"target":"192.0.2.0/30"`) {
		t.Fatalf("scheduled run: %s", jobs)
	}
	if status, body := call(t, http.MethodPost, base+"/"+created.ID+"/run", "", admin); status != http.StatusBadRequest || !strings.Contains(body, "already running") {
		// It may have finished already; then running it again is allowed.
		if status != http.StatusAccepted {
			t.Fatalf("run while running: %d %s", status, body)
		}
	}
	_, body = call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"last_run_at":"`) || !strings.Contains(body, `"next_run_at":"`) {
		t.Fatalf("after a run: %s", body)
	}

	// Pausing it, with a bad interval refused.
	if status, _ := call(t, http.MethodPut, base+"/"+created.ID, `{"every_minutes":20000,"enabled":true}`, admin); status != http.StatusBadRequest {
		t.Fatalf("bad interval: %d", status)
	}
	if status, body := call(t, http.MethodPut, base+"/"+created.ID, `{"every_minutes":360,"enabled":false}`, admin); status != http.StatusNoContent {
		t.Fatalf("pause: %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"every_minutes":360`) || !strings.Contains(body, `"enabled":false`) || !strings.Contains(body, `"next_run_at":null`) {
		t.Fatalf("paused: %s", body)
	}

	if status, _ := call(t, http.MethodDelete, base+"/"+created.ID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+created.ID, "", admin); status != http.StatusNotFound {
		t.Fatalf("delete again: %d", status)
	}
	// Neighbours as a target is accepted too.
	if status, body := call(t, http.MethodPost, base, `{"target":"Neighbours","every_minutes":1440,"credentials":[{"version":"2c","community":"x"}]}`, admin); status != http.StatusCreated {
		t.Fatalf("neighbours: %d %s", status, body)
	}
	server.discovery.Wait()
}

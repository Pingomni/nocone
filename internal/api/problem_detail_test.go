package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/problem"
)

// One problem opens on a page of its own: what was found, and the earlier times the same thing
// happened, whether it is still open or long resolved.
func TestOneProblemWithItsEarlierOccurrences(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM problems`)
			return err
		})
	})
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.161","display_name":"core-1","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	var dev struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &dev)
	now := time.Now().UTC().Truncate(time.Second)
	insert := func(key, state string, opened time.Time, resolved *time.Time, closedBy string) string {
		t.Helper()
		var id string
		if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `
				INSERT INTO problems (tenant_id, device_id, key, kind, severity, state, title, cause, advice, evidence, occurrences, first_seen, last_seen, opened_at, resolved_at, closed_by)
				VALUES ($1, $2, $3, 'flapping', 'serious', $4, 'A port on core-1 keeps going down and up', 'The link changed state 14 times in an hour.', 'Check the cable and the optic.', '["xe-0/0/1 changed 14 times"]', 3, $5, $5, $5, $6, $7)
				RETURNING id::text`, tenant, dev.ID, key, state, opened, resolved, closedBy).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	cleared, closed := now.Add(-47*time.Hour), now.Add(-23*time.Hour)
	first := insert("flap:xe-0/0/1", "resolved", now.Add(-48*time.Hour), &cleared, "")
	second := insert("flap:xe-0/0/1", "resolved", now.Add(-24*time.Hour), &closed, "admin")
	other := insert("flap:xe-0/0/2", "resolved", now.Add(-30*time.Hour), &cleared, "")
	current := insert("flap:xe-0/0/1", "open", now.Add(-time.Hour), nil, "")

	get := func(id string) (int, problem.Detail) {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/problems/"+id, "", admin)
		var out problem.Detail
		if status == http.StatusOK {
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatal(err)
			}
		}
		return status, out
	}
	status, got := get(current)
	if status != http.StatusOK || got.ID != current || got.State != "open" || got.DeviceName != "core-1" || got.Advice == "" || len(got.Evidence) != 1 || got.Occurrences != 3 {
		t.Fatalf("the open problem: %d %+v", status, got)
	}
	// The same thing before, latest first, and not another port's flapping.
	if len(got.Earlier) != 2 || got.Earlier[0].ID != second || got.Earlier[0].ClosedBy != "admin" || got.Earlier[1].ID != first || got.Earlier[1].ResolvedAt == nil {
		t.Fatalf("earlier occurrences: %+v", got.Earlier)
	}
	// A resolved one opens too, with the others around it.
	if status, got := get(first); status != http.StatusOK || got.State != "resolved" || len(got.Earlier) != 1 || got.Earlier[0].ID != second {
		t.Fatalf("a resolved problem: %d %+v", status, got)
	}
	if status, got := get(other); status != http.StatusOK || len(got.Earlier) != 0 {
		t.Fatalf("another problem: %d %+v", status, got)
	}
	if status, _ := get("00000000-0000-4000-8000-000000000000"); status != http.StatusNotFound {
		t.Fatalf("an unknown problem: %d", status)
	}
	if status, _ := call(t, http.MethodGet, base+"/problems/not-an-id", "", admin); status != http.StatusBadRequest && status != http.StatusNotFound {
		t.Fatalf("a bad id: %d", status)
	}
}

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/gnmi"
	"github.com/Pingomni/nocone/internal/secret"
)

func TestGNMISettingsStayWithAdminsAndHideThePassword(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		s.UseGNMI(gnmi.NewStore(p, box))
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.60","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	url := base + "/devices/" + id + "/gnmi"
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusNotFound {
		t.Fatalf("before setup: %d", status)
	}
	for _, bad := range []string{`{"address":"no-port","username":"u","password":"p"}`, `{"address":"r:9339","username":"u"}`, `{"address":"r:9339","username":"u","password":"p","paths":["not-a-path"]}`} {
		if status, _ := call(t, http.MethodPut, url, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	if status, body := call(t, http.MethodPut, url, `{"address":"r:9339","username":"telemetry","password":"top-secret"}`, admin); status != http.StatusNoContent {
		t.Fatalf("save %d %s", status, body)
	}
	status, body = call(t, http.MethodGet, url, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"username":"telemetry"`) || !strings.Contains(body, gnmi.DefaultPath) || !strings.Contains(body, `"status":"waiting"`) {
		t.Fatalf("get %d %s", status, body)
	}
	if strings.Contains(body, "top-secret") {
		t.Fatalf("the password came back: %s", body)
	}
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if status, _ := call(t, method, url, "", other); status != http.StatusNotFound {
			t.Errorf("%s across tenants: %d", method, status)
		}
	}
	if status, _ := call(t, http.MethodPut, url, `{"address":"evil:9339","username":"u","password":"p"}`, other); status != http.StatusNotFound {
		t.Errorf("save across tenants: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, url, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
}

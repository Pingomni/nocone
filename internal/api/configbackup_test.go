package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

func TestConfigBackupIsForAdminsAndAudited(t *testing.T) {
	oxidized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/node/fetch/192.0.2.50":
			fmt.Fprint(w, "hostname core\nsnmp-server community secret-community RO\n<script>alert(1)</script>\n")
		case "/node/fetch/core-name":
			w.WriteHeader(http.StatusInternalServerError) // what it answers for a node it doesn't know
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer oxidized.Close()
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		s.UseOxidized(oxidized.URL)
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.50","display_name":"core-name","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	req, _ := http.NewRequest(http.MethodGet, base+"/devices/"+id+"/config", nil)
	req.AddCookie(admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(config), "hostname core") {
		t.Fatalf("%d %s", res.StatusCode, config)
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("a configuration could run as a page: %v", res.Header)
	}
	var tenant string
	var audited int
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	err = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'device.config_view' AND at > now() - interval '1 minute'`).Scan(&audited)
	})
	if err != nil || audited == 0 {
		t.Fatalf("not audited: %d %v", audited, err)
	}
	// An operator can see the device, but not the configuration with its passwords.
	if status, _ := call(t, http.MethodPost, base+"/users", `{"username":"op","role":"operator","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'op'`); err != nil {
		t.Fatal(err)
	}
	op := signIn(t, srv.URL, "op", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/devices/"+id+"/config", "", op); status != http.StatusForbidden {
		t.Errorf("operator: %d", status)
	}
	// Nor can another tenant's administrator.
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/devices/"+id+"/config", "", other); status != http.StatusNotFound {
		t.Errorf("another tenant: %d", status)
	}
}

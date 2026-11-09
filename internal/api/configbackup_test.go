package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/configbackup"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

func TestConfigVersionsKeepChangesAndStayPrivate(t *testing.T) {
	current := "hostname core\nsnmp-server community first-secret RO\n"
	oxidized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/nodes.json" {
			fmt.Fprint(w, `[{"name":"192.0.2.51","ip":"192.0.2.51","group":"Acme"}]`)
			return
		}
		if ungrouped(r.URL.Path) == "/node/fetch/192.0.2.51" {
			fmt.Fprint(w, current)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer oxidized.Close()
	var pool *pgxpool.Pool
	var store *configbackup.Store
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		store = configbackup.NewStore(p, box, oxidized.URL)
		s.UseConfigBackup(store)
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.51","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	id := body[strings.Index(body, `"id":"`)+6:]
	id = id[:strings.Index(id, `"`)]
	versions := base + "/devices/" + id + "/config/versions"

	// The first read is a baseline, an unchanged one adds nothing, and a change adds a version and an event.
	check := func() {
		t.Helper()
		if err := store.CheckAll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check()
	check()
	var list []configbackup.Version
	read := func() {
		t.Helper()
		status, body := call(t, http.MethodGet, versions, "", admin)
		if status != http.StatusOK {
			t.Fatalf("versions %d %s", status, body)
		}
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if len(list) != 1 {
		t.Fatalf("after two identical reads: %+v", list)
	}
	current = "hostname core\nsnmp-server community second-secret RO\nntp server 192.0.2.1\n"
	check()
	read()
	if len(list) != 2 || list[0].Added != 2 || list[0].Removed != 1 {
		t.Fatalf("after a change: %+v", list)
	}
	status, body = call(t, http.MethodGet, versions+"/"+list[0].ID+"?view=diff", "", admin)
	if status != http.StatusOK || !strings.Contains(body, "-snmp-server community first-secret RO") || !strings.Contains(body, "+ntp server 192.0.2.1") {
		t.Fatalf("diff %d %s", status, body)
	}
	if status, body = call(t, http.MethodGet, versions+"/"+list[1].ID, "", admin); status != http.StatusOK || !strings.Contains(body, "first-secret") {
		t.Fatalf("old version %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, versions+"/"+list[1].ID+"?view=diff", "", admin); status != http.StatusNotFound {
		t.Errorf("diff of the first version: %d", status)
	}

	// Stored encrypted, so a database dump doesn't give away the passwords.
	var tenant string
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	var plain, events, audited int
	err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_configs WHERE position('secret'::bytea IN sealed) > 0`).Scan(&plain); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1 AND message LIKE 'Configuration changed%'`, id).Scan(&events); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'device.config_view'`).Scan(&audited)
	})
	if err != nil || plain != 0 || events != 1 || audited < 2 {
		t.Fatalf("plain %d, events %d, audited %d, %v", plain, events, audited, err)
	}

	if status, _ := call(t, http.MethodPost, base+"/users", `{"username":"op2","role":"operator","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'op2'`); err != nil {
		t.Fatal(err)
	}
	op := signIn(t, srv.URL, "op2", "correct horse battery")
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin2", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin2", "correct horse battery")
	for _, url := range []string{versions, versions + "/" + list[0].ID, versions + "/" + list[0].ID + "?view=diff"} {
		if status, _ := call(t, http.MethodGet, url, "", op); status != http.StatusForbidden {
			t.Errorf("operator on %s: %d", url, status)
		}
		if status, _ := call(t, http.MethodGet, url, "", other); status != http.StatusNotFound {
			t.Errorf("another tenant on %s: %d", url, status)
		}
	}
}

// ungrouped drops the tenant's Oxidized group, which is in the path once there are several tenants.
func ungrouped(path string) string { return strings.Replace(path, "/node/fetch/Acme/", "/node/fetch/", 1) }

func TestConfigBackupIsForAdminsAndAudited(t *testing.T) {
	var grouped, flat bool
	oxidized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/nodes.json" {
			// Another tenant's group holds a node of the same name, which must not be fetched.
			fmt.Fprint(w, `[{"name":"192.0.2.50","ip":"192.0.2.50","group":"Acme"},{"name":"core-name","ip":"192.0.2.99","group":"Other"}]`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/node/fetch/Acme/") {
			grouped = true
		} else {
			flat = true
		}
		switch ungrouped(r.URL.Path) {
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
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		s.UseConfigBackup(configbackup.NewStore(p, box, oxidized.URL))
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
	// With several tenants, a device is looked up only in its own tenant's Oxidized group, so a
	// tenant can't name a device after another tenant's router.
	var tenants int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&tenants); err != nil {
		t.Fatal(err)
	}
	if tenants > 1 && (!grouped || flat) {
		t.Fatalf("looked up outside the tenant's group: grouped=%v flat=%v", grouped, flat)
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

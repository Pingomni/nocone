package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestAdminRoutesAreForbiddenForOthers(t *testing.T) {
	srv := testServer(t)
	addUser(t, "Acme", "operator", "operator")
	cookie := loginAs(t, srv.URL, "operator")
	for _, path := range []string{"/api/v1/users", "/api/v1/audit", "/api/v1/channels"} {
		if res := get(t, srv.URL+path, cookie); res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
	if res := post(t, srv.URL+"/api/v1/users", `{"username":"x","role":"admin","password":"correct horse battery"}`, nil, cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("create user: %d", res.StatusCode)
	}
}

func TestTemporaryPasswordMustBeChangedFirst(t *testing.T) {
	srv := testServer(t)
	admin := loginAs(t, srv.URL, "admin")
	res := post(t, srv.URL+"/api/v1/users", `{"username":"newbie","role":"viewer","password":"correct horse battery"}`, nil, admin)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d", res.StatusCode)
	}
	cookie := loginAs(t, srv.URL, "newbie")
	blocked := get(t, srv.URL+"/api/v1/devices", cookie)
	if blocked.StatusCode != http.StatusForbidden || !strings.Contains(readAll(t, blocked), "password_change_required") {
		t.Fatalf("not blocked: %d", blocked.StatusCode)
	}
	if res := get(t, srv.URL+"/api/v1/auth/me", cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("me: %d", res.StatusCode)
	}
	change := post(t, srv.URL+"/api/v1/account/password", `{"current_password":"correct horse battery","new_password":"a new long passphrase"}`, nil, cookie)
	if change.StatusCode != http.StatusNoContent {
		t.Fatalf("change: %d %s", change.StatusCode, readAll(t, change))
	}
	if res := get(t, srv.URL+"/api/v1/devices", cookie); res.StatusCode != http.StatusOK {
		t.Fatalf("after change: %d", res.StatusCode)
	}
}

func TestAuditEndpointShowsActionsWithoutSecrets(t *testing.T) {
	srv := testServer(t)
	cookie := loginAs(t, srv.URL, "admin")
	post(t, srv.URL+"/api/v1/devices", `{"host":"192.0.2.9","force":true,"snmp":{"version":"2c","community":"top-secret-community"}}`, nil, cookie)
	text := readAll(t, get(t, srv.URL+"/api/v1/audit", cookie))
	if !strings.Contains(text, "device.create") || !strings.Contains(text, "auth.login") {
		t.Fatalf("missing entries: %s", text)
	}
	if strings.Contains(text, "top-secret") {
		t.Fatalf("audit log leaks a secret: %s", text)
	}
}

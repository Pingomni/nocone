package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestTenantProfile(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1/tenant/profile"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	reset := func() { call(t, http.MethodPut, base, `{"org_type":"provider"}`, admin) }
	defer reset()

	reset()
	status, body := call(t, http.MethodGet, base, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"plural":"Customers"`) || !strings.Contains(body, `"billing":true`) {
		t.Fatalf("a provider: %d %s", status, body)
	}
	for _, bad := range []string{`{"org_type":"isp"}`, `{"org_type":"datacenter","custom_singular":"Team"}`, `{"org_type":"datacenter","custom_singular":"` + strings.Repeat("x", 40) + `","custom_plural":"x"}`} {
		if status, body := call(t, http.MethodPut, base, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, status, body)
		}
	}
	// A data centre works in projects, without billing.
	status, body = call(t, http.MethodPut, base, `{"org_type":"datacenter"}`, admin)
	if status != http.StatusOK || !strings.Contains(body, `"singular":"Project"`) || !strings.Contains(body, `"billing":false`) {
		t.Fatalf("a data centre: %d %s", status, body)
	}
	// Its own names, and billing on after all, to check a carrier's invoice.
	status, body = call(t, http.MethodPut, base, `{"org_type":"datacenter","custom_singular":" Department ","custom_plural":"Departments","custom_billing":true}`, admin)
	if status != http.StatusOK || !strings.Contains(body, `"singular":"Department"`) || !strings.Contains(body, `"plural":"Departments"`) || !strings.Contains(body, `"billing":true`) {
		t.Fatalf("own names: %d %s", status, body)
	}
	// Anyone signed in reads it; only administrators change it.
	addUser(t, "Acme", "profile-viewer", "viewer")
	viewer := loginAs(t, srv.URL, "profile-viewer")
	if status, body := call(t, http.MethodGet, base, "", viewer); status != http.StatusOK || !strings.Contains(body, "Departments") {
		t.Fatalf("viewer reads: %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPut, base, `{"org_type":"provider"}`, viewer); status != http.StatusForbidden {
		t.Fatalf("viewer changed it: %d", status)
	}
}

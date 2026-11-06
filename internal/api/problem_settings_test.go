package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestProblemSettings(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1/problems/settings"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	status, body := call(t, http.MethodGet, base, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"id":"l2_loop"`) || !strings.Contains(body, `"key":"cpu_percent"`) || !strings.Contains(body, `"disabled":[]`) || strings.Contains(body, `"limits":null`) {
		t.Fatalf("get: %d %s", status, body)
	}
	for _, bad := range []string{`{"disabled":["nonsense"]}`, `{"limits":{"cpu_percent":5}}`, `{"limits":{"ping_loss_warning":60,"ping_loss_serious":40}}`} {
		if status, body := call(t, http.MethodPut, base, bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	status, body = call(t, http.MethodPut, base, `{"disabled":["rogue_dhcp"],"limits":{"cpu_percent":75,"saturated_percent":90}}`, admin)
	if status != http.StatusOK {
		t.Fatalf("save: %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"disabled":["rogue_dhcp"]`) || !strings.Contains(body, `"limits":{"cpu_percent":75}`) {
		t.Fatalf("saved: %s", body)
	}
	// Back to defaults.
	if status, body := call(t, http.MethodPut, base, `{}`, admin); status != http.StatusOK || body != `{"disabled":[],"limits":{}}`+"\n" {
		t.Fatalf("reset: %d %q", status, body)
	}
}

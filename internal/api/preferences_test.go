package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestPreferences(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1/account/preferences"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	if status, body := call(t, http.MethodGet, base, "", admin); status != http.StatusOK || !strings.Contains(body, `"views":{}`) {
		t.Fatalf("empty: %d %s", status, body)
	}
	for _, bad := range []string{`{"tz":"Mars/Olympus"}`, `{"clock":"13"}`, `{"units":"furlongs"}`, `{"start_page":"https://evil.example"}`, `{"start_page":"/settings"}`,
		`{"views":{"devices":[{"name":"A","state":{}},{"name":"a","state":{}}]}}`, `{"views":{"../x":[{"name":"A","state":{}}]}}`, `{"views":{"devices":[{"name":"","state":{}}]}}`} {
		if status, body := call(t, http.MethodPut, base, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, status, body)
		}
	}
	good := `{"tz":"Europe/Tirane","clock":"24","units":"bytes","start_page":"/dashboard?d=6f1c3c2e-0000-4000-8000-000000000001","views":{"devices":[{"name":" Down ones ","state":{"query":"down","sort":"name"}}]}}`
	if status, body := call(t, http.MethodPut, base, good, admin); status != http.StatusOK {
		t.Fatalf("save: %d %s", status, body)
	}
	_, body := call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"tz":"Europe/Tirane"`) || !strings.Contains(body, `"name":"Down ones"`) || !strings.Contains(body, `"query":"down"`) {
		t.Fatalf("saved: %s", body)
	}
}

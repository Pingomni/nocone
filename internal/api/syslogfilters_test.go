package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSyslogFiltersAPI(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1/syslog/filters"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	if status, body := call(t, http.MethodGet, base, "", admin); status != http.StatusOK || body != "[]\n" {
		t.Fatalf("list: %d %s", status, body)
	}
	for _, bad := range []string{`{"action":"drop"}`, `{"action":"severity","text_pattern":"x"}`, `{"action":"severity","text_pattern":"x","severity":9}`, `{"action":"drop","text_pattern":"x","device_id":"6f1c3c2e-0000-4000-8000-000000000000"}`} {
		if status, body := call(t, http.MethodPost, base, bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	if status, body := call(t, http.MethodPost, base+"/preview", `{"text_pattern":"link down"}`, admin); status != http.StatusOK || !strings.Contains(body, `"checked":`) {
		t.Fatalf("preview: %d %s", status, body)
	}
	status, body := call(t, http.MethodPost, base, `{"action":"severity","severity":6,"text_pattern":"%LINK-3-*"}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("add: %d %s", status, body)
	}
	var created struct{ ID string }
	_ = json.Unmarshal([]byte(body), &created)
	_, body = call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"severity":6`) || !strings.Contains(body, `"hits":0`) {
		t.Fatalf("listed: %s", body)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+created.ID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
}

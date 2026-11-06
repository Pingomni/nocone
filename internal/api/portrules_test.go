package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPortRulesAPI(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1/port-rules"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	status, body := call(t, http.MethodGet, base, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"rules":[]`) || !strings.Contains(body, `"name":"Loopback"`) {
		t.Fatalf("list: %d %s", status, body)
	}
	for _, bad := range []string{`{"action":"mute"}`, `{"action":"drop","name_pattern":"x"}`, `{"action":"skip","types":[9999]}`, `{"action":"mute","name_pattern":"x","group_id":"6f1c3c2e-0000-4000-8000-000000000000"}`} {
		if status, body := call(t, http.MethodPost, base, bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	status, body = call(t, http.MethodPost, base+"/preview", `{"name_pattern":"vlan*"}`, admin)
	if status != http.StatusOK || body != `{"devices":0,"examples":[],"ports":0}`+"\n" {
		t.Fatalf("preview: %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base, `{"action":"mute","name_pattern":"vlan*","types":[135,136]}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("add: %d %s", status, body)
	}
	var created struct{ ID string }
	_ = json.Unmarshal([]byte(body), &created)
	_, body = call(t, http.MethodGet, base, "", admin)
	if !strings.Contains(body, `"label":"Ports named vlan*, VLAN"`) || !strings.Contains(body, `"action":"mute"`) {
		t.Fatalf("listed: %s", body)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+created.ID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+created.ID, "", admin); status != http.StatusNotFound {
		t.Fatalf("delete again: %d", status)
	}
}

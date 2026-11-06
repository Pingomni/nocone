package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDeviceAccessLevels(t *testing.T) {
	srv := testServer(t)
	addUser(t, "Acme", "nightshift", "operator")
	admin := loginAs(t, srv.URL, "admin")
	base := srv.URL + "/api/v1"
	add := func(host string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","force":true,"snmp":{"version":"none"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("add %s: %d %s", host, status, body)
		}
		var d struct{ ID string }
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	core, edge, watched, hidden := add("192.0.2.41"), add("192.0.2.42"), add("192.0.2.43"), add("192.0.2.44")
	if status, body := call(t, http.MethodPost, base+"/groups", `{"name":"Core","devices":["`+core+`"]}`, admin); status != http.StatusNoContent {
		t.Fatalf("group: %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, base+"/groups", `{"name":"Edge","devices":["`+edge+`"]}`, admin); status != http.StatusNoContent {
		t.Fatalf("group: %d %s", status, body)
	}
	var groups []struct{ ID, Name string }
	_, body := call(t, http.MethodGet, base+"/groups", "", admin)
	_ = json.Unmarshal([]byte(body), &groups)
	groupID := map[string]string{}
	for _, g := range groups {
		groupID[g.Name] = g.ID
	}
	var users []struct{ ID, Username string }
	_, body = call(t, http.MethodGet, base+"/users", "", admin)
	_ = json.Unmarshal([]byte(body), &users)
	var userID string
	for _, u := range users {
		if u.Username == "nightshift" {
			userID = u.ID
		}
	}
	// Core in full, Edge to look at, and one more device on its own, also to look at.
	access := `{"scoped":true,"access":[{"kind":"group","id":"` + groupID["Core"] + `"},{"kind":"group","id":"` + groupID["Edge"] + `","view_only":true},{"kind":"device","id":"` + watched + `","view_only":true}]}`
	if status, body := call(t, http.MethodPut, base+"/users/"+userID+"/scope", access, admin); status != http.StatusNoContent {
		t.Fatalf("scope: %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base+"/users", "", admin)
	if !strings.Contains(body, `"kind":"device"`) || !strings.Contains(body, `"view_only":true`) {
		t.Fatalf("listed access: %s", body)
	}

	night := loginAs(t, srv.URL, "nightshift")
	_, body = call(t, http.MethodGet, base+"/devices", "", night)
	for _, id := range []string{core, edge, watched} {
		if !strings.Contains(body, id) {
			t.Errorf("can't see %s", id)
		}
	}
	if strings.Contains(body, hidden) {
		t.Error("sees a device outside their access")
	}
	notes := `{"notes":"checked"}`
	if status, body := call(t, http.MethodPut, base+"/devices/"+core+"/notes", notes, night); status != http.StatusNoContent && status != http.StatusOK {
		t.Errorf("full access: %d %s", status, body)
	}
	for _, id := range []string{edge, watched} {
		if status, body := call(t, http.MethodPut, base+"/devices/"+id+"/notes", notes, night); status != http.StatusForbidden || !strings.Contains(body, "view this device") {
			t.Errorf("view only %s: %d %s", id, status, body)
		}
		if status, _ := call(t, http.MethodGet, base+"/devices/"+id, "", night); status != http.StatusOK {
			t.Errorf("view only %s can't be read: %d", id, status)
		}
	}
	if status, _ := call(t, http.MethodPost, base+"/devices/"+edge+"/poll", "", night); status != http.StatusForbidden {
		t.Errorf("polled a view-only device: %d", status)
	}
	// The old form, a list of groups, still means full access to them.
	if status, _ := call(t, http.MethodPut, base+"/users/"+userID+"/scope", `{"scoped":true,"groups":["`+groupID["Edge"]+`"]}`, admin); status != http.StatusNoContent {
		t.Fatal("old form")
	}
	night = loginAs(t, srv.URL, "nightshift")
	if status, body := call(t, http.MethodPut, base+"/devices/"+edge+"/notes", notes, night); status == http.StatusForbidden {
		t.Errorf("full access by the old form: %d %s", status, body)
	}
}

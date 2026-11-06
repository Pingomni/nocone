package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDeviceFields(t *testing.T) {
	srv := testServer(t)
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	create := func(body string) string {
		t.Helper()
		status, text := call(t, http.MethodPost, base+"/device-fields", body, admin)
		if status != http.StatusCreated {
			t.Fatalf("%s: %d %s", body, status, text)
		}
		var f struct{ ID string }
		_ = json.Unmarshal([]byte(text), &f)
		return f.ID
	}
	for _, bad := range []string{`{"name":"","kind":"text"}`, `{"name":"X","kind":"colour"}`, `{"name":"Tier","kind":"choice","choices":[]}`} {
		if status, body := call(t, http.MethodPost, base+"/device-fields", bad, admin); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, status, body)
		}
	}
	owner := create(`{"name":"Owner","kind":"text","show_in_list":true}`)
	tier := create(`{"name":"Tier","kind":"choice","choices":["Gold"," Silver ","Gold"]}`)
	ends := create(`{"name":"Contract ends","kind":"date"}`)
	circuit := create(`{"name":"Circuit","kind":"link"}`)
	if status, _ := call(t, http.MethodPost, base+"/device-fields", `{"name":"Owner","kind":"text"}`, admin); status != http.StatusBadRequest {
		t.Fatalf("a second field named Owner: %d", status)
	}

	status, body := call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.71","force":true,"snmp":{"version":"none"}}`, admin)
	if status != http.StatusCreated {
		t.Fatal(body)
	}
	var d struct{ ID string }
	_ = json.Unmarshal([]byte(body), &d)
	for _, bad := range []string{`{"` + tier + `":"Bronze"}`, `{"` + ends + `":"next week"}`, `{"` + circuit + `":"javascript:alert(1)"}`, `{"6f1c3c2e-0000-4000-8000-000000000000":"x"}`} {
		if status, body := call(t, http.MethodPut, base+"/devices/"+d.ID+"/fields", bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, status, body)
		}
	}
	values := `{"` + owner + `":" Finance ","` + tier + `":"Gold","` + ends + `":"2027-03-31","` + circuit + `":"https://carrier.example/c/123"}`
	if status, body := call(t, http.MethodPut, base+"/devices/"+d.ID+"/fields", values, admin); status != http.StatusNoContent {
		t.Fatalf("set: %d %s", status, body)
	}
	_, body = call(t, http.MethodGet, base+"/devices/"+d.ID, "", admin)
	if !strings.Contains(body, `"`+owner+`":"Finance"`) || !strings.Contains(body, `"`+tier+`":"Gold"`) {
		t.Fatalf("device: %s", body)
	}
	// Groups can pick devices by a field.
	_, body = call(t, http.MethodPost, base+"/groups/preview", `{"rules":[{"field":"field:`+tier+`","op":"equals","value":"gold"}]}`, admin)
	if !strings.Contains(body, d.ID) {
		t.Fatalf("group by field: %s", body)
	}
	_, body = call(t, http.MethodGet, base+"/device-fields", "", admin)
	if !strings.Contains(body, `"choices":["Gold","Silver"]`) || !strings.Contains(body, `"used":1`) {
		t.Fatalf("fields: %s", body)
	}
	// Clearing one value, then deleting a field, removes it from the device.
	if status, _ := call(t, http.MethodPut, base+"/devices/"+d.ID+"/fields", `{"`+owner+`":""}`, admin); status != http.StatusNoContent {
		t.Fatal("clear")
	}
	if status, _ := call(t, http.MethodDelete, base+"/device-fields/"+tier, "", admin); status != http.StatusNoContent {
		t.Fatal("delete field")
	}
	_, body = call(t, http.MethodGet, base+"/devices/"+d.ID, "", admin)
	if strings.Contains(body, owner) || strings.Contains(body, tier) || !strings.Contains(body, ends) {
		t.Fatalf("after clearing and deleting: %s", body)
	}
}

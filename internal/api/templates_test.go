package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/sources"
	"github.com/Pingomni/nocone/internal/templates"
)

// A ready-made template, linked through a group, gives its devices custom OIDs, sources and rules
// that cover only them, and takes it all away again when they leave.
func TestTemplatesApplyToTheirDevices(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		box, _ := secret.New(make([]byte, 32))
		src := sources.NewStore(p, box, nil)
		s.UseSources(src)
		s.UseTemplates(templates.NewStore(p, src))
	})
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	t.Cleanup(func() {
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM templates; DELETE FROM custom_oids; DELETE FROM metric_sources`)
			return err
		})
	})
	add := func(host, name string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/devices", `{"host":"`+host+`","display_name":"`+name+`","force":true,"snmp":{"version":"2c","community":"x"}}`, admin)
		if status != http.StatusCreated {
			t.Fatalf("device %d %s", status, body)
		}
		var d struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &d)
		return d.ID
	}
	ups, server, other := add("192.0.2.181", "ups-a"), add("2001:db8::5", "srv-a"), add("192.0.2.183", "core")

	if status, body := call(t, http.MethodGet, base+"/templates/examples", "", admin); status != http.StatusOK || !strings.Contains(body, `"id":"ups-mib"`) || !strings.Contains(body, `"id":"linux-node-exporter"`) {
		t.Fatalf("examples %d %s", status, body)
	}
	importIt := func(example string) string {
		t.Helper()
		status, body := call(t, http.MethodPost, base+"/templates/import", `{"example":"`+example+`"}`, admin)
		if status != http.StatusOK {
			t.Fatalf("import %s: %d %s", example, status, body)
		}
		var r struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &r)
		return r.ID
	}
	upsID, nodeID := importIt("ups-mib"), importIt("linux-node-exporter")
	if status, _ := call(t, http.MethodPost, base+"/templates/import", `{"example":"ups-mib"}`, admin); status != http.StatusBadRequest {
		t.Fatalf("a second template with the same name: %d", status)
	}
	get := func(id string) templates.Template {
		t.Helper()
		status, body := call(t, http.MethodGet, base+"/templates/"+id, "", admin)
		if status != http.StatusOK {
			t.Fatalf("get %d %s", status, body)
		}
		var tpl templates.Template
		_ = json.Unmarshal([]byte(body), &tpl)
		return tpl
	}
	upsTpl := get(upsID)
	if len(upsTpl.CustomOIDIDs) != 5 || upsTpl.Rules != 3 || len(upsTpl.Variables) != 2 {
		t.Fatalf("UPS template %+v", upsTpl)
	}

	// The UPS template goes on through a group, the node exporter one directly.
	var group, tenant string
	_ = pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&tenant)
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO device_groups (tenant_id, name) VALUES ($1, 'UPSes') RETURNING id::text`, tenant).Scan(&group); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO device_group_members (group_id, device_id, tenant_id) VALUES ($1, $2, $3)`, group, ups, tenant)
		return err
	})
	save := func(tpl templates.Template) {
		t.Helper()
		raw, _ := json.Marshal(tpl)
		if status, body := call(t, http.MethodPut, base+"/templates/"+tpl.ID, string(raw), admin); status != http.StatusOK {
			t.Fatalf("save %d %s", status, body)
		}
	}
	upsTpl.GroupIDs = []string{group}
	save(upsTpl)
	nodeTpl := get(nodeID)
	nodeTpl.DeviceIDs = []string{server}
	save(nodeTpl)

	oidsOn := func(deviceID string) int {
		var list []device.CustomOID
		_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			var err error
			list, err = device.CustomOIDsFor(ctx, tx, deviceID)
			return err
		})
		return len(list)
	}
	if oidsOn(ups) != 5 || oidsOn(other) != 0 {
		t.Fatalf("custom OIDs: ups %d, other %d", oidsOn(ups), oidsOn(other))
	}
	status, body := call(t, http.MethodGet, base+"/metric-sources", "", admin)
	if status != http.StatusOK || strings.Count(body, `"name":"Node exporter"`) != 1 || !strings.Contains(body, `"url":"http://[2001:db8::5]:9100/metrics"`) || !strings.Contains(body, `"template":"Linux server (Prometheus node exporter)"`) {
		t.Fatalf("copies %d %s", status, body)
	}
	var copyID string
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM metric_sources WHERE template_source_id IS NOT NULL`).Scan(&copyID)
	})
	if status, _ := call(t, http.MethodDelete, base+"/metric-sources/"+copyID, "", admin); status != http.StatusNotFound {
		t.Fatalf("a template's copy was deleted on its own: %d", status)
	}

	// The template's rule covers only its devices, and fills in the template's variable.
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET status = 'up';
			INSERT INTO entities (tenant_id, device_id, kind, key, name, value) SELECT tenant_id, id, 'custom', 'custom-x', 'UPS battery charge', 40 FROM devices`)
		return err
	})
	status, body = call(t, http.MethodGet, base+"/alert-rules", "", admin)
	var rules []struct {
		ID, Name, TemplateID, TemplateName string
	}
	var list []map[string]any
	_ = json.Unmarshal([]byte(body), &list)
	for _, r := range list {
		if r["template_id"] != "" {
			rules = append(rules, struct{ ID, Name, TemplateID, TemplateName string }{r["id"].(string), r["name"].(string), r["template_id"].(string), r["template_name"].(string)})
		}
	}
	if len(rules) != 5 {
		t.Fatalf("%d template rules: %s", len(rules), body)
	}
	var low string
	for _, r := range rules {
		if r.Name == "UPS battery low" {
			low = r.ID
		}
	}
	status, body = call(t, http.MethodGet, base+"/alert-rules/"+low+"/entries", "", admin)
	if status != http.StatusOK || !strings.Contains(body, "ups-a") || strings.Contains(body, `"core"`) || !strings.Contains(body, `"{$UPS_CHARGE_LOW}":"50"`) || !strings.Contains(body, `"status":"failing"`) {
		t.Fatalf("entries %d %s", status, body)
	}

	// Export carries what to watch, not where; leaving the group takes it all away.
	status, body = call(t, http.MethodGet, base+"/templates/"+upsID+"/export", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"format":"nocone-template"`) || !strings.Contains(body, `"1.3.6.1.2.1.33.1.2.4.0"`) || strings.Contains(body, group) || strings.Count(body, `"kind":"checker"`) != 3 {
		t.Fatalf("export %d %s", status, body)
	}
	if status, body := call(t, http.MethodPost, base+"/templates/import", `{"name":"UPS copy","file":`+body+`}`, admin); status != http.StatusOK {
		t.Fatalf("import the export %d %s", status, body)
	}
	_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM device_group_members WHERE device_id = $1`, ups)
		return err
	})
	_ = db.AsSystem(ctx, pool, func(tx pgx.Tx) error { return templates.Apply(ctx, tx) })
	if oidsOn(ups) != 0 {
		t.Fatal("custom OIDs stayed after the device left the group")
	}
	if status, _ := call(t, http.MethodDelete, base+"/templates/"+nodeID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
	if _, body := call(t, http.MethodGet, base+"/metric-sources", "", admin); strings.Contains(body, "Node exporter") {
		t.Fatalf("copies stayed after the template went: %s", body)
	}
	if status, _ := call(t, http.MethodPost, base+"/templates/import", `{"file":{"format":"something-else","version":1,"name":"x"}}`, admin); status != http.StatusBadRequest {
		t.Fatalf("a file that isn't a template: %d", status)
	}
}

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// What used to be an administrator's alone is refused to operators and viewers, and given one
// permission at a time by a custom role.
func TestAdministratorAreasByPermission(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	var tenant, tenantName string
	if err := pool.QueryRow(ctx, `SELECT u.tenant_id::text, t.name FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.username = 'admin'`).Scan(&tenant, &tenantName); err != nil {
		t.Fatal(err)
	}
	addUser(t, tenantName, "perm-operator", "operator")
	addUser(t, tenantName, "perm-auditor", "viewer")
	operator := loginAs(t, srv.URL, "perm-operator")

	areas := map[string]string{
		"audit.view":           "/audit",
		"notifications.manage": "/channels",
		"collectors.manage":    "/collectors",
		"devices.groups":       "/groups",
		"reports.schedule":     "/report-schedules",
	}
	for permission, path := range areas {
		// The plain test server has no collector store, so that one is only checked for refusal.
		if status, _ := call(t, http.MethodGet, base+path, "", admin); status != http.StatusOK && path != "/collectors" {
			t.Errorf("administrator on %s: %d", path, status)
		}
		if status, body := call(t, http.MethodGet, base+path, "", operator); status != http.StatusForbidden || strings.Contains(body, "password") {
			t.Errorf("an operator without %s read %s: %d %s", permission, path, status, body)
		}
	}
	if status, _ := call(t, http.MethodPut, base+"/ddos/settings", `{"enabled":true,"min_pps":50000,"min_mbps":500,"factor":4,"networks":""}`, operator); status != http.StatusForbidden {
		t.Errorf("an operator changed DDoS detection: %d", status)
	}

	// A role that grants the audit log gives that and nothing else.
	status, body := call(t, http.MethodPost, base+"/roles", `{"name":"Auditor","permissions":["audit.view"]}`, admin)
	if status != http.StatusCreated && status != http.StatusNoContent && status != http.StatusOK {
		t.Fatalf("role %d %s", status, body)
	}
	t.Cleanup(func() {
		_ = db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM roles WHERE name = 'Auditor'`)
			return err
		})
	})
	var roleID string
	if err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text FROM roles WHERE name = 'Auditor'`).Scan(&roleID)
	}); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, http.MethodPut, base+"/users/"+userID(t, pool, "perm-auditor")+"/custom-role", `{"role_id":"`+roleID+`"}`, admin); status != http.StatusNoContent {
		t.Fatalf("assign %d %s", status, body)
	}
	auditor := loginAs(t, srv.URL, "perm-auditor")
	if status, body := call(t, http.MethodGet, base+"/audit", "", auditor); status != http.StatusOK {
		t.Fatalf("the auditor can't read the audit log: %d %s", status, body)
	}
	for _, path := range []string{"/channels", "/collectors", "/users", "/roles", "/settings"} {
		if status, _ := call(t, http.MethodGet, base+path, "", auditor); status != http.StatusForbidden {
			t.Errorf("the auditor read %s: %d", path, status)
		}
	}
	status, body = call(t, http.MethodGet, base+"/account/permissions", "", auditor)
	if status != http.StatusOK || !strings.Contains(body, `"audit.view"`) || strings.Contains(body, "devices.manage") {
		t.Fatalf("own permissions %d %s", status, body)
	}

	// A limited token made by the administrator can't reach what it wasn't given, or administer.
	status, body = call(t, http.MethodPost, base+"/account/tokens", `{"name":"Audit export","limited":true,"permissions":["audit.view"],"networks":["127.0.0.0/8","::1"]}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("token %d %s", status, body)
	}
	token := body[strings.Index(body, "noc_"):]
	token = token[:strings.Index(token, `"`)]
	bearer := func(path string) int {
		req, _ := http.NewRequest(http.MethodGet, base+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := bearer("/audit"); got != http.StatusOK {
		t.Fatalf("limited token on the audit log: %d", got)
	}
	for _, path := range []string{"/users", "/channels", "/roles"} {
		if got := bearer(path); got != http.StatusForbidden {
			t.Errorf("limited token on %s: %d", path, got)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE api_tokens SET allowed_networks = '{203.0.113.0/24}' WHERE name = 'Audit export'`); err != nil {
		t.Fatal(err)
	}
	if got := bearer("/audit"); got != http.StatusUnauthorized {
		t.Fatalf("token used from outside its networks: %d", got)
	}
}

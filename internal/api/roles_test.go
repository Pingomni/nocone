package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
)

func call(t *testing.T, method, url, body string, session *http.Cookie) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if session != nil {
		req.AddCookie(session)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

func userID(t *testing.T, pool *pgxpool.Pool, username string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE username = $1`, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCustomRoleGrantsOnlyWhatItSays(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, body := call(t, http.MethodPost, base+"/users", `{"username":"ack-only","role":"viewer","password":"correct horse battery"}`, admin); status != http.StatusCreated {
		t.Fatalf("create user %d %s", status, body)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'ack-only'`); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, http.MethodPost, base+"/roles", `{"name":"Ack desk","permissions":["alerts.ack","devices.nonsense"]}`, admin); status != http.StatusBadRequest {
		t.Fatalf("unknown permission: %d %s", status, body)
	}
	// Administrator-only work isn't on the list, so it can't be granted.
	if status, _ := call(t, http.MethodPost, base+"/roles", `{"name":"Sneaky","permissions":["users.manage"]}`, admin); status != http.StatusBadRequest {
		t.Fatalf("granted an unlisted permission: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/roles", `{"name":"Maintenance desk","permissions":["devices.maintenance"]}`, admin); status != http.StatusCreated {
		t.Fatalf("create role %d %s", status, body)
	}
	_, list := call(t, http.MethodGet, base+"/roles", "", admin)
	var roles struct {
		Roles []auth.Role `json:"roles"`
	}
	if err := json.Unmarshal([]byte(list), &roles); err != nil || len(roles.Roles) != 1 {
		t.Fatalf("roles %s %v", list, err)
	}
	roleID := roles.Roles[0].ID
	id := userID(t, pool, "ack-only")
	user := signIn(t, srv.URL, "ack-only", "correct horse battery")
	device := "11111111-1111-4111-8111-111111111111"
	maintenance := base + "/devices/" + device + "/maintenance"
	if status, _ := call(t, http.MethodPost, maintenance, `{"minutes":5}`, user); status != http.StatusForbidden {
		t.Fatalf("a plain viewer set maintenance: %d", status)
	}
	if status, body := call(t, http.MethodPut, base+"/users/"+id+"/custom-role", fmt.Sprintf(`{"role_id":%q}`, roleID), admin); status != http.StatusNoContent {
		t.Fatalf("assign %d %s", status, body)
	}
	if status, _ := call(t, http.MethodPost, maintenance, `{"minutes":5}`, user); status == http.StatusForbidden {
		t.Fatal("the role's own action was refused")
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/devices", `{"host":"192.0.2.9","force":true,"snmp":{"version":"2c","community":"c"}}`},
		{http.MethodDelete, "/devices/" + device, ""},
		{http.MethodPost, "/devices/" + device + "/poll", ""},
		{http.MethodPost, "/alert-rules", `{}`},
		{http.MethodPost, "/checks", `{}`},
		{http.MethodGet, "/users", ""},
		{http.MethodGet, "/roles", ""},
		{http.MethodGet, "/platform/tenants", ""},
		{http.MethodPut, "/users/" + id + "/custom-role", `{"role_id":""}`},
	} {
		if status, _ := call(t, c.method, base+c.path, c.body, user); status != http.StatusForbidden {
			t.Errorf("%s %s: %d", c.method, c.path, status)
		}
	}
	// A read-only token gets none of it.
	status, body := call(t, http.MethodPost, base+"/account/tokens", `{"name":"ro","read_only":true}`, user)
	if status != http.StatusCreated {
		t.Fatalf("token %d %s", status, body)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(body), &tok); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, maintenance, strings.NewReader(`{"minutes":5}`))
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only token kept the role's rights: %d", res.StatusCode)
	}
	// A changed role takes effect straight away, and a deleted one leaves a plain viewer.
	if status, _ := call(t, http.MethodPatch, base+"/roles/"+roleID, `{"name":"Maintenance desk","permissions":[]}`, admin); status != http.StatusNoContent {
		t.Fatalf("update %d", status)
	}
	if status, _ := call(t, http.MethodPost, maintenance, `{"minutes":5}`, user); status != http.StatusForbidden {
		t.Fatalf("still allowed after the role changed: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/roles/"+roleID, "", admin); status != http.StatusNoContent {
		t.Fatalf("delete %d", status)
	}
	if status, _ := call(t, http.MethodGet, base+"/auth/me", "", user); status != http.StatusOK {
		t.Fatalf("the user lost access altogether: %d", status)
	}
}

func TestCustomRolesCantCrossTenantsOrRemoveTheLastAdmin(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	if status, _ := call(t, http.MethodPost, base+"/roles", `{"name":"Theirs","permissions":["alerts.ack"]}`, other); status != http.StatusCreated {
		t.Fatalf("create %d", status)
	}
	_, list := call(t, http.MethodGet, base+"/roles", "", other)
	var roles struct {
		Roles []auth.Role `json:"roles"`
	}
	if err := json.Unmarshal([]byte(list), &roles); err != nil {
		t.Fatal(err)
	}
	theirs := roles.Roles[0].ID
	if status, _ := call(t, http.MethodPatch, base+"/roles/"+theirs, `{"name":"Mine","permissions":[]}`, admin); status != http.StatusNotFound {
		t.Errorf("changed another tenant's role: %d", status)
	}
	if status, _ := call(t, http.MethodDelete, base+"/roles/"+theirs, "", admin); status != http.StatusNotFound {
		t.Errorf("deleted another tenant's role: %d", status)
	}
	adminID := userID(t, pool, "admin")
	otherID := userID(t, pool, "other-admin")
	if status, _ := call(t, http.MethodPut, base+"/users/"+adminID+"/custom-role", fmt.Sprintf(`{"role_id":%q}`, theirs), admin); status != http.StatusNotFound {
		t.Errorf("assigned another tenant's role: %d", status)
	}
	if status, _ := call(t, http.MethodPut, base+"/users/"+otherID+"/custom-role", `{"role_id":""}`, admin); status != http.StatusNotFound {
		t.Errorf("changed another tenant's user: %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/roles", `{"name":"Mine","permissions":[]}`, admin); status != http.StatusCreated {
		t.Fatalf("create %d", status)
	}
	_, list = call(t, http.MethodGet, base+"/roles", "", admin)
	if err := json.Unmarshal([]byte(list), &roles); err != nil {
		t.Fatal(err)
	}
	if status, _ := call(t, http.MethodPut, base+"/users/"+adminID+"/custom-role", fmt.Sprintf(`{"role_id":%q}`, roles.Roles[0].ID), admin); status == http.StatusNoContent {
		t.Fatal("the last administrator was demoted through a custom role")
	}
}

func TestOnlyPlatformAdminsCreateTenants(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, _ := call(t, http.MethodGet, base+"/platform/tenants", "", admin); status != http.StatusForbidden {
		t.Fatalf("a tenant's administrator reached this: %d", status)
	}
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec(ctx, `DELETE FROM tenants WHERE name = 'New customer'`); err != nil {
			t.Fatal(err)
		}
	}()
	status, body := call(t, http.MethodPost, base+"/platform/tenants", `{"name":"New customer","username":"newadmin"}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("create %d %s", status, body)
	}
	var made struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal([]byte(body), &made); err != nil || made.Password == "" {
		t.Fatalf("%s %v", body, err)
	}
	if status, _ := call(t, http.MethodPost, base+"/platform/tenants", `{"name":"New customer","username":"other"}`, admin); status != http.StatusBadRequest {
		t.Fatalf("duplicate tenant %d", status)
	}
	if status, _ := call(t, http.MethodPost, base+"/platform/tenants", `{"name":"Second","username":"newadmin"}`, admin); status != http.StatusBadRequest {
		t.Fatalf("duplicate username %d", status)
	}
	_, list := call(t, http.MethodGet, base+"/platform/tenants", "", admin)
	if !strings.Contains(list, "New customer") || strings.Contains(list, "Second") {
		t.Fatalf("list %s", list)
	}
	// The new administrator can sign in, must change the password, and is confined to their tenant.
	session := signIn(t, srv.URL, "newadmin", made.Password)
	_, me := call(t, http.MethodGet, base+"/auth/me", "", session)
	if !strings.Contains(me, `"must_change_password":true`) || strings.Contains(me, `"platform_admin":true`) {
		t.Fatalf("me %s", me)
	}
	// A token can't do this, even a platform administrator's.
	token := apiToken(t, srv.URL, admin, false)
	req, _ := http.NewRequest(http.MethodGet, base+"/platform/tenants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("token: %d", res.StatusCode)
	}
}

func TestSuspendedTenantIsLockedOutAndCanBeDeleted(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	if err := auth.CreateUser(ctx, pool, "Customer", "customer-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM tenants WHERE name = 'Customer'`)
	customer := signIn(t, srv.URL, "customer-admin", "correct horse battery")
	var tenantID, adminTenant string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Customer'`).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT tenant_id::text FROM users WHERE username = 'admin'`).Scan(&adminTenant); err != nil {
		t.Fatal(err)
	}
	status, body := call(t, http.MethodPost, base+"/account/tokens", `{"name":"t"}`, customer)
	if status != http.StatusCreated {
		t.Fatalf("token %d %s", status, body)
	}
	var made struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(body), &made); err != nil || made.Token == "" {
		t.Fatalf("token %s %v", body, err)
	}
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.90","force":true,"snmp":{"version":"2c","community":"c"}}`, customer)
	if status != http.StatusCreated {
		t.Fatalf("device %d %s", status, body)
	}
	useToken := func() int {
		req, err := http.NewRequest(http.MethodGet, base+"/devices", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+made.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := useToken(); got != http.StatusOK {
		t.Fatalf("token before suspending: %d", got)
	}
	suspend := base + "/platform/tenants/" + tenantID + "/suspend"
	remove := base + "/platform/tenants/" + tenantID + "/delete"
	confirm := `{"name":"Customer"}`

	// A tenant's own administrator can't do any of this, even to itself.
	for _, u := range []string{suspend, remove} {
		if status, _ := call(t, http.MethodPost, u, confirm, customer); status != http.StatusForbidden {
			t.Errorf("%s by a tenant's administrator: %d", u, status)
		}
	}
	// A platform administrator's own tenant is refused, so nobody locks everyone out.
	own := base + "/platform/tenants/" + adminTenant
	if status, _ := call(t, http.MethodPost, own+"/suspend", "", admin); status != http.StatusBadRequest {
		t.Errorf("suspended own tenant: %d", status)
	}
	if status, _ := call(t, http.MethodPost, own+"/delete", `{"name":"Acme"}`, admin); status != http.StatusBadRequest {
		t.Errorf("deleted own tenant: %d", status)
	}
	// An active tenant can't be deleted, even with the right name.
	if status, _ := call(t, http.MethodPost, remove, confirm, admin); status != http.StatusBadRequest {
		t.Errorf("deleted while active: %d", status)
	}

	if status, body := call(t, http.MethodPost, suspend, "", admin); status != http.StatusNoContent {
		t.Fatalf("suspend %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/devices", "", customer); status != http.StatusUnauthorized {
		t.Errorf("session after suspending: %d", status)
	}
	if got := useToken(); got != http.StatusUnauthorized {
		t.Errorf("token after suspending: %d", got)
	}
	status, _ = call(t, http.MethodPost, base+"/auth/login", `{"username":"customer-admin","password":"correct horse battery"}`, nil)
	if status != http.StatusUnauthorized {
		t.Errorf("sign-in after suspending: %d", status)
	}
	var devices int
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM devices WHERE tenant_id = $1`, tenantID).Scan(&devices)
	}); err != nil || devices != 1 {
		t.Fatalf("suspending must keep data: %d %v", devices, err)
	}

	// Resuming restores access.
	if status, _ := call(t, http.MethodPost, base+"/platform/tenants/"+tenantID+"/resume", "", admin); status != http.StatusNoContent {
		t.Fatalf("resume %d", status)
	}
	if got := useToken(); got != http.StatusOK {
		t.Errorf("token after resuming: %d", got)
	}
	if status, _ := call(t, http.MethodPost, suspend, "", admin); status != http.StatusNoContent {
		t.Fatalf("suspend again %d", status)
	}

	// A wrong name deletes nothing.
	if status, _ := call(t, http.MethodPost, remove, `{"name":"customer"}`, admin); status != http.StatusBadRequest {
		t.Errorf("wrong name: %d", status)
	}
	sample := metrics.Sample{Name: "nocone_tenant_delete_probe", Labels: map[string]string{"tenant": tenantID}, Value: 1, At: time.Now().Add(-time.Minute)}
	client := metrics.New(os.Getenv("NOCONE_VM_URL"))
	if err := client.Write(ctx, []metrics.Sample{sample}); err != nil {
		t.Fatal(err)
	}
	query := `last_over_time(nocone_tenant_delete_probe{tenant="` + tenantID + `"}[10m])`
	stored := func() int {
		values, err := client.QueryVector(ctx, query, "tenant")
		if err != nil {
			t.Fatal(err)
		}
		return len(values)
	}
	for i := 0; i < 60 && stored() == 0; i++ {
		time.Sleep(500 * time.Millisecond)
	}
	if stored() == 0 {
		t.Fatal("the probe never reached the metric store")
	}
	status, body = call(t, http.MethodPost, remove, confirm, admin)
	if status != http.StatusOK || !strings.Contains(body, `"metrics_deleted":true`) {
		t.Fatalf("delete %d %s", status, body)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM tenants WHERE id = $1) + (SELECT count(*) FROM devices WHERE tenant_id = $1) + (SELECT count(*) FROM users WHERE tenant_id = $1)`, tenantID).Scan(&devices)
	}); err != nil || devices != 0 {
		t.Errorf("left behind: %d %v", devices, err)
	}
	if got := stored(); got != 0 {
		t.Errorf("metrics left behind: %d", got)
	}
	status, body = call(t, http.MethodGet, base+"/audit", "", admin)
	if status != http.StatusOK || !strings.Contains(body, "tenant.suspend") || !strings.Contains(body, "tenant.delete") {
		t.Errorf("audit %d %s", status, body)
	}
}

func TestSettingsAreForPlatformAdminsAndHoldNoSecrets(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		pool = p
		s.UseSettings(ServerSettings{Roles: []string{"api"}, Listeners: []Toggle{{Name: "SNMP traps", On: true}}})
	})
	url := srv.URL + "/api/v1/platform/settings"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusForbidden {
		t.Fatalf("a tenant's administrator reached this: %d", status)
	}
	if err := auth.SetPlatformAdmin(context.Background(), pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	status, body := call(t, http.MethodGet, url, "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"SNMP traps"`) {
		t.Fatalf("%d %s", status, body)
	}
}

func TestTenantSettingsAreSavedAndEnforced(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	url := base + "/settings"
	if status, body := call(t, http.MethodGet, url, "", admin); status != http.StatusOK || !strings.Contains(body, `"default_poll_interval_s":60`) {
		t.Fatalf("defaults %d %s", status, body)
	}
	for name, bad := range map[string]string{
		"poll too short": `{"default_poll_interval_s":1}`,
		"idle too short": `{"default_poll_interval_s":60,"idle_minutes":1}`,
		"keep too short": `{"default_poll_interval_s":60,"event_retention_days":1}`,
	} {
		if status, _ := call(t, http.MethodPut, url, bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d", name, status)
		}
	}
	// Requiring two-factor without having it would lock the administrator out.
	if status, _ := call(t, http.MethodPut, url, `{"default_poll_interval_s":60,"require_two_factor":true}`, admin); status != http.StatusBadRequest {
		t.Errorf("required two-factor without having it: %d", status)
	}
	status, body := call(t, http.MethodPut, url, `{"organization":"  Acme Networks  ","default_poll_interval_s":120,"idle_minutes":30,"event_retention_days":30}`, admin)
	if status != http.StatusOK || !strings.Contains(body, `"organization":"Acme Networks"`) {
		t.Fatalf("save %d %s", status, body)
	}

	// The default poll interval reaches a new device, unless it asks for its own.
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.95","force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated || !strings.Contains(body, `"poll_interval_s":120`) {
		t.Errorf("default interval %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base+"/devices", `{"host":"192.0.2.96","poll_interval_s":30,"force":true,"snmp":{"version":"2c","community":"c"}}`, admin)
	if status != http.StatusCreated || !strings.Contains(body, `"poll_interval_s":30`) {
		t.Errorf("its own interval %d %s", status, body)
	}
	// The organization name reaches the signed-in user.
	if status, body := call(t, http.MethodGet, base+"/auth/me", "", admin); status != http.StatusOK || !strings.Contains(body, `"organization":"Acme Networks"`) {
		t.Errorf("me %d %s", status, body)
	}

	// The idle timeout ends a session that's been quiet for longer.
	if _, err := pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() - interval '29 minutes'`); err != nil {
		t.Fatal(err)
	}
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusOK {
		t.Errorf("inside the idle timeout: %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() - interval '31 minutes'`); err != nil {
		t.Fatal(err)
	}
	if status, _ := call(t, http.MethodGet, url, "", admin); status != http.StatusUnauthorized {
		t.Errorf("past the idle timeout: %d", status)
	}
	admin = signIn(t, srv.URL, "admin", "correct horse battery")

	// Required two-factor stops a local account until it's set up, and blocks nothing in another tenant.
	if err := auth.CreateUser(ctx, pool, "Elsewhere", "settings-other", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "settings-other", "correct horse battery")
	status, _ = call(t, http.MethodPost, base+"/users", `{"username":"settings-op","role":"viewer","password":"correct horse battery"}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("user %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET must_change_password = false WHERE username = 'settings-op'`); err != nil {
		t.Fatal(err)
	}
	viewer := signIn(t, srv.URL, "settings-op", "correct horse battery")
	if status, _ := call(t, http.MethodPut, url, `{"default_poll_interval_s":60}`, viewer); status != http.StatusForbidden {
		t.Errorf("a viewer changed settings: %d", status)
	}
	if status, body := call(t, http.MethodPost, base+"/users", `{"username":"settings-new","role":"viewer","password":"temporary password 1"}`, admin); status != http.StatusCreated {
		t.Fatalf("new user: %d %s", status, body)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET require_two_factor = true WHERE name = 'Acme'`); err != nil {
		t.Fatal(err)
	}
	status, body = call(t, http.MethodGet, base+"/devices", "", viewer)
	if status != http.StatusForbidden || !strings.Contains(body, "two_factor_required") {
		t.Errorf("without two-factor: %d %s", status, body)
	}
	if status, body := call(t, http.MethodGet, base+"/auth/me", "", viewer); status != http.StatusOK || !strings.Contains(body, `"two_factor_setup_required":true`) {
		t.Errorf("me without two-factor: %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/devices", "", other); status != http.StatusOK {
		t.Errorf("another tenant was affected: %d", status)
	}
	// Someone with a temporary password replaces it first, then sets up two-factor; neither step
	// may wait on the other.
	fresh := signIn(t, srv.URL, "settings-new", "temporary password 1")
	if status, body := call(t, http.MethodPost, base+"/account/password", `{"current_password":"temporary password 1","new_password":"my own password 22"}`, fresh); status >= 300 {
		t.Fatalf("a temporary password couldn't be replaced while two-factor is required: %d %s", status, body)
	}
	fresh = signIn(t, srv.URL, "settings-new", "my own password 22")
	if status, body := call(t, http.MethodGet, base+"/devices", "", fresh); status != http.StatusForbidden || !strings.Contains(body, "two_factor_required") {
		t.Errorf("after replacing it, two-factor comes next: %d %s", status, body)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET totp_secret = 'x'::bytea WHERE username = 'settings-op'`); err != nil {
		t.Fatal(err)
	}
	if status, _ := call(t, http.MethodGet, base+"/devices", "", viewer); status != http.StatusOK {
		t.Errorf("with two-factor: %d", status)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET require_two_factor = false, idle_minutes = NULL, default_poll_interval_s = 60, organization = '', event_retention_days = NULL WHERE name = 'Acme'`); err != nil {
		t.Fatal(err)
	}
}

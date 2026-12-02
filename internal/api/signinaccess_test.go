package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/jackc/pgx/v5"
)

// One sign-in method reaches every tenant, and the rules decide which with what access.
func TestSignInRulesGiveAccessToTenants(t *testing.T) {
	rig := startSAML(t, nil)
	ctx := context.Background()
	pool, err := db.Connect(ctx, os.Getenv("NOCONE_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	admin := signIn(t, rig.srv.URL, "admin", "correct horse battery")
	base := rig.srv.URL + "/api/v1"
	send := func(method, path, body string, want int) string {
		t.Helper()
		status, text := call(t, method, base+path, body, admin)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, text)
		}
		return text
	}
	// Only an installation administrator may.
	if status, _ := call(t, http.MethodGet, base+"/platform/signin-access", "", admin); status != 403 {
		t.Fatalf("tenant administrator read the rules: %d", status)
	}
	setup(t, pool, `UPDATE users SET platform_admin = true WHERE username = 'admin'`)
	one := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&v) }); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}
	setup(t, pool, `DELETE FROM tenants WHERE name IN ('North', 'South')`)
	t.Cleanup(func() { setup(t, pool, `DELETE FROM tenants WHERE name IN ('North', 'South')`) })
	acme := one(`SELECT id::text FROM tenants WHERE name = 'Acme'`)
	north := one(`INSERT INTO tenants (name) VALUES ('North') RETURNING id::text`)
	south := one(`INSERT INTO tenants (name) VALUES ('South') RETURNING id::text`)
	group := one(`INSERT INTO device_groups (tenant_id, name) VALUES ($1, 'Branches') RETURNING id::text`, south)
	role := one(`INSERT INTO roles (tenant_id, name, permissions) VALUES ($1, 'Config', '{}') RETURNING id::text`, south)
	add := func(body string, want int) string {
		t.Helper()
		return send(http.MethodPost, "/platform/signin-access", body, want)
	}

	add(fmt.Sprintf(`{"match":"person","value":"","tenant_id":%q,"role":"viewer"}`, north), 400)
	add(fmt.Sprintf(`{"match":"everyone","tenant_id":%q,"role":"admin"}`, north), 400)
	add(fmt.Sprintf(`{"match":"person","value":"carol","tenant_id":%q,"role":"viewer","scoped":true,"group_ids":[%q]}`, north, group), 400) // another tenant's group
	add(fmt.Sprintf(`{"match":"person","value":"carol","tenant_id":%q,"role":"viewer","custom_role_id":%q}`, north, role), 400)             // another tenant's role
	add(fmt.Sprintf(`{"match":"person","value":"carol","tenant_id":%q,"role":"operator"}`, north), 204)
	add(fmt.Sprintf(`{"match":"person","value":"Carol","tenant_id":%q,"role":"viewer"}`, north), 400) // already has one

	login := func() *http.Cookie {
		t.Helper()
		response, cookie := rig.signInAt(t, "carol")
		s, location := rig.deliver(t, response, cookie)
		if s == nil {
			t.Fatalf("refused: %s", location)
		}
		return s
	}
	me := func(s *http.Cookie) (u auth.User) {
		t.Helper()
		res := get(t, base+"/auth/me", s)
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	if u := me(login()); u.TenantID != north || u.Role != "operator" {
		t.Fatalf("first sign-in: %+v", u)
	}
	// A second tenant, limited to a device group.
	add(fmt.Sprintf(`{"match":"group","value":"noc-team","label":"NOC","tenant_id":%q,"role":"viewer","custom_role_id":%q,"scoped":true,"group_ids":[%q]}`, south, role, group), 204)
	if u := me(login()); u.TenantID != north {
		t.Fatalf("%+v", u)
	}
	putUser := func(groups string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPut, rig.idp.URL+"/users/carol", strings.NewReader(`{"name":"carol","password":"idp-secret","email":"carol@example.com","groups":`+groups+`}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	fresh := func(groups string) {
		putUser(groups)
		rig.jar.Jar.SetCookies(mustURL(t, rig.idp.URL), []*http.Cookie{{Name: "session", MaxAge: -1, Path: "/"}})
	}
	fresh(`["Noc-Team"]`)
	s := login()
	if status, text := call(t, http.MethodPost, base+"/auth/tenant", fmt.Sprintf(`{"tenant_id":%q}`, south), s); status != 204 {
		t.Fatalf("switch: %d %s", status, text)
	}
	if u := me(s); u.TenantID != south || u.Role != "viewer" || !u.Scoped || len(u.Groups) != 1 || u.Groups[0] != group {
		t.Fatalf("in South: %+v", u)
	}
	if status, _ := call(t, http.MethodPost, base+"/auth/tenant", fmt.Sprintf(`{"tenant_id":%q}`, acme), s); status != 403 {
		t.Fatalf("entered a tenant no rule gives: %d", status)
	}
	// Out of the group at the provider, and out of the tenant here.
	fresh(`[]`)
	s2 := login()
	if u := me(s); u.TenantID != north {
		t.Fatalf("still in South: %+v", u)
	}
	// What a person gave by hand stays.
	send(http.MethodPost, "/platform/tenant-access", fmt.Sprintf(`{"username":"carol","tenant_id":%q,"role":"viewer"}`, acme), 204)
	s2 = login()
	if status, _ := call(t, http.MethodPost, base+"/auth/tenant", fmt.Sprintf(`{"tenant_id":%q}`, acme), s2); status != 204 {
		t.Fatalf("lost access given by hand: %d", status)
	}
	// Removing the rule signs them out and takes the role, at once.
	var list struct {
		Rules []auth.SignInRule `json:"rules"`
	}
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/platform/signin-access", "", 200)), &list); err != nil || len(list.Rules) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	for _, r := range list.Rules {
		if r.Match == "person" {
			if r.People != 1 {
				t.Fatalf("people: %+v", r)
			}
			send(http.MethodDelete, "/platform/signin-access/"+r.ID, "", 204)
		}
	}
	if res := get(t, base+"/auth/me", s2); res.StatusCode != 401 {
		t.Fatalf("still signed in: %d", res.StatusCode)
	}
	if got := one(`SELECT role || scoped::text FROM users WHERE username = 'carol'`); got != "viewertrue" {
		t.Fatalf("kept %s", got)
	}
	// Nothing matches now, so the default applies: Acme, viewer, not limited.
	if u := me(login()); u.TenantID != acme || u.Role != "viewer" || u.Scoped {
		t.Fatalf("default: %+v", u)
	}
}

func mustURL(t *testing.T, text string) *url.URL {
	t.Helper()
	u, err := url.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func setup(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if err := db.AsSystem(context.Background(), pool, func(tx pgx.Tx) error { _, err := tx.Exec(context.Background(), sql); return err }); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

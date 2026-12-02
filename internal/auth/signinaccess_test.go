package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMatchRules(t *testing.T) {
	now := time.Now()
	rules := []SignInRule{
		{ID: "1", Match: "everyone", TenantID: "a", Role: "viewer", CreatedAt: now},
		{ID: "2", Match: "group", Value: "G-1", TenantID: "a", Role: "operator", Scoped: true, CreatedAt: now},
		{ID: "3", Match: "group", Value: "g-2", TenantID: "a", Role: "operator", CreatedAt: now},
		{ID: "4", Match: "person", Value: "ana@x.com", TenantID: "b", Role: "viewer", CreatedAt: now},
		{ID: "5", Match: "group", Value: "g-2", TenantID: "b", Role: "admin", CreatedAt: now},
	}
	for _, c := range []struct {
		name string
		who  signInPerson
		want []string
	}{
		{"nobody special", signInPerson{Username: "z@x.com"}, []string{"1"}},
		{"group, any case", signInPerson{Username: "z@x.com", Groups: []string{"g-1"}}, []string{"2"}},
		{"wider access wins in a tenant", signInPerson{Groups: []string{"g-1", "G-2"}}, []string{"5", "3"}},
		{"a person's rule beats a group's, and comes first", signInPerson{Username: "Ana@X.com", Groups: []string{"g-2"}}, []string{"4", "3"}},
		{"a look-alike letter isn't the person", signInPerson{Username: "ana@x.Kom"}, []string{"1"}},
	} {
		got, err := matchRules(rules, c.who)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range got {
			ids = append(ids, r.ID)
		}
		if len(ids) != len(c.want) {
			t.Errorf("%s: %v", c.name, ids)
			continue
		}
		for i := range ids {
			if ids[i] != c.want[i] {
				t.Errorf("%s: %v", c.name, ids)
			}
		}
	}
	if _, err := matchRules(rules, signInPerson{GroupsMissing: true}); !errors.Is(err, errGroupsMissing) {
		t.Errorf("groups left out: %v", err)
	}
}

// Someone no rule matches is refused, and loses what rules gave. Access set by hand isn't touched.
func TestUnmatchedPeopleAreRefused(t *testing.T) {
	svc, _ := directorySetup(t)
	ctx := context.Background()
	if _, err := svc.pool.Exec(ctx, `DELETE FROM signin_access_rules`); err != nil {
		t.Fatal(err)
	}
	var acme, rule string
	if err := svc.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = 'Acme'`).Scan(&acme); err != nil {
		t.Fatal(err)
	}
	if err := svc.pool.QueryRow(ctx, `INSERT INTO signin_access_rules (match, value, tenant_id, role) VALUES ('group', 'g', $1, 'admin') RETURNING id::text`, acme).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	p := externalProfile{Tenant: "Acme", Subject: "saml|idp|dora", Username: "dora", Role: LDAPRoleNone, Source: "saml"}
	access, err := svc.accessFor(ctx, signInPerson{Username: "dora", Groups: []string{"g"}}, p)
	if err != nil || len(access) != 1 || access[0].Role != "admin" {
		t.Fatalf("%+v %v", access, err)
	}
	p.Role = access[0].Role
	user, err := svc.provisionExternal(ctx, p, client)
	if err != nil {
		t.Fatal(err)
	}
	if user, err = svc.syncAccess(ctx, user, access, client); err != nil || user.Role != "admin" {
		t.Fatalf("%+v %v", user, err)
	}
	token, err := svc.startSession(ctx, user, client, "saml")
	if err != nil {
		t.Fatal(err)
	}
	p.Role = LDAPRoleNone
	if access, err = svc.accessFor(ctx, signInPerson{Username: "dora"}, p); err != nil || len(access) != 0 {
		t.Fatalf("%+v %v", access, err)
	}
	if err := svc.withdrawAccess(ctx, p, client); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("still signed in: %v", err)
	}
	// Signing in again with the group gives it back.
	if access, err = svc.accessFor(ctx, signInPerson{Username: "dora", Groups: []string{"g"}}, p); err != nil {
		t.Fatal(err)
	}
	if user, err = svc.syncAccess(ctx, user, access, client); err != nil || user.Role != "admin" {
		t.Fatalf("%+v %v", user, err)
	}
	// An installation administrator's own account isn't changed by rules.
	if _, err := svc.pool.Exec(ctx, `UPDATE users SET platform_admin = true WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.withdrawAccess(ctx, p, client); err != nil {
		t.Fatal(err)
	}
	var role string
	if err := svc.pool.QueryRow(ctx, `SELECT role FROM users WHERE id = $1`, user.ID).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("%s %v", role, err)
	}
	_, _ = svc.pool.Exec(ctx, `DELETE FROM signin_access_rules`)
}

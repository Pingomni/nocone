package auth

import (
	"context"
	"errors"
	"testing"
)

// A tenant administrator can't reset the password of someone who also works in another tenant,
// which would hand them that other tenant's access.
func TestTenantAdminCantTakeOverAGrantee(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AdminCreateUser(ctx, admin, "visitor", "", "viewer", goodPassword, ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateUser(ctx, pool, "Beta", "beta-admin", "", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	var visitorID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE username = 'visitor'`).Scan(&visitorID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_tenant_access (user_id, tenant_id, role)
		SELECT $1::uuid, id, 'admin' FROM tenants WHERE name = 'Beta'`, visitorID); err != nil {
		t.Fatal(err)
	}
	var form FormError
	if err := svc.ResetPassword(ctx, admin, visitorID, newPassword, ""); !errors.As(err, &form) {
		t.Fatalf("reset a grantee's password: %v", err)
	}
	if err := svc.ResetTwoFactor(ctx, admin, visitorID, ""); !errors.As(err, &form) {
		t.Fatalf("reset a grantee's 2FA: %v", err)
	}
}

// When a tenant requires two-factor sign-in, a password account without it can't get round that
// with an API token.
func TestTokensFollowRequiredTwoFactor(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE tenants SET require_two_factor = false`); err != nil {
		t.Fatal(err)
	}
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	token, err := svc.CreateToken(ctx, admin, "CI", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET require_two_factor = true WHERE name = 'Acme'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `UPDATE tenants SET require_two_factor = false`) })
	if _, err := svc.AuthenticateToken(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token worked although two-factor sign-in is required: %v", err)
	}
}

// Directory (LDAP) accounts sign in with a password, so a tenant's two-factor requirement covers
// them as it does local accounts.
func TestDirectoryAccountsMustUseTwoFactorWhenRequired(t *testing.T) {
	svc, _ := directorySetup(t)
	ctx := context.Background()
	if _, err := svc.pool.Exec(ctx, `UPDATE tenants SET require_two_factor = true WHERE name = 'Acme'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = svc.pool.Exec(ctx, `UPDATE tenants SET require_two_factor = false`) })
	_, token, err := svc.Login(ctx, "alice", "alice-secret", client)
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if !user.TwoFactorRequired {
		t.Fatal("a directory account was let off the tenant's two-factor requirement")
	}
}

// A provider's name that only matches an account after folding (case, Unicode, dropped
// characters) may belong to someone else, so it doesn't link to that account.
func TestFoldedSSONamesDontLink(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	if err := CreateUser(ctx, pool, "Acme", "bob", "", "viewer", goodPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET scim_managed = true WHERE username = 'bob'`); err != nil {
		t.Fatal(err)
	}
	for _, folded := range []string{"BOB", "Bob", "b!ob"} {
		p := externalProfile{Tenant: "Acme", Subject: "sub-" + folded, Username: folded, Role: "viewer", Source: "oidc"}
		if _, err := svc.provisionExternal(ctx, p, client); !errors.Is(err, ErrSSOConflict) {
			t.Errorf("%q linked to bob: %v", folded, err)
		}
	}
	user, err := svc.provisionExternal(ctx, externalProfile{Tenant: "Acme", Subject: "sub-exact", Username: "bob", Role: "viewer", Source: "oidc"}, client)
	if err != nil || user.Username != "bob" {
		t.Fatalf("exact name: %+v %v", user, err)
	}
}

package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestOperatorsDontHaveAdministratorPermissions(t *testing.T) {
	operator := User{Role: "operator"}
	if !operator.Can(PermDevicesManage) || operator.Can(PermNotifications) || operator.Can(PermAuditView) {
		t.Fatal("an operator has the everyday permissions and none of the administrator's")
	}
	granted := User{Role: "viewer", Permissions: []string{PermAuditView}}
	if !granted.Can(PermAuditView) || granted.Can(PermNotifications) || granted.Can(PermDevicesManage) {
		t.Fatal("a custom role grants exactly what it lists")
	}
	if !(User{Role: "admin"}).Can(PermNotifications) {
		t.Fatal("an administrator can do everything")
	}
	// Every permission is described, ordered and known as one tier or the other.
	if len(PermissionOrder) != len(Permissions) {
		t.Fatalf("%d ordered, %d described", len(PermissionOrder), len(Permissions))
	}
	for p := range AdminPermissions {
		if _, ok := Permissions[p]; !ok {
			t.Errorf("%s isn't described", p)
		}
	}
}

func TestLimitedTokens(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	var form FormError
	for name, bad := range map[string]TokenOptions{
		"nothing chosen":     {Name: "x", Limited: true},
		"unknown permission": {Name: "x", Limited: true, Permissions: []string{"everything"}},
		"not a network":      {Name: "x", Networks: []string{"office"}},
	} {
		if _, err := svc.CreateScopedToken(ctx, admin, bad, ""); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}
	token, err := svc.CreateScopedToken(ctx, admin, TokenOptions{Name: "Acks", Limited: true, Permissions: []string{PermAlertsAck, PermAuditView}, Networks: []string{"203.0.113.7/24", "2001:db8::1"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.AuthenticateTokenFrom(ctx, token, "203.0.113.99")
	if err != nil {
		t.Fatal(err)
	}
	// An administrator's limited token is no administrator: only what it lists.
	if got.Role != "viewer" || !got.Can(PermAlertsAck) || !got.Can(PermAuditView) || got.Can(PermDevicesManage) || got.Can(PermNotifications) {
		t.Fatalf("limited token acts as %+v", got)
	}
	for _, from := range []string{"198.51.100.1", "", "nonsense", "2001:db8::2"} {
		if _, err := svc.AuthenticateTokenFrom(ctx, token, from); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("used from %q: %v", from, err)
		}
	}
	if _, err := svc.AuthenticateTokenFrom(ctx, token, "2001:db8::1"); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListTokens(ctx, admin)
	if err != nil || len(list) != 1 || !list[0].Limited || !slices.Equal(list[0].Networks, []string{"203.0.113.0/24", "2001:db8::1/128"}) || list[0].LastUsedIP != "2001:db8::1" {
		t.Fatalf("listed %+v %v", list, err)
	}

	// The token never does more than its owner can now: demoted, it loses what an operator lacks.
	if err := CreateUser(ctx, pool, "Acme", "second", "", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET role = 'operator' WHERE id = $1`, admin.ID); err != nil {
		t.Fatal(err)
	}
	got, err = svc.AuthenticateTokenFrom(ctx, token, "203.0.113.1")
	if err != nil || !got.Can(PermAlertsAck) || got.Can(PermAuditView) {
		t.Fatalf("after demotion %+v %v", got, err)
	}
	// And nobody gives a token what they can't do themselves.
	operator, err := svc.AuthenticateTokenFrom(ctx, token, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	operator.Role = "operator"
	if _, err := svc.CreateScopedToken(ctx, operator, TokenOptions{Name: "Reach", Limited: true, Permissions: []string{PermNotifications}}, ""); !errors.As(err, &form) {
		t.Fatalf("an operator gave a token an administrator's permission: %v", err)
	}
	// A plain token still works from anywhere, as before.
	plain, err := svc.CreateToken(ctx, operator, "Plain", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.AuthenticateToken(ctx, plain); err != nil || got.Role != "operator" {
		t.Fatalf("plain token %+v %v", got, err)
	}
}

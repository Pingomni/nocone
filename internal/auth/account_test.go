package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

const newPassword = "a brand new passphrase"

func enableTwoFactor(t *testing.T, svc *Service, user User, token string) ([]byte, []string) {
	t.Helper()
	ctx := context.Background()
	setup, err := svc.BeginTwoFactor(ctx, user, goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if setup.QRPNG == "" || setup.Key == "" {
		t.Fatalf("incomplete setup: %+v", setup)
	}
	key, err := totpEncoding.DecodeString(setup.Key)
	if err != nil {
		t.Fatal(err)
	}
	// One step back, so the code a test signs in with next is newer than the one used here.
	code := totpCode(key, time.Now().Unix()/totpPeriod-1)
	codes, err := svc.EnableTwoFactor(ctx, user, token, code, client)
	if err != nil {
		t.Fatal(err)
	}
	return key, codes
}

func TestTwoFactorSignIn(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	user, token, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	key, codes := enableTwoFactor(t, svc, user, token)
	if len(codes) != 10 {
		t.Fatalf("got %d recovery codes", len(codes))
	}

	_, _, err = svc.Login(ctx, "admin", "wrong password here", client)
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	ticket := func() string {
		t.Helper()
		_, tok, err := svc.Login(ctx, "admin", goodPassword, client)
		var required *TwoFactorRequired
		if !errors.As(err, &required) || tok != "" {
			t.Fatalf("expected a two-factor step and no session: %q %v", tok, err)
		}
		return required.Ticket
	}
	first := ticket()
	if _, err := svc.Authenticate(ctx, first); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a ticket worked as a session: %v", err)
	}
	if _, _, err := svc.VerifySecondFactor(ctx, first, "000000", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong code: %v", err)
	}
	good := totpCode(key, time.Now().Unix()/totpPeriod)
	_, session, err := svc.VerifySecondFactor(ctx, first, good, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySecondFactor(ctx, first, good, client); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("ticket reused: %v", err)
	}
	if _, _, err := svc.VerifySecondFactor(ctx, ticket(), good, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("code replayed: %v", err)
	}

	second := ticket()
	if _, _, err := svc.VerifySecondFactor(ctx, second, codes[0], client); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if _, _, err := svc.VerifySecondFactor(ctx, ticket(), codes[0], client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("recovery code reused: %v", err)
	}
}

func TestTwoFactorTicketEndsAfterTooManyWrongCodes(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	user, token, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	enableTwoFactor(t, svc, user, token)
	_, _, err = svc.Login(ctx, "admin", goodPassword, client)
	var required *TwoFactorRequired
	if !errors.As(err, &required) {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE two_factor_tickets SET attempts = $1`, maxTicketTries-1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySecondFactor(ctx, required.Ticket, "000000", client); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("got %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	user, keep, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	var form FormError
	if err := svc.ChangePassword(ctx, user, keep, "wrong password here", newPassword, client); !errors.As(err, &form) {
		t.Fatalf("wrong current password: %v", err)
	}
	if err := svc.ChangePassword(ctx, user, keep, goodPassword, "short", client); !errors.As(err, &form) {
		t.Fatalf("short password: %v", err)
	}
	if err := svc.ChangePassword(ctx, user, keep, goodPassword, newPassword, client); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, keep); err != nil {
		t.Fatalf("current session ended: %v", err)
	}
	if _, err := svc.Authenticate(ctx, other); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("other session kept: %v", err)
	}
	if _, _, err := svc.Login(ctx, "admin", newPassword, Client{IP: "192.0.2.77"}); err != nil {
		t.Fatalf("new password rejected: %v", err)
	}
}

func TestAdminUserManagementGuards(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	var form FormError
	if err := svc.UpdateUser(ctx, admin, admin.ID, "", "viewer", false, ""); !errors.As(err, &form) {
		t.Fatalf("demoted the last admin: %v", err)
	}
	if err := svc.UpdateUser(ctx, admin, admin.ID, "", "admin", true, ""); !errors.As(err, &form) {
		t.Fatalf("disabled the last admin: %v", err)
	}
	if err := svc.AdminCreateUser(ctx, admin, "Ops", "Ops", "operator", goodPassword, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.AdminCreateUser(ctx, admin, "ops", "", "operator", goodPassword, ""); !errors.As(err, &form) {
		t.Fatalf("duplicate username: %v", err)
	}
	ops, session, err := svc.Login(ctx, "ops", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if !ops.MustChangePassword {
		t.Fatal("new account should have to change its password")
	}
	if err := svc.UpdateUser(ctx, admin, ops.ID, "Ops", "operator", true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, session); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled user kept a session: %v", err)
	}

	// Another tenant's admin can't touch this tenant's users.
	if err := CreateUser(ctx, pool, "Beta", "beta-admin", "", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	beta, _, err := svc.Login(ctx, "beta-admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateUser(ctx, beta, ops.ID, "x", "admin", false, ""); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("cross-tenant update: %v", err)
	}
	if err := svc.ResetPassword(ctx, beta, ops.ID, newPassword, ""); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("cross-tenant reset: %v", err)
	}
	if err := svc.ResetTwoFactor(ctx, beta, ops.ID, ""); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("cross-tenant 2FA reset: %v", err)
	}
	users, err := svc.ListUsers(ctx, beta.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Username != "beta-admin" {
		t.Fatalf("listed another tenant's users: %+v", users)
	}
}

func TestListAuditPagesAndScopes(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	user, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Login(ctx, "admin", goodPassword, client); err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListAudit(ctx, user.TenantID, 0, 1)
	if err != nil || len(page) != 1 || page[0].Action != "auth.login" {
		t.Fatalf("first page %+v %v", page, err)
	}
	next, err := svc.ListAudit(ctx, user.TenantID, page[0].ID, 1)
	if err != nil || len(next) != 1 || next[0].ID >= page[0].ID {
		t.Fatalf("next page %+v %v", next, err)
	}
}

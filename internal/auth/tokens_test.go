package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAPITokenLifecycle(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	token, err := svc.CreateToken(ctx, admin, "CI", true, 0, "")
	if err != nil || !strings.HasPrefix(token, TokenPrefix) {
		t.Fatalf("%q %v", token, err)
	}
	got, err := svc.AuthenticateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != admin.ID || got.Role != "viewer" || !got.ViaToken {
		t.Fatalf("a read-only token should act as a viewer: %+v", got)
	}
	writer, err := svc.CreateToken(ctx, admin, "Automation", false, 30, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.AuthenticateToken(ctx, writer); err != nil || got.Role != "admin" {
		t.Fatalf("write token %+v %v", got, err)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_tokens WHERE token_hash = $1::bytea`, []byte(token)).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("raw token stored: %d %v", stored, err)
	}
	for _, bad := range []string{"", "noc_wrong", "not-a-token", strings.TrimPrefix(token, TokenPrefix)} {
		if _, err := svc.AuthenticateToken(ctx, bad); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("%q accepted: %v", bad, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE api_tokens SET expires_at = now() - interval '1 minute' WHERE name = 'Automation'`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateToken(ctx, writer); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired token accepted: %v", err)
	}
	list, err := svc.ListTokens(ctx, admin)
	if err != nil || len(list) != 2 {
		t.Fatalf("list %+v %v", list, err)
	}
	if err := svc.RevokeToken(ctx, admin, list[1].ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateToken(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("revoked token accepted: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = now()`); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledUsersTokensStopWorking(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	admin, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	token, err := svc.CreateToken(ctx, admin, "CI", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateToken(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled user's token worked: %v", err)
	}
}

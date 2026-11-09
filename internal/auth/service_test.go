package auth

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

const goodPassword = "correct horse battery"

func testService(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("NOCONE_TEST_DATABASE_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	ctx := context.Background()
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// audit_log is append-only, so it stays; tests never assert on its total size.
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users CASCADE`); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(pool, box, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateUser(ctx, pool, "Acme", "Admin", "The Admin", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	return svc, pool
}

var client = Client{IP: "192.0.2.10", UserAgent: "test"}

func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword(goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := VerifyPassword(hash, goodPassword); err != nil || !ok {
		t.Fatalf("right password rejected: ok=%v err=%v", ok, err)
	}
	if ok, err := VerifyPassword(hash, "wrong password here"); err != nil || ok {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
	if _, err := VerifyPassword("$argon2id$bad", goodPassword); err == nil {
		t.Fatal("malformed hash accepted")
	}
}

func TestLoginAndSessionLifecycle(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	user, token, err := svc.Login(ctx, " ADMIN ", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "admin" || user.Role != "admin" {
		t.Fatalf("unexpected user %+v", user)
	}
	got, err := svc.Authenticate(ctx, token)
	if err != nil || got.ID != user.ID {
		t.Fatalf("authenticate: %+v %v", got, err)
	}
	if err := svc.Logout(ctx, token, user, client); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("session survived logout: %v", err)
	}
}

func TestFailedLoginsDontRevealAccounts(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	if _, _, err := svc.Login(ctx, "admin", "wrong password here", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, _, err := svc.Login(ctx, "nobody", goodPassword, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestDisabledUserCannotSignInOrKeepSession(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	_, token, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled user kept session: %v", err)
	}
	if _, _, err := svc.Login(ctx, "admin", goodPassword, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled user signed in: %v", err)
	}
}

func TestLockoutAfterRepeatedFailures(t *testing.T) {
	svc, _ := testService(t)
	ctx := context.Background()
	for i := range maxFailsPerPair {
		if _, _, err := svc.Login(ctx, "admin", "wrong password here", client); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var locked *LockedError
	if _, _, err := svc.Login(ctx, "admin", goodPassword, client); !errors.As(err, &locked) {
		t.Fatalf("right password during lockout: %v", err)
	}
	if locked.RetryAfter <= 0 || locked.RetryAfter > lockWindow {
		t.Fatalf("retry after %v", locked.RetryAfter)
	}
	other := Client{IP: "192.0.2.99"}
	if _, _, err := svc.Login(ctx, "admin", goodPassword, other); err != nil {
		t.Fatalf("another address should still work below the per-user limit: %v", err)
	}
}

func TestExpiredSessionsAreRejected(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	_, token, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("idle session accepted: %v", err)
	}
	if err := svc.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("cleanup left %d sessions: %v", n, err)
	}
}

func TestSessionTokenIsNotStoredInClear(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	_, token, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE token_hash = $1::bytea`, []byte(token)).Scan(&n); err != nil || n != 0 {
		t.Fatalf("raw token stored: n=%d err=%v", n, err)
	}
}

func TestAuditLogTenantIsolationAndImmutability(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	if err := CreateUser(ctx, pool, "Beta", "beta-admin", "", "admin", goodPassword); err != nil {
		t.Fatal(err)
	}
	acme, _, err := svc.Login(ctx, "admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	beta, _, err := svc.Login(ctx, "beta-admin", goodPassword, client)
	if err != nil {
		t.Fatal(err)
	}
	count := func(tenant string) (n int) {
		t.Helper()
		err := db.InTenant(ctx, pool, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE target = 'beta-admin'`).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(beta.TenantID); n == 0 {
		t.Fatal("tenant can't read its own audit records")
	}
	if n := count(acme.TenantID); n != 0 {
		t.Fatalf("tenant read %d audit records of another tenant", n)
	}
	if n := count(""); n != 0 {
		t.Fatalf("no tenant read %d audit records", n)
	}
	// No policy allows DELETE, so row-level security makes it remove nothing rather than fail.
	before := count(beta.TenantID)
	err = db.InTenant(ctx, pool, beta.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE target = 'beta-admin'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := count(beta.TenantID); after != before {
		t.Fatalf("audit records deleted: %d before, %d after", before, after)
	}
	// Nor does any policy let a tenant update rows (detaching them from a deleted tenant runs as
	// the system), so an edit changes nothing, and the trigger would refuse it anyway.
	_ = db.InTenant(ctx, pool, beta.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_log SET action = 'forged' WHERE target = 'beta-admin'`)
		return err
	})
	var forged int
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'forged'`).Scan(&forged)
	}); err != nil {
		t.Fatal(err)
	}
	if forged != 0 {
		t.Fatal("audit record was edited")
	}
	err = db.InTenant(ctx, pool, beta.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_log SET tenant_id = NULL WHERE target = 'beta-admin'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := count(beta.TenantID); after != before {
		t.Fatalf("a tenant detached its audit records: %d before, %d after", before, after)
	}
}

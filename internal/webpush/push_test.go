package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

type browser struct {
	key  *ecdh.PrivateKey
	auth []byte
	sub  Subscription
}

func newBrowser(t *testing.T, endpoint string) browser {
	t.Helper()
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	b := browser{key: key, auth: make([]byte, 16)}
	_, _ = rand.Read(b.auth)
	b.sub.Endpoint = endpoint
	b.sub.Keys.P256dh = b64.EncodeToString(key.PublicKey().Bytes())
	b.sub.Keys.Auth = b64.EncodeToString(b.auth)
	b.sub.Label = "Chrome on Linux"
	return b
}

func TestNotificationsReachOnlyThePeopleWhoMaySeeTheDevice(t *testing.T) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users CASCADE`); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New(make([]byte, 32))
	authSvc, err := auth.NewService(pool, box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	login := func(tenant, name, role string) auth.User {
		if err := auth.CreateUser(ctx, pool, tenant, name, "", role, "correct horse battery"); err != nil {
			t.Fatal(err)
		}
		user, _, err := authSvc.Login(ctx, name, "correct horse battery", auth.Client{IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		return user
	}
	admin := login("Acme", "push-admin", "admin")
	other := login("Other", "push-other", "admin")

	// The push service: it sees who signed the request and an unreadable body.
	var mu sync.Mutex
	got := map[string][]byte{}
	headers := map[string]http.Header{}
	gone := map[string]bool{}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if gone[r.URL.Path] {
			w.WriteHeader(http.StatusGone)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got[r.URL.Path], headers[r.URL.Path] = body, r.Header.Clone()
		w.WriteHeader(http.StatusCreated)
	}))
	defer service.Close()

	s := New(pool, box)
	// The real list of push services refuses anything else, such as this test's own server.
	if err := s.Subscribe(ctx, admin.TenantID, admin.ID, "https://noc.example.net", newBrowser(t, service.URL+"/a").sub); err == nil {
		t.Fatal("an address that isn't a browser maker's push service was accepted")
	}
	s.allow = func(endpoint string) bool { return strings.HasPrefix(endpoint, service.URL) }
	s.http = service.Client()

	desk, phone := newBrowser(t, service.URL+"/desk"), newBrowser(t, service.URL+"/phone")
	for _, b := range []browser{desk, phone} {
		if err := s.Subscribe(ctx, admin.TenantID, admin.ID, "https://noc.example.net", b.sub); err != nil {
			t.Fatal(err)
		}
	}
	// Subscribing the same browser again changes nothing, and a broken subscription is refused.
	if err := s.Subscribe(ctx, admin.TenantID, admin.ID, "https://noc.example.net", desk.sub); err != nil {
		t.Fatal(err)
	}
	bad := desk.sub
	bad.Keys.Auth = "short"
	var invalid Invalid
	if err := s.Subscribe(ctx, admin.TenantID, admin.ID, "https://noc.example.net", bad); !errors.As(err, &invalid) {
		t.Fatalf("a broken subscription: %v", err)
	}
	devices, err := s.Devices(ctx, admin.TenantID, admin.ID)
	if err != nil || len(devices) != 2 || devices[0].Label != "Chrome on Linux" {
		t.Fatalf("devices = %+v, %v", devices, err)
	}

	// Another organization's alert reaches none of them.
	if err := s.SendToTenant(ctx, other.TenantID, "", Notification{Title: "x"}); !errors.Is(err, ErrNobody) {
		t.Fatalf("another tenant: %v", err)
	}

	if err := s.SendToTenant(ctx, admin.TenantID, "", Notification{Title: "core-1", Body: "Critical: core-1 is down", Path: "/alerts", Tag: "alert-1", Urgent: true}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	body, header := got["/desk"], headers["/desk"]
	_, phoneGot := got["/phone"]
	mu.Unlock()
	if !phoneGot || body == nil {
		t.Fatal("not every browser was sent to")
	}
	if header.Get("Content-Encoding") != "aes128gcm" || header.Get("Urgency") != "high" || header.Get("Ttl") == "" || !strings.HasPrefix(header.Get("Authorization"), "vapid t=") {
		t.Fatalf("headers = %v", header)
	}
	if strings.Contains(string(body), "core-1") {
		t.Fatal("the push service can read the alert")
	}
	var n Notification
	if err := json.Unmarshal(open(t, body, desk.key, desk.auth), &n); err != nil || n.Title != "core-1" || n.Body != "Critical: core-1 is down" || n.Path != "/alerts" || n.Tag != "alert-1" {
		t.Fatalf("the browser read %+v, %v", n, err)
	}

	// A browser that was uninstalled is forgotten; the other still gets its notification.
	mu.Lock()
	gone["/phone"] = true
	mu.Unlock()
	if err := s.SendToUser(ctx, admin.TenantID, admin.ID, Notification{Title: "test"}); err != nil {
		t.Fatal(err)
	}
	if devices, _ := s.Devices(ctx, admin.TenantID, admin.ID); len(devices) != 1 || devices[0].LastSentAt == nil {
		t.Fatalf("after one went away: %+v", devices)
	}

	// Someone limited to certain devices hears only about those.
	limited := login("Acme", "push-limited", "viewer")
	var deviceID string
	if err := db.InTenant(ctx, pool, admin.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO devices (id, tenant_id, host, snmp_version, snmp_secret) VALUES (gen_random_uuid(), $1, '192.0.2.50', 'none', '') RETURNING id::text`, admin.TenantID).Scan(&deviceID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE users SET scoped = true WHERE id = $1`, limited.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tablet := newBrowser(t, service.URL+"/tablet")
	if err := s.Subscribe(ctx, admin.TenantID, limited.ID, "https://noc.example.net", tablet.sub); err != nil {
		t.Fatal(err)
	}
	sent := func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := got["/tablet"]
		delete(got, "/tablet")
		return ok
	}
	if err := s.SendToTenant(ctx, admin.TenantID, deviceID, Notification{Title: "a"}); err != nil || sent() {
		t.Fatalf("a device they can't see: sent=%v err=%v", sent(), err)
	}
	if err := db.InTenant(ctx, pool, admin.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO user_device_access (user_id, device_id) VALUES ($1, $2)`, limited.ID, deviceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SendToTenant(ctx, admin.TenantID, deviceID, Notification{Title: "a"}); err != nil || !sent() {
		t.Fatalf("a device they can see wasn't sent: %v", err)
	}

	// Turning it off is the person's own to do, and only theirs.
	if err := s.Remove(ctx, admin.TenantID, limited.ID, "", desk.sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	if devices, _ := s.Devices(ctx, admin.TenantID, admin.ID); len(devices) != 1 {
		t.Fatal("someone else's browser was removed")
	}
	if err := s.Remove(ctx, admin.TenantID, admin.ID, "", desk.sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	if devices, _ := s.Devices(ctx, admin.TenantID, admin.ID); len(devices) != 0 {
		t.Fatal("the browser wasn't removed")
	}
}

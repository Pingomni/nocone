package ingest

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/snmp"
)

// A sender that never sends the space after the length must not make the server buffer.
func TestOctetCountIsBounded(t *testing.T) {
	stream := bufio.NewReaderSize(bytes.NewReader(append([]byte("1"), bytes.Repeat([]byte("1"), 8<<20)...)), maxMessage)
	if _, err := readCounted(stream); err == nil {
		t.Fatal("an endless length was accepted")
	}
	if left := remaining(stream); left < 8<<20-64 {
		t.Fatalf("read %d bytes looking for the length", 8<<20+1-left)
	}
	frame, err := readCounted(bufio.NewReader(strings.NewReader("5 hello")))
	if err != nil || string(frame) != "hello" {
		t.Fatalf("%q %v", frame, err)
	}
	for _, bad := range []string{"0 ", "99999999 x", "12a x", " 5 hello"} {
		if _, err := readCounted(bufio.NewReader(strings.NewReader(bad))); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// remaining counts what the reader never touched.
func remaining(r *bufio.Reader) int {
	n := 0
	for {
		if _, err := r.ReadByte(); err != nil {
			return n
		}
		n++
	}
}

// A public address belongs to the tenant that registered it first. Another tenant adding it later
// can neither silence nor take its messages, and suspending the owner doesn't hand them over.
func TestPublicAddressStaysWithItsFirstTenant(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	devices := device.NewStore(f.pool, f.box)
	owner, err := devices.Add(ctx, f.user, "", device.NewDevice{Host: "2001:DB8::7", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if owner.Host != "2001:db8::7" {
		t.Fatalf("address stored as %q", owner.Host)
	}
	if err := auth.CreateUser(ctx, f.pool, "Mallory", "mallory-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(f.pool, f.box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	mallory, _, err := svc.Login(ctx, "mallory-admin", "correct horse battery", auth.Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devices.Add(ctx, mallory, "", device.NewDevice{Host: "2001:db8::7", Port: 161, PollInterval: 60, SNMP: snmp.Credentials{Version: "2c", Community: "c"}}); err != nil {
		t.Fatal(err)
	}
	tenant, id, ok := NewResolver(f.pool).Lookup(ctx, "2001:db8::7")
	if !ok || tenant != f.user.TenantID || id != owner.ID {
		t.Fatalf("resolved to %s %s %v", tenant, id, ok)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE tenants SET suspended_at = now() WHERE id = $1`, f.user.TenantID); err != nil {
		t.Fatal(err)
	}
	defer f.pool.Exec(ctx, `UPDATE tenants SET suspended_at = NULL WHERE id = $1`, f.user.TenantID) //nolint:errcheck
	if tenant, _, ok := NewResolver(f.pool).Lookup(ctx, "2001:db8::7"); ok {
		t.Fatalf("a suspended tenant's address went to %s", tenant)
	}
}

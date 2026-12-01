package webtls

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

// TestLetsEncryptFlow runs the whole exchange against a test certificate authority such as Pebble,
// which really connects back to check the name. It runs only when NOCONE_TEST_ACME_DIRECTORY names one
// whose checks reach this machine on ports 5001 (TLS) and 5002 (HTTP) for noc.localhost.
func TestLetsEncryptFlow(t *testing.T) {
	directory := os.Getenv("NOCONE_TEST_ACME_DIRECTORY")
	if directory == "" {
		t.Skip("NOCONE_TEST_ACME_DIRECTORY is not set")
	}
	ctx := context.Background()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	pool.Exec(ctx, `DELETE FROM web_certificate; DELETE FROM acme_cache`)
	box, _ := secret.New(make([]byte, 32))

	dir := t.TempDir()
	now := time.Now()
	installed := issue(t, "installed.example.com", nil, now.Add(-time.Hour), now.AddDate(1, 0, 0), false)
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	os.WriteFile(certFile, installed.certPEM, 0o600)
	os.WriteFile(keyFile, installed.keyPEM, 0o600)

	// The test authority's own address uses a certificate nobody trusts, which is fine here only.
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	m, err := New(ctx, pool, box, Options{CertFile: certFile, KeyFile: keyFile, Listen: "127.0.0.1:5001", HTTPListen: "127.0.0.1:5002", ACMEDirectory: directory, ACMEClient: client})
	if err != nil {
		t.Fatal(err)
	}
	// Serve HTTPS where the authority checks, on both loopback addresses.
	for _, addr := range []string{"127.0.0.1:5001", "[::1]:5001"} {
		ln, err := tls.Listen("tcp", addr, m.TLSConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					c.(*tls.Conn).Handshake()
					c.Close()
				}(c)
			}
		}()
	}

	if err := m.LetsEncrypt(ctx, "https://noc.localhost/", "ops@example.com"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for m.Info().Issuing && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	info := m.Info()
	if info.Error != "" || info.Source != SourceLetsEncrypt {
		t.Fatalf("not issued: %+v", info)
	}
	leaf := served(t, m)
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "noc.localhost" || info.Certificate.SelfSigned {
		t.Fatalf("serves %v from %s", leaf.DNSNames, leaf.Issuer)
	}
	t.Logf("issued by %s until %s", info.Certificate.Issuer, info.Certificate.NotAfter)

	// A restart takes the certificate from the database without asking again.
	again, err := New(ctx, pool, box, Options{CertFile: certFile, KeyFile: keyFile, Listen: "127.0.0.1:5001", ACMEDirectory: "http://127.0.0.1:1/unreachable"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50 && !again.leReady.Load(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := served(t, again); got.SerialNumber.Cmp(leaf.SerialNumber) != 0 {
		t.Fatalf("after restart serves %s", got.Subject.CommonName)
	}
}

package webtls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

type issued struct {
	certPEM, keyPEM []byte
	cert            *x509.Certificate
	key             *ecdsa.PrivateKey
}

func issue(t *testing.T, name string, parent *issued, notBefore, notAfter time.Time, ca bool) issued {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: notBefore, NotAfter: notAfter, BasicConstraintsValid: true, IsCA: ca,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	if !ca {
		tmpl.DNSNames = []string{name}
	}
	signer, signerKey := tmpl, key
	if parent != nil {
		signer, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, key.Public(), signerKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	keyDER, _ := x509.MarshalECPrivateKey(key)
	return issued{
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		cert:    cert, key: key,
	}
}

func TestParseOwn(t *testing.T) {
	now := time.Now()
	ca := issue(t, "Test CA", nil, now.Add(-time.Hour), now.AddDate(1, 0, 0), true)
	leaf := issue(t, "noc.example.com", &ca, now.Add(-time.Hour), now.AddDate(0, 3, 0), false)
	other := issue(t, "other.example.com", &ca, now.Add(-time.Hour), now.AddDate(0, 3, 0), false)
	old := issue(t, "old.example.com", &ca, now.AddDate(-1, 0, 0), now.Add(-time.Hour), false)

	// The chain pasted the wrong way round still works, with the matching certificate first.
	certPEM, keyPEM, err := ParseOwn(string(ca.certPEM)+string(leaf.certPEM), string(leaf.keyPEM), now)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := pem.Decode(certPEM)
	if c, _ := x509.ParseCertificate(first.Bytes); c.Subject.CommonName != "noc.example.com" {
		t.Fatalf("leaf not first: %s", c.Subject.CommonName)
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(certPEM), "BEGIN CERTIFICATE") != 2 {
		t.Fatal("the chain should be kept")
	}
	// Everything in one box.
	if _, _, err := ParseOwn(string(leaf.certPEM)+string(leaf.keyPEM), "", now); err != nil {
		t.Fatal(err)
	}

	bad := []struct {
		name, cert, key, want string
	}{
		{"nothing", "", "", "Paste the certificate"},
		{"no key", string(leaf.certPEM), "", "Paste the private key"},
		{"wrong key", string(leaf.certPEM), string(other.keyPEM), "doesn't belong"},
		{"expired", string(old.certPEM), string(old.keyPEM), "expired"},
		{"password", string(leaf.certPEM), "-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n", "password"},
		{"binary", "MIIK\x00\x01binary", string(leaf.keyPEM), "isn't a PEM certificate"},
	}
	for _, c := range bad {
		_, _, err := ParseOwn(c.cert, c.key, now)
		var user UserError
		if !errors.As(err, &user) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

func TestCleanName(t *testing.T) {
	good := map[string]string{
		"noc.example.com":                  "noc.example.com",
		" https://NOC.Example.com:8443/x ": "noc.example.com",
		"noc.example.com.":                 "noc.example.com",
		"bücher.example":                   "xn--bcher-kva.example",
	}
	for in, want := range good {
		if got, err := cleanName(in, false); err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "10.0.0.1", "bad_name.example.com", "-x.example.com", "a..b"} {
		if _, err := cleanName(in, false); err == nil {
			t.Errorf("%q should be refused", in)
		}
	}
	if got, err := cleanName("10.0.0.1", true); err != nil || got != "10.0.0.1" {
		t.Errorf("address for self-signed: %q %v", got, err)
	}
}

func served(t *testing.T, m *Manager) *x509.Certificate {
	t.Helper()
	cert, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "whatever.example.com"})
	if err != nil || cert == nil {
		t.Fatalf("no certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestManagerSwitches(t *testing.T) {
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
	if _, err := pool.Exec(ctx, `DELETE FROM web_certificate; DELETE FROM acme_cache`); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	now := time.Now()
	installed := issue(t, "installed.example.com", nil, now.Add(-time.Hour), now.AddDate(1, 0, 0), false)
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	os.WriteFile(certFile, installed.certPEM, 0o600)
	os.WriteFile(keyFile, installed.keyPEM, 0o600)

	m, err := New(ctx, pool, box, Options{CertFile: certFile, KeyFile: keyFile, Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if got := served(t, m).Subject.CommonName; got != "installed.example.com" {
		t.Fatalf("serves %s", got)
	}

	if _, err := m.SelfSigned(ctx, "https://noc.internal.lan/"); err != nil {
		t.Fatal(err)
	}
	if got := served(t, m).DNSNames; len(got) != 1 || got[0] != "noc.internal.lan" {
		t.Fatalf("self-signed serves %v", got)
	}
	if info := m.Info(); info.Source != SourceSelfSigned || !info.Certificate.SelfSigned || info.Domain != "noc.internal.lan" {
		t.Fatalf("info %+v", info)
	}

	own := issue(t, "own.example.com", nil, now.Add(-time.Hour), now.AddDate(1, 0, 0), false)
	// A domain the certificate doesn't cover is refused, with the names it does cover.
	if _, err := m.UseOwn(ctx, string(own.certPEM), string(own.keyPEM), "noc.other.com"); err == nil || !strings.Contains(err.Error(), "is for own.example.com, not noc.other.com") {
		t.Fatalf("wrong domain: %v", err)
	}
	if _, err := m.UseOwn(ctx, string(own.certPEM), string(own.keyPEM), "https://own.example.com/"); err != nil {
		t.Fatal(err)
	}
	if got := served(t, m).Subject.CommonName; got != "own.example.com" {
		t.Fatalf("own serves %s", got)
	}
	// The domain alone can change, against the stored certificate.
	if _, err := m.UseOwn(ctx, "", "", "noc.other.com"); err == nil || !strings.Contains(err.Error(), "not noc.other.com") {
		t.Fatalf("domain only, wrong name: %v", err)
	}
	if _, err := m.UseOwn(ctx, "", "", "OWN.example.com"); err != nil {
		t.Fatal(err)
	}
	if info := m.Info(); info.Domain != "own.example.com" || info.Source != SourceUploaded {
		t.Fatalf("domain only: %+v", info)
	}
	// The key is stored sealed, never as it came.
	var sealed []byte
	pool.QueryRow(ctx, `SELECT key_sealed FROM web_certificate`).Scan(&sealed)
	if strings.Contains(string(sealed), "PRIVATE KEY") {
		t.Fatal("key stored in the clear")
	}

	// Another server, or this one after a restart, serves the same.
	again, err := New(ctx, pool, box, Options{CertFile: certFile, KeyFile: keyFile, Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if got := served(t, again).Subject.CommonName; got != "own.example.com" {
		t.Fatalf("after restart serves %s", got)
	}

	if err := m.UseInstalled(ctx); err != nil {
		t.Fatal(err)
	}
	if got := served(t, m).Subject.CommonName; got != "installed.example.com" {
		t.Fatalf("back to installed serves %s", got)
	}
	// The other server notices on its next check.
	if err := again.reload(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := served(t, again).Subject.CommonName; got != "installed.example.com" {
		t.Fatalf("other server serves %s", got)
	}

	// A renewed file is picked up.
	renewed := issue(t, "renewed.example.com", nil, now.Add(-time.Hour), now.AddDate(1, 0, 0), false)
	os.WriteFile(certFile, renewed.certPEM, 0o600)
	os.WriteFile(keyFile, renewed.keyPEM, 0o600)
	later := time.Now().Add(time.Minute)
	os.Chtimes(certFile, later, later)
	if err := m.reload(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := served(t, m).Subject.CommonName; got != "renewed.example.com" {
		t.Fatalf("renewed file not served: %s", got)
	}

	// Refusals leave things as they were.
	if _, err := m.UseOwn(ctx, string(own.certPEM), string(installed.keyPEM), ""); err == nil {
		t.Fatal("mismatched key accepted")
	}
	if err := m.LetsEncrypt(ctx, "10.1.1.1", ""); err == nil {
		t.Fatal("address accepted for Let's Encrypt")
	}
	if got := served(t, m).Subject.CommonName; got != "renewed.example.com" {
		t.Fatalf("refusal changed the certificate: %s", got)
	}
}

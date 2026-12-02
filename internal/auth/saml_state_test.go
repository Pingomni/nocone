package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSAMLMetadataIsReadAgain(t *testing.T) {
	makeCert := func(until time.Time) ([]byte, *rsa.PrivateKey) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: until}
		der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		return der, key
	}
	meta := func(entity string, der []byte) string {
		return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID=%q><RoleDescriptor xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="fed:SecurityTokenServiceType" protocolSupportEnumeration="x"/><IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><KeyDescriptor use="signing"><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data><X509Certificate>%s</X509Certificate></X509Data></KeyInfo></KeyDescriptor><SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example/sso"/></IDPSSODescriptor></EntityDescriptor>`, entity, base64.StdEncoding.EncodeToString(der))
	}
	first, _ := makeCert(time.Now().Add(24 * time.Hour))
	second, _ := makeCert(time.Now().Add(1000 * time.Hour))
	answer, status, reads := "\xef\xbb\xbf"+meta("https://idp.example", first), 200, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	ownDER, ownKey := makeCert(time.Now().Add(time.Hour))
	m, err := NewSAML(context.Background(), nil, SAMLConfig{RootURL: "https://n.example", IDPMetadataURL: srv.URL,
		CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ownDER})),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(ownKey)}))})
	if err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		if target, id, err := m.Start(context.Background()); err != nil || id == "" || !strings.HasPrefix(target, "https://idp.example/sso?") {
			t.Fatalf("start: %s %q %v", target, id, err)
		}
	}
	start()
	if reads != 1 {
		t.Fatalf("fresh metadata read again: %d", reads)
	}
	due := func() { m.mu.Lock(); m.nextRead = time.Now().Add(-time.Second); m.mu.Unlock() }
	answer = meta("https://idp.example", second)
	due()
	start()
	if reads != 2 || m.Info().CertExpires.Before(time.Now().Add(500*time.Hour)) {
		t.Fatalf("replaced certificate not picked up: %d %+v", reads, m.Info())
	}
	// A provider that's down, or metadata of another one, leaves what works in place.
	for _, c := range []func(){func() { status = 500 }, func() { status, answer = 200, meta("https://other.example", first) }} {
		c()
		due()
		start()
		if i := m.Info(); i.RefreshFail == "" || i.EntityID != "https://idp.example" || i.CertExpires.Before(time.Now().Add(500*time.Hour)) {
			t.Fatalf("after a bad read: %+v", i)
		}
	}
}

func TestSAMLReasons(t *testing.T) {
	for text, want := range map[string]string{
		`invalid SAML response: assertion invalid: assertion Conditions AudienceRestriction does not contain "x"`: "Entity ID",
		"invalid SAML response: `Destination` does not match requested URL":                                       "Reply URL",
		"invalid SAML response: response IssueInstant expired at x":                                               "clock",
		"invalid SAML response: cannot validate signature on Response: x":                                         "certificate",
		"something else": "couldn't be used",
	} {
		if got := samlReason(errors.New(text)); !strings.Contains(got, want) {
			t.Errorf("%s: %s", text, got)
		}
	}
	if !strings.Contains(samlReason(fmt.Errorf("x: %w", ErrSSOConflict)), "local account") {
		t.Error("conflict")
	}
}

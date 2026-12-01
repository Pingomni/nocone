// Package webtls holds the certificate the web interface serves when NOCOne serves HTTPS itself: the
// one the installer set up, one from Let's Encrypt, one an administrator brings, or a self-signed one.
// A change takes effect on the next connection, without a restart, on every server.
package webtls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/net/idna"

	"github.com/Pingomni/nocone/internal/secret"
)

// Where a certificate comes from.
const (
	SourceInstalled   = "installed"
	SourceLetsEncrypt = "letsencrypt"
	SourceUploaded    = "uploaded"
	SourceSelfSigned  = "self_signed"
)

const (
	checkEvery = 30 * time.Second
	// Let's Encrypt allows only a few failed attempts an hour, so a failure waits this long.
	retryIssue   = 30 * time.Minute
	issueTimeout = 3 * time.Minute
)

// UserError is a problem with what someone entered, worded for them.
type UserError string

func (e UserError) Error() string { return string(e) }

// Options are what the server's configuration says.
type Options struct {
	// The installer's certificate and key files.
	CertFile, KeyFile string
	// The HTTPS address, such as 0.0.0.0:443.
	Listen string
	// Where Let's Encrypt is. Empty means its real service. Tests point this at a test authority.
	ACMEDirectory string
	ACMEClient    *http.Client
	// Where plain HTTP is answered while Let's Encrypt is used. Empty means port 80 on the HTTPS address.
	HTTPListen string
}

// CertInfo describes a certificate without its key.
type CertInfo struct {
	Subject     string    `json:"subject"`
	Names       []string  `json:"names"`
	Issuer      string    `json:"issuer"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	SelfSigned  bool      `json:"self_signed"`
	Fingerprint string    `json:"fingerprint"`
}

// Info is what the settings page shows.
type Info struct {
	Source      string    `json:"source"`
	Domain      string    `json:"domain"`
	Email       string    `json:"email"`
	Certificate *CertInfo `json:"certificate"`
	// Set while Let's Encrypt is being asked, and for the domain being asked for.
	Issuing       bool   `json:"issuing"`
	IssuingDomain string `json:"issuing_domain,omitempty"`
	// The last thing that went wrong, if it still matters.
	Error string `json:"error,omitempty"`
	// What happened to the plain HTTP listener, which Let's Encrypt may check through.
	HTTP string `json:"http,omitempty"`
	Port string `json:"port"`
}

type stored struct {
	source, domain, email, certPEM string
	key                            []byte
	updated                        time.Time
}

// Manager serves the current certificate.
type Manager struct {
	pool *pgxpool.Pool
	box  *secret.Box
	opt  Options

	current atomic.Pointer[tls.Certificate]
	// Set once Let's Encrypt's certificate is at hand, so handshakes ask it for the latest one.
	leReady atomic.Bool

	mu        sync.Mutex
	acme      *autocert.Manager
	acmeEmail string
	allowed   map[string]bool
	row       stored
	fileStamp time.Time
	lastErr   string
	issuing   string
	triedAt   time.Time
	httpState string
	httpOnce  sync.Once
}

// New loads the certificate to serve. It fails only when there is none at all.
func New(ctx context.Context, pool *pgxpool.Pool, box *secret.Box, opt Options) (*Manager, error) {
	m := &Manager{pool: pool, box: box, opt: opt, allowed: map[string]bool{}}
	if err := m.reload(ctx, true); err != nil {
		return nil, err
	}
	if m.current.Load() == nil && m.row.source == SourceLetsEncrypt {
		// Nothing else to serve meanwhile, so wait for Let's Encrypt's certificate.
		if cert, err := m.letsEncryptCert(); err == nil {
			m.current.Store(cert)
			m.leReady.Store(true)
		}
	}
	if m.current.Load() == nil {
		return nil, errors.New("no certificate to serve HTTPS with")
	}
	return m, nil
}

// TLSConfig is for the web server.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: m.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
	}
}

// GetCertificate picks the certificate for a connection.
func (m *Manager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	// Let's Encrypt checking that this server answers for the name.
	if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto {
		return m.acmeManager().GetCertificate(hello)
	}
	if m.leReady.Load() {
		if cert, err := m.letsEncryptCert(); err == nil {
			return cert, nil
		}
	}
	return m.current.Load(), nil
}

// letsEncryptCert asks for the certificate under the configured name, whatever name the browser used,
// so that a visit by address still gets it. The answer comes from memory once loaded, and renews itself.
func (m *Manager) letsEncryptCert() (*tls.Certificate, error) {
	m.mu.Lock()
	domain := m.row.domain
	m.mu.Unlock()
	// No hint of ECDSA support, so the certificate is RSA, which every client takes.
	return m.acmeManager().GetCertificate(&tls.ClientHelloInfo{ServerName: domain})
}

func (m *Manager) acmeManager() *autocert.Manager {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acmeLocked(m.row.email)
}

func (m *Manager) acmeLocked(email string) *autocert.Manager {
	if m.acme != nil && m.acmeEmail == email {
		return m.acme
	}
	am := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  dbCache{pool: m.pool, box: m.box},
		Email:  email,
		HostPolicy: func(_ context.Context, host string) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.allowed[host] {
				return nil
			}
			return fmt.Errorf("%s isn't this server's name", host)
		},
	}
	if m.opt.ACMEDirectory != "" || m.opt.ACMEClient != nil {
		am.Client = &acme.Client{DirectoryURL: m.opt.ACMEDirectory, HTTPClient: m.opt.ACMEClient}
	}
	if m.httpState == "open" {
		// Port 80 answers, so Let's Encrypt may also check through it. Answers to its checks go
		// through the cache, so the listener finds them whichever manager made them.
		am.HTTPHandler(nil)
	}
	m.acme, m.acmeEmail = am, email
	return am
}

// Run keeps the certificate in line with the settings and the installer's files.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := m.reload(ctx, false); err != nil {
				slog.Warn("web certificate", "error", err)
			}
		}
	}
}

func (m *Manager) read(ctx context.Context) (stored, error) {
	var s stored
	err := m.pool.QueryRow(ctx, `SELECT source, domain, email, cert_pem, key_sealed, updated_at FROM web_certificate`).
		Scan(&s.source, &s.domain, &s.email, &s.certPEM, &s.key, &s.updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{source: SourceInstalled}, nil
	}
	return s, err
}

// reload applies the stored settings when they changed. A certificate that can't be used leaves the
// one being served in place, and says why.
func (m *Manager) reload(ctx context.Context, first bool) error {
	row, err := m.read(ctx)
	if err != nil {
		if first {
			// The database may be behind the server for a moment; the installer's files still serve.
			slog.Warn("web certificate settings", "error", err)
			row = stored{source: SourceInstalled}
		} else {
			return err
		}
	}
	m.mu.Lock()
	changed := first || !row.updated.Equal(m.row.updated) || row.source != m.row.source
	retry := row.source == SourceLetsEncrypt && !m.leReady.Load() && m.issuing == "" && time.Since(m.triedAt) > retryIssue
	m.mu.Unlock()

	// The installer's files may be replaced, by certbot for one.
	fileCert, stamp, fileErr := m.loadFiles()
	m.mu.Lock()
	filesChanged := !stamp.Equal(m.fileStamp)
	m.fileStamp = stamp
	m.mu.Unlock()

	if !changed && !retry && !(filesChanged && row.source == SourceInstalled) {
		return nil
	}
	switch row.source {
	case SourceUploaded, SourceSelfSigned:
		cert, err := m.pairOf(row)
		if err != nil {
			m.setError(err.Error())
			return m.fallback(row, fileCert, fileErr)
		}
		m.apply(row, cert)
	case SourceLetsEncrypt:
		m.mu.Lock()
		m.row = row
		m.allowed = map[string]bool{row.domain: true}
		m.triedAt = time.Now()
		m.mu.Unlock()
		m.leReady.Store(false)
		if m.current.Load() == nil && fileCert != nil {
			m.current.Store(fileCert)
		}
		m.startHTTP()
		// Taken from the stored copy, or asked for again when it's missing. That can take a while.
		go m.warmLetsEncrypt()
	default:
		if fileErr != nil {
			m.setError(fileErr.Error())
			if m.current.Load() != nil {
				return nil
			}
			return fileErr
		}
		m.apply(row, fileCert)
	}
	return nil
}

func (m *Manager) fallback(row stored, fileCert *tls.Certificate, fileErr error) error {
	m.mu.Lock()
	m.row = row
	m.mu.Unlock()
	if m.current.Load() == nil {
		if fileErr != nil {
			return fileErr
		}
		m.current.Store(fileCert)
	}
	return nil
}

func (m *Manager) warmLetsEncrypt() {
	if _, err := m.letsEncryptCert(); err != nil {
		m.setError("Let's Encrypt: " + explain(err))
		slog.Warn("let's encrypt certificate", "error", err)
		return
	}
	m.leReady.Store(true)
	m.setError("")
}

func (m *Manager) apply(row stored, cert *tls.Certificate) {
	m.mu.Lock()
	m.row = row
	m.lastErr = ""
	m.mu.Unlock()
	m.leReady.Store(false)
	m.current.Store(cert)
}

func (m *Manager) setError(text string) {
	m.mu.Lock()
	m.lastErr = text
	m.mu.Unlock()
}

func (m *Manager) loadFiles() (*tls.Certificate, time.Time, error) {
	if m.opt.CertFile == "" {
		return nil, time.Time{}, errors.New("the configuration names no certificate file")
	}
	var stamp time.Time
	for _, f := range []string{m.opt.CertFile, m.opt.KeyFile} {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(stamp) {
			stamp = st.ModTime()
		}
	}
	cert, err := tls.LoadX509KeyPair(m.opt.CertFile, m.opt.KeyFile)
	if err != nil {
		return nil, stamp, fmt.Errorf("the installed certificate can't be used: %w", err)
	}
	return &cert, stamp, nil
}

func (m *Manager) pairOf(row stored) (*tls.Certificate, error) {
	if row.certPEM == "" || len(row.key) == 0 {
		return nil, errors.New("the stored certificate is missing")
	}
	key, err := m.box.Open(row.key, "web-certificate")
	if err != nil {
		return nil, fmt.Errorf("the stored private key can't be read: %w", err)
	}
	cert, err := tls.X509KeyPair([]byte(row.certPEM), key)
	if err != nil {
		return nil, fmt.Errorf("the stored certificate can't be used: %w", err)
	}
	return &cert, nil
}

// Info says what is served now.
func (m *Manager) Info() Info {
	m.mu.Lock()
	info := Info{Source: m.row.source, Domain: m.row.domain, Email: m.row.email, Error: m.lastErr, HTTP: m.httpState, Issuing: m.issuing != "", IssuingDomain: m.issuing}
	m.mu.Unlock()
	if info.Source == "" {
		info.Source = SourceInstalled
	}
	if _, port, err := net.SplitHostPort(m.opt.Listen); err == nil {
		info.Port = port
	}
	cert, _ := m.GetCertificate(&tls.ClientHelloInfo{})
	info.Certificate = describe(cert)
	return info
}

func describe(cert *tls.Certificate) *CertInfo {
	if cert == nil || len(cert.Certificate) == 0 {
		return nil
	}
	leaf := cert.Leaf
	if leaf == nil {
		var err error
		if leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return nil
		}
	}
	names := append([]string{}, leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		names = append(names, ip.String())
	}
	sum := sha256.Sum256(leaf.Raw)
	return &CertInfo{
		Subject: leaf.Subject.CommonName, Names: names, Issuer: issuerName(leaf),
		NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter,
		SelfSigned:  bytes.Equal(leaf.RawIssuer, leaf.RawSubject) && leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil,
		Fingerprint: strings.ToUpper(hex.EncodeToString(sum[:])),
	}
}

func issuerName(c *x509.Certificate) string {
	if len(c.Issuer.Organization) > 0 {
		if c.Issuer.CommonName != "" && c.Issuer.CommonName != c.Issuer.Organization[0] {
			return c.Issuer.Organization[0] + " (" + c.Issuer.CommonName + ")"
		}
		return c.Issuer.Organization[0]
	}
	return c.Issuer.CommonName
}

func (m *Manager) save(ctx context.Context, source, domain, email, certPEM string, key []byte) error {
	var sealed []byte
	if key != nil {
		var err error
		if sealed, err = m.box.Seal(key, "web-certificate"); err != nil {
			return err
		}
	}
	_, err := m.pool.Exec(ctx, `INSERT INTO web_certificate (id, source, domain, email, cert_pem, key_sealed, updated_at)
		VALUES (true, $1, $2, $3, $4, $5, clock_timestamp())
		ON CONFLICT (id) DO UPDATE SET source = $1, domain = $2, email = $3, cert_pem = $4, key_sealed = $5, updated_at = clock_timestamp()`,
		source, domain, email, certPEM, sealed)
	if err != nil {
		return err
	}
	return m.reload(ctx, false)
}

// UseInstalled goes back to the certificate the configuration names.
func (m *Manager) UseInstalled(ctx context.Context) error {
	if _, _, err := m.loadFiles(); err != nil {
		return UserError(sentence(err.Error()))
	}
	return m.save(ctx, SourceInstalled, "", "", "", nil)
}

// UseOwn stores a certificate and key that someone brings. The key may also come in the certificate's
// text. Intermediate certificates may follow, in any order. When a domain is given, the certificate
// must cover it, so a certificate for another name is refused rather than served.
//
// With no certificate or key, the one already stored is kept and only the domain name changes.
func (m *Manager) UseOwn(ctx context.Context, certText, keyText, domain string) (*CertInfo, error) {
	var certPEM, key []byte
	var err error
	if strings.TrimSpace(certText) == "" && strings.TrimSpace(keyText) == "" {
		if certPEM, key, err = m.storedOwn(ctx); err != nil {
			return nil, err
		}
		if strings.TrimSpace(domain) == "" {
			return nil, UserError("Enter the domain name, or paste a new certificate and key.")
		}
	} else if certPEM, key, err = ParseOwn(certText, keyText, time.Now()); err != nil {
		return nil, err
	}
	pair, _ := tls.X509KeyPair(certPEM, key)
	leaf, _ := x509.ParseCertificate(pair.Certificate[0])
	if strings.TrimSpace(domain) != "" {
		if domain, err = cleanName(domain, true); err != nil {
			return nil, err
		}
		if err := leaf.VerifyHostname(domain); err != nil {
			names := describe(&pair).Names
			if len(names) == 0 {
				names = []string{leaf.Subject.CommonName}
			}
			return nil, UserError(fmt.Sprintf("This certificate is for %s, not %s. Use the certificate made for %s, or change the domain name.", strings.Join(names, ", "), domain, domain))
		}
	} else {
		domain = leaf.Subject.CommonName
		if len(leaf.DNSNames) > 0 {
			domain = leaf.DNSNames[0]
		}
	}
	if err := m.save(ctx, SourceUploaded, domain, "", string(certPEM), key); err != nil {
		return nil, err
	}
	return describe(&pair), nil
}

// storedOwn is the certificate and key brought earlier, for changing only the domain name.
func (m *Manager) storedOwn(ctx context.Context) ([]byte, []byte, error) {
	row, err := m.read(ctx)
	if err != nil {
		return nil, nil, err
	}
	if row.source != SourceUploaded || row.certPEM == "" || len(row.key) == 0 {
		return nil, nil, UserError("Paste the certificate and its private key.")
	}
	key, err := m.box.Open(row.key, "web-certificate")
	if err != nil {
		return nil, nil, fmt.Errorf("the stored private key can't be read: %w", err)
	}
	return []byte(row.certPEM), key, nil
}

// ParseOwn checks a certificate and key, and puts the certificate that matches the key first.
func ParseOwn(certText, keyText string, now time.Time) ([]byte, []byte, error) {
	var certs []*pem.Block
	var keys []*pem.Block
	for _, text := range []string{certText, keyText} {
		rest := []byte(strings.TrimSpace(text))
		for {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			switch {
			case block.Type == "CERTIFICATE":
				certs = append(certs, block)
			case block.Type == "ENCRYPTED PRIVATE KEY" || block.Headers["Proc-Type"] != "":
				return nil, nil, UserError("The private key is protected by a password. Save it without one first, for example with: openssl pkey -in key.pem -out key-plain.pem")
			case strings.HasSuffix(block.Type, "PRIVATE KEY"):
				keys = append(keys, block)
			}
		}
	}
	if len(certs) == 0 {
		if strings.Contains(certText, "PKCS12") || (certText != "" && !strings.Contains(certText, "-----BEGIN")) {
			return nil, nil, UserError("That isn't a PEM certificate. It should start with -----BEGIN CERTIFICATE-----. A .pfx or .p12 file can be turned into one with: openssl pkcs12 -in cert.pfx -nodes")
		}
		return nil, nil, UserError("Paste the certificate. It starts with -----BEGIN CERTIFICATE-----.")
	}
	if len(keys) == 0 {
		return nil, nil, UserError("Paste the private key too. It starts with -----BEGIN PRIVATE KEY----- or similar.")
	}
	if len(keys) > 1 {
		return nil, nil, UserError("There is more than one private key. Paste only the one that belongs to the certificate.")
	}
	keyPEM := pem.EncodeToMemory(keys[0])
	leafAt := -1
	for i, c := range certs {
		if _, err := tls.X509KeyPair(pem.EncodeToMemory(c), keyPEM); err == nil {
			leafAt = i
			break
		}
	}
	if leafAt < 0 {
		if _, err := tls.X509KeyPair(pem.EncodeToMemory(certs[0]), keyPEM); err != nil && strings.Contains(err.Error(), "parse") {
			return nil, nil, UserError("The private key can't be read: " + err.Error())
		}
		return nil, nil, UserError("The private key doesn't belong to any of these certificates.")
	}
	leaf, err := x509.ParseCertificate(certs[leafAt].Bytes)
	if err != nil {
		return nil, nil, UserError("The certificate can't be read: " + err.Error())
	}
	if now.After(leaf.NotAfter) {
		return nil, nil, UserError(fmt.Sprintf("The certificate expired on %s.", leaf.NotAfter.UTC().Format("2 January 2006")))
	}
	if now.Add(24 * time.Hour).Before(leaf.NotBefore) {
		return nil, nil, UserError(fmt.Sprintf("The certificate isn't valid until %s.", leaf.NotBefore.UTC().Format("2 January 2006")))
	}
	var out []byte
	out = append(out, pem.EncodeToMemory(certs[leafAt])...)
	seen := map[string]bool{string(certs[leafAt].Bytes): true}
	for _, c := range certs {
		if seen[string(c.Bytes)] {
			continue
		}
		seen[string(c.Bytes)] = true
		out = append(out, pem.EncodeToMemory(c)...)
	}
	return out, keyPEM, nil
}

// SelfSigned makes and stores a certificate for a name or address, signed by itself. Browsers warn about
// it, but it fits names that Let's Encrypt can't reach.
func (m *Manager) SelfSigned(ctx context.Context, name string) (*CertInfo, error) {
	host, err := cleanName(name, true)
	if err != nil {
		return nil, err
	}
	certPEM, keyPEM, err := makeSelfSigned(host, time.Now())
	if err != nil {
		return nil, err
	}
	if err := m.save(ctx, SourceSelfSigned, host, "", string(certPEM), keyPEM); err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return describe(&pair), nil
}

func makeSelfSigned(host string, now time.Time) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"NOCOne"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(2, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// cleanName takes a name as people paste it, perhaps as a web address, and returns the bare host.
func cleanName(text string, allowIP bool) (string, error) {
	host := strings.ToLower(strings.TrimSpace(text))
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", UserError("Enter the name this server is reached by, such as noc.example.com.")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !allowIP {
			return "", UserError("Let's Encrypt gives certificates for names, not addresses. Enter a name, such as noc.example.com, that points at this server.")
		}
		return ip.String(), nil
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || len(ascii) > 253 {
		return "", UserError(fmt.Sprintf("%q isn't a valid name.", text))
	}
	for _, label := range strings.Split(ascii, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", UserError(fmt.Sprintf("%q isn't a valid name.", text))
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", UserError(fmt.Sprintf("%q isn't a valid name.", text))
			}
		}
	}
	return ascii, nil
}

// LetsEncrypt asks Let's Encrypt for a certificate in the background. The settings change only when
// one arrives, so a failure leaves the site as it was. Info says how it went.
func (m *Manager) LetsEncrypt(ctx context.Context, name, email string) error {
	domain, err := cleanName(name, false)
	if err != nil {
		return err
	}
	if !strings.Contains(domain, ".") {
		return UserError("Let's Encrypt needs a full name, such as noc.example.com, that the internet can look up.")
	}
	email = strings.TrimSpace(email)
	if email != "" && (!strings.Contains(email, "@") || strings.ContainsAny(email, " <>,")) {
		return UserError("That email address doesn't look right. It can also be left empty.")
	}
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(lookup, domain); err != nil {
		return UserError(fmt.Sprintf("%s can't be looked up yet. Point it at this server's public address in your DNS first, then try again.", domain))
	}
	m.mu.Lock()
	if m.issuing != "" {
		m.mu.Unlock()
		return UserError("A certificate is already being asked for. Wait for that to finish.")
	}
	m.issuing = domain
	m.lastErr = ""
	m.allowed[domain] = true
	am := m.acmeLocked(email)
	m.mu.Unlock()
	m.startHTTP()
	go func() {
		defer func() {
			m.mu.Lock()
			m.issuing = ""
			m.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), issueTimeout)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := am.GetCertificate(&tls.ClientHelloInfo{ServerName: domain})
			done <- err
		}()
		select {
		case err = <-done:
		case <-ctx.Done():
			err = errors.New("Let's Encrypt didn't answer in time")
		}
		if err != nil {
			m.setError("Let's Encrypt didn't give a certificate for " + domain + ": " + explain(err))
			slog.Warn("let's encrypt certificate", "domain", domain, "error", err)
			return
		}
		if err := m.save(ctx, SourceLetsEncrypt, domain, email, "", nil); err != nil {
			m.setError("The certificate arrived but couldn't be saved: " + err.Error())
			return
		}
		slog.Info("let's encrypt certificate in use", "domain", domain)
	}()
	return nil
}

// explain turns what Let's Encrypt says into what to do about it.
func explain(err error) string {
	text := err.Error()
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "ratelimited") || strings.Contains(lower, "too many"):
		return "Let's Encrypt is limiting requests for this name for now. Try again in an hour. (" + text + ")"
	case strings.Contains(lower, "connection") || strings.Contains(lower, "timeout") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "incorrect validation"):
		return "Let's Encrypt couldn't reach this server under that name. The name must point at this server, and port 443 (or 80) must be open to the internet. (" + text + ")"
	case strings.Contains(lower, "caa"):
		return "Your DNS has a CAA record that doesn't allow Let's Encrypt. (" + text + ")"
	}
	return text
}

// startHTTP answers Let's Encrypt's plain HTTP check, and sends everything else to HTTPS.
func (m *Manager) startHTTP() {
	m.httpOnce.Do(func() {
		addr := m.opt.HTTPListen
		host, port, _ := net.SplitHostPort(m.opt.Listen)
		if addr == "" {
			addr = net.JoinHostPort(host, "80")
		}
		redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target := r.Host
			if h, _, err := net.SplitHostPort(target); err == nil {
				target = h
			}
			if port != "" && port != "443" {
				target = net.JoinHostPort(target, port)
			}
			http.Redirect(w, r, "https://"+target+r.URL.RequestURI(), http.StatusMovedPermanently)
		})
		handler := m.acmeManager().HTTPHandler(redirect)
		ln, err := net.Listen("tcp", addr)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil {
			m.httpState = "Port 80 couldn't be opened (" + err.Error() + "), so Let's Encrypt can only check through port 443."
			slog.Info("plain http listener", "error", err)
			return
		}
		m.httpState = "open"
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Warn("plain http listener", "error", err)
			}
		}()
	})
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// dbCache keeps what Let's Encrypt gave in the database, encrypted, so every server shares it.
type dbCache struct {
	pool *pgxpool.Pool
	box  *secret.Box
}

func (c dbCache) Get(ctx context.Context, name string) ([]byte, error) {
	var sealed []byte
	err := c.pool.QueryRow(ctx, `SELECT data FROM acme_cache WHERE name = $1`, name).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, autocert.ErrCacheMiss
	}
	if err != nil {
		return nil, err
	}
	return c.box.Open(sealed, "acme:"+name)
}

func (c dbCache) Put(ctx context.Context, name string, data []byte) error {
	sealed, err := c.box.Seal(data, "acme:"+name)
	if err != nil {
		return err
	}
	_, err = c.pool.Exec(ctx, `INSERT INTO acme_cache (name, data) VALUES ($1, $2) ON CONFLICT (name) DO UPDATE SET data = $2, updated_at = now()`, name, sealed)
	return err
}

func (c dbCache) Delete(ctx context.Context, name string) error {
	_, err := c.pool.Exec(ctx, `DELETE FROM acme_cache WHERE name = $1`, name)
	return err
}

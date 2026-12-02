package checks

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Pingomni/nocone/internal/netguard"
)

// A website check answers three things at once: does the site answer, is it quick enough, and is
// its certificate sound. The certificate is looked at by hand, after connecting without the usual
// refusal, so that a bad one can be described exactly and not just turned away.

// CertInfo is a certificate as the checks page shows it.
type CertInfo struct {
	Subject     string      `json:"subject"`
	Names       []string    `json:"names"`
	Issuer      string      `json:"issuer"`
	NotBefore   time.Time   `json:"not_before"`
	NotAfter    time.Time   `json:"not_after"`
	Serial      string      `json:"serial"`
	Fingerprint string      `json:"fingerprint"`
	Key         string      `json:"key"`
	Signature   string      `json:"signature"`
	Trusted     bool        `json:"trusted"`
	NameMatches bool        `json:"name_matches"`
	SelfSigned  bool        `json:"self_signed"`
	Chain       []ChainCert `json:"chain"`
	// ChainEnds is when the first certificate of the chain ends, if that's before this one.
	ChainEnds *time.Time `json:"chain_ends,omitempty"`
	TLS       string     `json:"tls"`
	Cipher    string     `json:"cipher"`
	// Problems are what's wrong with it, in words, worst first.
	Problems []string `json:"problems"`
}

// ChainCert is one of the certificates a server sends after its own.
type ChainCert struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	NotAfter time.Time `json:"not_after"`
}

// WebInfo is what a website check's last run found.
type WebInfo struct {
	Status    int    `json:"status,omitempty"`
	FinalURL  string `json:"final_url,omitempty"`
	Redirects int    `json:"redirects,omitempty"`
	Address   string `json:"address,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	Server    string `json:"server,omitempty"`
	// Where the time went, in milliseconds. Wait is from the request being sent to the first byte back.
	LookupMs  float64   `json:"lookup_ms"`
	ConnectMs float64   `json:"connect_ms"`
	TLSMs     float64   `json:"tls_ms"`
	WaitMs    float64   `json:"wait_ms"`
	Cert      *CertInfo `json:"cert,omitempty"`
}

func nameOf(n interface{ String() string }, common string, orgs []string) string {
	if common != "" {
		return common
	}
	if len(orgs) > 0 {
		return orgs[0]
	}
	return n.String()
}

func keyOf(cert *x509.Certificate) string {
	switch k := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		return "RSA " + strconv.Itoa(k.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		return "Ed25519"
	}
	return cert.PublicKeyAlgorithm.String()
}

// inspect describes the certificate a server showed, and what's wrong with it for this host.
func inspect(state tls.ConnectionState, host string, now time.Time, warnDays int) *CertInfo {
	if len(state.PeerCertificates) == 0 {
		return nil
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	info := &CertInfo{
		Subject: nameOf(leaf.Subject, leaf.Subject.CommonName, leaf.Subject.Organization), Issuer: nameOf(leaf.Issuer, leaf.Issuer.CommonName, leaf.Issuer.Organization),
		NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter, Serial: leaf.SerialNumber.Text(16), Fingerprint: hex.EncodeToString(sum[:]),
		Key: keyOf(leaf), Signature: leaf.SignatureAlgorithm.String(), SelfSigned: bytes.Equal(leaf.RawIssuer, leaf.RawSubject),
		TLS: tls.VersionName(state.Version), Cipher: tls.CipherSuiteName(state.CipherSuite), Names: []string{}, Chain: []ChainCert{}, Problems: []string{},
	}
	for _, name := range leaf.DNSNames {
		if len(info.Names) < 60 {
			info.Names = append(info.Names, name)
		}
	}
	for _, ip := range leaf.IPAddresses {
		if len(info.Names) < 60 {
			info.Names = append(info.Names, ip.String())
		}
	}
	intermediates := x509.NewCertPool()
	for _, cert := range state.PeerCertificates[1:] {
		intermediates.AddCert(cert)
		info.Chain = append(info.Chain, ChainCert{Subject: nameOf(cert.Subject, cert.Subject.CommonName, cert.Subject.Organization), Issuer: nameOf(cert.Issuer, cert.Issuer.CommonName, cert.Issuer.Organization), NotAfter: cert.NotAfter})
		if cert.NotAfter.Before(leaf.NotAfter) && (info.ChainEnds == nil || cert.NotAfter.Before(*info.ChainEnds)) {
			ends := cert.NotAfter
			info.ChainEnds = &ends
		}
	}
	info.NameMatches = leaf.VerifyHostname(host) == nil
	// Trust is judged without the name and the dates, which are said separately and more plainly.
	_, err := leaf.Verify(x509.VerifyOptions{Intermediates: intermediates, CurrentTime: leaf.NotBefore.Add(leaf.NotAfter.Sub(leaf.NotBefore) / 2)})
	info.Trusted = err == nil
	days := int(leaf.NotAfter.Sub(now).Hours() / 24)
	switch {
	case now.After(leaf.NotAfter):
		info.Problems = append(info.Problems, fmt.Sprintf("Certificate expired %d days ago", -days))
	case now.Before(leaf.NotBefore):
		info.Problems = append(info.Problems, "Certificate isn't valid yet")
	}
	if !info.NameMatches {
		info.Problems = append(info.Problems, "Certificate is for another name, not "+host)
	}
	switch {
	case info.Trusted:
	case info.SelfSigned:
		info.Problems = append(info.Problems, "Certificate is self-signed")
	case len(info.Chain) == 0:
		info.Problems = append(info.Problems, "Certificate isn't trusted: the server sends no intermediate certificate, or a private authority issued it")
	default:
		info.Problems = append(info.Problems, "Certificate isn't from a trusted authority")
	}
	if state.Version < tls.VersionTLS12 {
		info.Problems = append(info.Problems, "Uses "+info.TLS+", which browsers no longer accept")
	}
	if !now.After(leaf.NotAfter) && !now.Before(leaf.NotBefore) && days < warnDays {
		info.Problems = append(info.Problems, fmt.Sprintf("Certificate expires in %d days", days))
	}
	if info.ChainEnds != nil && int(info.ChainEnds.Sub(now).Hours()/24) < warnDays {
		info.Problems = append(info.Problems, fmt.Sprintf("A certificate in its chain expires in %d days, before its own", int(info.ChainEnds.Sub(now).Hours()/24)))
	}
	return info
}

// certVerdict turns what inspect found into a result. A check that accepts a private certificate
// forgives trust and the name, never the dates.
func certVerdict(info *CertInfo, c Check, now time.Time) (ok bool, detail string) {
	days := int(info.NotAfter.Sub(now).Hours() / 24)
	for _, problem := range info.Problems {
		forgiven := c.Insecure && (strings.Contains(problem, "trusted") || strings.Contains(problem, "self-signed") || strings.Contains(problem, "another name") || strings.Contains(problem, "no longer accept"))
		if !forgiven {
			return false, problem
		}
	}
	return true, fmt.Sprintf("Certificate valid for %d days", days)
}

// statusAccepted reads "200", "200, 301" or "2xx, 404". Empty accepts anything below 400.
func statusAccepted(expect string, status int) bool {
	expect = strings.TrimSpace(expect)
	if expect == "" {
		return status < 400
	}
	got := strconv.Itoa(status)
	for _, want := range strings.FieldsFunc(expect, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		want = strings.ToLower(want)
		if want == got || (len(want) == 3 && strings.HasSuffix(want, "xx") && want[0] == got[0]) {
			return true
		}
	}
	return false
}

func validStatuses(expect string) bool {
	for _, want := range strings.FieldsFunc(expect, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		want = strings.ToLower(want)
		if n, err := strconv.Atoi(want); (err != nil || n < 100 || n > 599) && !(len(want) == 3 && strings.HasSuffix(want, "xx") && want[0] >= '1' && want[0] <= '5') {
			return false
		}
	}
	return true
}

const maxRedirects = 5

func runWeb(ctx context.Context, c Check, now time.Time) Result {
	target, err := url.Parse(c.Target)
	if err != nil {
		return Result{Detail: "Invalid address"}
	}
	info := &WebInfo{}
	var lookup, connect, handshake, sent time.Time
	trace := &httptrace.ClientTrace{
		DNSStart:     func(httptrace.DNSStartInfo) { lookup = time.Now() },
		DNSDone:      func(httptrace.DNSDoneInfo) { info.LookupMs = since(lookup) },
		ConnectStart: func(string, string) { connect = time.Now() },
		ConnectDone: func(_, addr string, _ error) {
			info.ConnectMs = since(connect)
			info.Address, _, _ = net.SplitHostPort(addr)
		},
		TLSHandshakeStart: func() { handshake = time.Now() },
		TLSHandshakeDone:  func(tls.ConnectionState, error) { info.TLSMs = since(handshake) },
		WroteRequest:      func(httptrace.WroteRequestInfo) { sent = time.Now() },
		GotFirstResponseByte: func() {
			if !sent.IsZero() {
				info.WaitMs = since(sent)
			}
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, c.Target, nil)
	if err != nil {
		return Result{Detail: "Invalid address"}
	}
	req.Header.Set("User-Agent", "NOCOne service check")
	client := netguard.HTTPClient(0, c.FollowRedirects)
	// Any certificate is let through here, and judged afterwards by inspect.
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10} //nolint:gosec // inspected below
	if c.FollowRedirects {
		client.CheckRedirect = func(_ *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			info.Redirects = len(via)
			return nil
		}
	}
	started := time.Now()
	res, err := client.Do(req)
	out := Result{Web: info}
	if err != nil {
		out.Detail = shortError(err)
		if strings.Contains(err.Error(), "too many redirects") {
			out.Detail = "Redirects more than " + strconv.Itoa(maxRedirects) + " times"
		}
		return out
	}
	defer res.Body.Close()
	info.Status, info.Protocol, info.Server = res.StatusCode, res.Proto, truncate(res.Header.Get("Server"), 80)
	if info.Redirects > 0 {
		info.FinalURL = truncate(res.Request.URL.String(), 300)
	}
	if res.TLS != nil {
		host := res.Request.URL.Hostname()
		if info.Cert = inspect(*res.TLS, host, now, c.CertDays); info.Cert != nil {
			expires := info.Cert.NotAfter
			out.CertExpires = &expires
		}
	}
	got := strconv.Itoa(res.StatusCode)
	if !statusAccepted(c.Expect, res.StatusCode) {
		out.Detail = "Status " + got
		if c.Expect != "" {
			out.Detail += ", expected " + c.Expect
		}
		if loc := res.Header.Get("Location"); loc != "" && res.StatusCode/100 == 3 {
			out.Detail += " (it redirects, which this check doesn't follow)"
		}
		return out
	}
	var body []byte
	if c.Contains != "" || c.NotContains != "" {
		if body, err = io.ReadAll(io.LimitReader(res.Body, maxBody)); err != nil {
			out.Detail = "The page stopped part way: " + shortError(err)
			return out
		}
	}
	page := strings.ToLower(string(body))
	took := time.Since(started)
	switch {
	case c.Contains != "" && !strings.Contains(page, strings.ToLower(c.Contains)):
		out.Detail = "Status " + got + ", but the page doesn't contain \"" + c.Contains + "\""
	case c.NotContains != "" && strings.Contains(page, strings.ToLower(c.NotContains)):
		out.Detail = "Status " + got + ", but the page contains \"" + c.NotContains + "\""
	case c.SlowMs > 0 && took > time.Duration(c.SlowMs)*time.Millisecond:
		out.Detail = fmt.Sprintf("Answered in %d ms, slower than the limit of %d ms", took.Milliseconds(), c.SlowMs)
	default:
		out.OK, out.Detail = true, "Status "+got
		if info.Redirects > 0 {
			out.Detail += " after " + plural(info.Redirects, "redirect")
		}
	}
	if out.OK && info.Cert != nil {
		if ok, detail := certVerdict(info.Cert, c, now); !ok {
			out.OK, out.Detail = false, detail
		} else if target.Scheme == "https" {
			out.Detail += ", " + strings.ToLower(detail[:1]) + detail[1:]
		}
	}
	return out
}

func runCert(ctx context.Context, c Check, now time.Time) Result {
	host, _, err := net.SplitHostPort(c.Target)
	if err != nil {
		return Result{Detail: "Invalid address"}
	}
	started := time.Now()
	dialer := netguard.TLSDialer(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS10, InsecureSkipVerify: true}) //nolint:gosec // inspected below
	conn, err := dialer.DialContext(ctx, "tcp", c.Target)
	if err != nil {
		return Result{Detail: shortError(err)}
	}
	defer conn.Close()
	info := &WebInfo{TLSMs: since(started)}
	info.Address, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
	if info.Cert = inspect(conn.(*tls.Conn).ConnectionState(), host, now, c.CertDays); info.Cert == nil {
		return Result{Detail: "No certificate presented", Web: info}
	}
	expires := info.Cert.NotAfter
	ok, detail := certVerdict(info.Cert, c, now)
	return Result{OK: ok, Detail: detail, CertExpires: &expires, Web: info}
}

func since(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(time.Since(t).Microseconds()) / 1000
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// hostPort is the host and port a website address connects to, for telling that a certificate
// check and a website check watch the same certificate.
func hostPort(c Check) string {
	switch c.Kind {
	case "tls":
		return strings.ToLower(c.Target)
	case "http":
		u, err := url.Parse(c.Target)
		if err != nil || u.Scheme != "https" {
			return ""
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		return strings.ToLower(net.JoinHostPort(u.Hostname(), port))
	}
	return ""
}

// sameTarget is how an address is compared, so that https://example.com and https://Example.com/
// count as one.
func sameTarget(c Check) string {
	t := strings.ToLower(strings.TrimSpace(c.Target))
	if c.Kind == "http" {
		if u, err := url.Parse(c.Target); err == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" {
			t = strings.ToLower(u.Scheme + "://" + u.Host)
		}
	}
	return t
}

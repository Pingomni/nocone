// Package sysconfig keeps settings for the whole installation that can be changed while it runs:
// sign-in providers and integrations. A value in the server's config file always wins.
package sysconfig

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/configbackup"
	"github.com/Pingomni/nocone/internal/secret"
)

// Kinds are the things that can be set up here.
var Kinds = []string{"ldap", "saml", "oidc", "oxidized", "syslog_tls"}

const (
	checkEvery = 10 * time.Second
	retryAfter = time.Minute
	testWithin = 15 * time.Second
)

// Settings is one service's settings, without its secret.
type Settings struct {
	Enabled bool `json:"enabled"`
	// LDAP.
	URL           string `json:"url,omitempty"`
	StartTLS      bool   `json:"start_tls,omitempty"`
	CAPEM         string `json:"ca_pem,omitempty"`
	BindDN        string `json:"bind_dn,omitempty"`
	BaseDN        string `json:"base_dn,omitempty"`
	UserFilter    string `json:"user_filter,omitempty"`
	AdminGroup    string `json:"admin_group,omitempty"`
	OperatorGroup string `json:"operator_group,omitempty"`
	// SAML.
	RootURL     string `json:"root_url,omitempty"`
	MetadataURL string `json:"metadata_url,omitempty"`
	MetadataXML string `json:"metadata_xml,omitempty"`
	CertPEM     string `json:"cert_pem,omitempty"`
	// OpenID Connect.
	Issuer      string `json:"issuer,omitempty"`
	ClientID    string `json:"client_id,omitempty"`
	RedirectURL string `json:"redirect_url,omitempty"`
	// Shared by the sign-in providers.
	Tenant string `json:"tenant,omitempty"`
	Role   string `json:"role,omitempty"`
	Label  string `json:"label,omitempty"`
}

// Input is settings as a form sends them. An empty Secret keeps the one stored, unless ClearSecret.
type Input struct {
	Settings
	Secret      string `json:"secret"`
	ClearSecret bool   `json:"clear_secret"`
}

// Status says what a service is doing on this server.
type Status struct {
	State string `json:"state"` // off, on, error or fixed (set in the config file)
	Error string `json:"error"`
}

// View is one service as the settings page shows it. The secret itself never leaves the server.
type View struct {
	Settings
	HasSecret bool   `json:"has_secret"`
	Status    Status `json:"status"`
}

// Hooks are how settings reach what uses them.
type Hooks struct {
	Auth        *auth.Service
	SetSAML     func(*auth.SAML)
	SetOIDC     func(*auth.OIDC)
	SetOxidized func(*configbackup.Store)
	// RunOxidized checks backups on a schedule, on the server that does such things.
	RunOxidized bool
	// Fixed lists what the config file sets.
	Fixed map[string]bool
}

// Reloader applies saved settings without a restart, here and on any other server.
type Reloader struct {
	pool  *pgxpool.Pool
	box   *secret.Box
	hooks Hooks
	nudge chan struct{}

	mu      sync.Mutex
	status  map[string]Status
	applied map[string]string
	failed  map[string]time.Time
	stopRun context.CancelFunc
}

// New creates a Reloader.
func New(pool *pgxpool.Pool, box *secret.Box, hooks Hooks) *Reloader {
	return &Reloader{pool: pool, box: box, hooks: hooks, nudge: make(chan struct{}, 1), status: map[string]Status{}, applied: map[string]string{}, failed: map[string]time.Time{}}
}

// Run keeps applying settings until ctx is cancelled.
func (r *Reloader) Run(ctx context.Context) {
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	for {
		r.Apply(ctx)
		select {
		case <-ctx.Done():
			r.mu.Lock()
			if r.stopRun != nil {
				r.stopRun()
			}
			r.mu.Unlock()
			return
		case <-ticker.C:
		case <-r.nudge:
		}
	}
}

// Nudge applies settings soon, rather than at the next check.
func (r *Reloader) Nudge() {
	select {
	case r.nudge <- struct{}{}:
	default:
	}
}

func (r *Reloader) read(ctx context.Context, kind string) (Settings, string, bool, error) {
	var s Settings
	var raw []byte
	var sealed []byte
	var enabled bool
	err := r.pool.QueryRow(ctx, `SELECT enabled, config, secret FROM installation_services WHERE kind = $1`, kind).Scan(&enabled, &raw, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, "", false, nil
	}
	if err != nil {
		return s, "", false, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, "", false, fmt.Errorf("stored %s settings: %w", kind, err)
	}
	s.Enabled = enabled
	plain := ""
	if len(sealed) > 0 {
		opened, err := r.box.Open(sealed, "installation:"+kind)
		if err != nil {
			return s, "", true, fmt.Errorf("the stored secret for %s can't be read: %w", kind, err)
		}
		plain = string(opened)
	}
	return s, plain, len(sealed) > 0, nil
}

// Apply brings every service into line with its settings. A service that failed is tried again later,
// and never takes the others down with it.
func (r *Reloader) Apply(ctx context.Context) {
	for _, kind := range Kinds {
		if kind == "syslog_tls" {
			continue // Its listener reads this itself.
		}
		if r.hooks.Fixed[kind] {
			r.setStatus(kind, Status{State: "fixed"})
			continue
		}
		settings, plain, _, err := r.read(ctx, kind)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("read system settings", "kind", kind, "error", err)
				r.setStatus(kind, Status{State: "error", Error: "Its settings couldn't be read."})
			}
			continue
		}
		raw, err := json.Marshal(settings)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(append(raw, plain...))
		hash := hex.EncodeToString(sum[:])
		r.mu.Lock()
		same := r.applied[kind] == hash
		retry := !r.failed[kind].IsZero() && time.Since(r.failed[kind]) >= retryAfter
		r.mu.Unlock()
		if same && !retry {
			continue
		}
		problem := r.applyOne(ctx, kind, settings, plain)
		r.mu.Lock()
		r.applied[kind] = hash
		if problem != nil {
			r.failed[kind] = time.Now()
		} else {
			delete(r.failed, kind)
		}
		r.mu.Unlock()
		switch {
		case problem != nil:
			slog.Warn("apply system settings", "kind", kind, "error", problem)
			r.setStatus(kind, Status{State: "error", Error: problem.Error()})
		case settings.Enabled:
			r.setStatus(kind, Status{State: "on"})
		default:
			r.setStatus(kind, Status{State: "off"})
		}
	}
}

func (r *Reloader) setStatus(kind string, s Status) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status[kind] = s
}

func (r *Reloader) applyOne(ctx context.Context, kind string, s Settings, plain string) error {
	switch kind {
	case "ldap":
		if !s.Enabled {
			r.hooks.Auth.UseLDAP(nil)
			return nil
		}
		directory, err := buildLDAP(r.hooks.Auth, s, plain)
		if err != nil {
			r.hooks.Auth.UseLDAP(nil)
			return err
		}
		r.hooks.Auth.UseLDAP(directory)
	case "saml":
		if !s.Enabled {
			r.hooks.SetSAML(nil)
			return nil
		}
		provider, err := buildSAML(ctx, r.hooks.Auth, s, plain)
		if err != nil {
			r.hooks.SetSAML(nil)
			return err
		}
		r.hooks.SetSAML(provider)
	case "oidc":
		if !s.Enabled {
			r.hooks.SetOIDC(nil)
			return nil
		}
		provider, err := buildOIDC(ctx, r.hooks.Auth, s, plain)
		if err != nil {
			r.hooks.SetOIDC(nil)
			return err
		}
		r.hooks.SetOIDC(provider)
	case "oxidized":
		r.mu.Lock()
		if r.stopRun != nil {
			r.stopRun()
			r.stopRun = nil
		}
		r.mu.Unlock()
		if !s.Enabled || s.URL == "" {
			r.hooks.SetOxidized(nil)
			return nil
		}
		store := configbackup.NewStore(r.pool, r.box, s.URL)
		r.hooks.SetOxidized(store)
		if r.hooks.RunOxidized {
			child, cancel := context.WithCancel(ctx)
			r.mu.Lock()
			r.stopRun = cancel
			r.mu.Unlock()
			go store.Run(child)
		}
	}
	return nil
}

func buildLDAP(svc *auth.Service, s Settings, plain string) (*auth.LDAP, error) {
	return auth.NewLDAP(svc, auth.LDAPConfig{
		URL: s.URL, StartTLS: s.StartTLS, CAPEM: s.CAPEM, BindDN: s.BindDN, BindPassword: plain, BaseDN: s.BaseDN, UserFilter: s.UserFilter,
		AdminGroup: s.AdminGroup, OperatorGroup: s.OperatorGroup, DefaultRole: s.Role, TenantName: s.Tenant,
	})
}

func buildSAML(ctx context.Context, svc *auth.Service, s Settings, plain string) (*auth.SAML, error) {
	limited, cancel := context.WithTimeout(ctx, testWithin)
	defer cancel()
	return auth.NewSAML(limited, svc, auth.SAMLConfig{
		RootURL: s.RootURL, IDPMetadataURL: s.MetadataURL, IDPMetadataXML: s.MetadataXML, CertPEM: s.CertPEM, KeyPEM: plain, TenantName: s.Tenant, DefaultRole: s.Role, Label: s.Label,
	})
}

func buildOIDC(ctx context.Context, svc *auth.Service, s Settings, plain string) (*auth.OIDC, error) {
	// Not given a short deadline: the provider keeps using this context to fetch signing keys later.
	return auth.NewOIDC(ctx, svc, auth.OIDCConfig{Issuer: s.Issuer, ClientID: s.ClientID, ClientSecret: plain, RedirectURL: s.RedirectURL, TenantName: s.Tenant, DefaultRole: s.Role, Label: s.Label})
}

func webAddress(text, label string, plainAllowed bool) error {
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" {
		return auth.FormError(label + " must be a full web address.")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" {
		if plainAllowed {
			return nil
		}
		if ip := net.ParseIP(parsed.Hostname()); (ip != nil && ip.IsLoopback()) || parsed.Hostname() == "localhost" {
			return nil
		}
		return auth.FormError(label + " must use https://, because sign-in depends on it.")
	}
	return auth.FormError(label + " must start with https://.")
}

// clean trims what was typed, and refuses what can't work. Saving something switched off needs less.
func clean(ctx context.Context, pool *pgxpool.Pool, kind string, in *Input) error {
	for _, field := range []*string{&in.URL, &in.BindDN, &in.BaseDN, &in.UserFilter, &in.AdminGroup, &in.OperatorGroup, &in.RootURL, &in.MetadataURL, &in.Issuer, &in.ClientID, &in.RedirectURL, &in.Tenant, &in.Role, &in.Label} {
		*field = strings.TrimSpace(*field)
	}
	if len(in.Label) > 128 {
		return auth.FormError("The button's text is too long.")
	}
	if kind == "ldap" || kind == "saml" || kind == "oidc" {
		if in.Tenant == "" {
			in.Tenant = "Default"
		}
		// An identity provider decides who may arrive, so nobody becomes an administrator just by arriving.
		// In a directory, membership of the administrators' group does that deliberately.
		allowed := []string{"", "viewer", "operator"}
		if kind == "ldap" || kind == "saml" {
			allowed = append(allowed, auth.LDAPRoleNone)
		}
		if !slices.Contains(allowed, in.Role) {
			return auth.FormError("Choose viewer or operator for new accounts.")
		}
		if in.Enabled {
			var exists bool
			if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE name = $1)`, in.Tenant).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return auth.FormError("There's no tenant called " + in.Tenant + ".")
			}
		}
	}
	if !in.Enabled {
		return nil
	}
	switch kind {
	case "ldap":
		if in.BaseDN == "" {
			return auth.FormError("Enter the base DN.")
		}
		if _, err := auth.NewLDAP(&auth.Service{}, auth.LDAPConfig{URL: in.URL, StartTLS: in.StartTLS, CAPEM: in.CAPEM, BaseDN: in.BaseDN, UserFilter: in.UserFilter, DefaultRole: in.Role}); err != nil {
			return auth.FormError(sentence(err))
		}
	case "saml":
		if err := webAddress(in.RootURL, "This server's address", false); err != nil {
			return err
		}
		if in.MetadataURL == "" && strings.TrimSpace(in.MetadataXML) == "" {
			return auth.FormError("Enter the identity provider's metadata address, or paste its metadata.")
		}
		if in.MetadataURL != "" {
			if err := webAddress(in.MetadataURL, "The metadata address", false); err != nil {
				return err
			}
		}
	case "oidc":
		if err := webAddress(in.Issuer, "The issuer", false); err != nil {
			return err
		}
		if err := webAddress(in.RedirectURL, "The redirect address", false); err != nil {
			return err
		}
		if in.ClientID == "" {
			return auth.FormError("Enter the client ID.")
		}
	case "oxidized":
		if err := webAddress(in.URL, "The Oxidized address", true); err != nil {
			return err
		}
	}
	return nil
}

func sentence(err error) string {
	text := err.Error()
	if text == "" {
		return "That didn't work."
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

// newSigningIdentity makes the certificate SAML signs with, so that nobody has to run a command for it.
func newSigningIdentity(host string) (certPEM, keyPEM string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})), nil
}

// resolve fills in what the form left to the server: a stored secret, and a SAML identity.
func (r *Reloader) resolve(ctx context.Context, kind string, in *Input) (string, error) {
	stored, plain, _, err := r.read(ctx, kind)
	if err != nil {
		return "", err
	}
	secretText := in.Secret
	if secretText == "" && !in.ClearSecret {
		secretText = plain
	}
	switch kind {
	case "saml":
		if in.CertPEM == "" {
			in.CertPEM = stored.CertPEM
		}
		if in.Enabled && (in.CertPEM == "" || secretText == "") {
			parsed, _ := url.Parse(in.RootURL)
			host := "nocone"
			if parsed != nil && parsed.Hostname() != "" {
				host = parsed.Hostname()
			}
			if in.CertPEM, secretText, err = newSigningIdentity(host); err != nil {
				return "", err
			}
		}
	case "syslog_tls":
		if in.CertPEM == "" {
			in.CertPEM = stored.CertPEM
		}
		if in.CertPEM != "" || secretText != "" {
			if _, err := tls.X509KeyPair([]byte(in.CertPEM), []byte(secretText)); err != nil {
				return "", auth.FormError("That certificate and private key don't work together.")
			}
		}
	}
	return secretText, nil
}

// Save stores settings, encrypting the secret, and returns which way the change went for the record.
func (r *Reloader) Save(ctx context.Context, kind string, in Input) error {
	if !slices.Contains(Kinds, kind) {
		return auth.FormError("Unknown setting.")
	}
	if r.hooks.Fixed[kind] {
		return auth.FormError("The server's config file sets this. Remove it there to manage it here.")
	}
	if err := clean(ctx, r.pool, kind, &in); err != nil {
		return err
	}
	secretText, err := r.resolve(ctx, kind, &in)
	if err != nil {
		return err
	}
	if kind == "syslog_tls" {
		in.Enabled = in.CertPEM != ""
	}
	var sealed []byte
	if secretText != "" {
		if sealed, err = r.box.Seal([]byte(secretText), "installation:"+kind); err != nil {
			return err
		}
	}
	stored := in.Settings
	stored.Enabled = false
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if _, err := r.pool.Exec(ctx, `INSERT INTO installation_services (kind, enabled, config, secret) VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind) DO UPDATE SET enabled = $2, config = $3, secret = $4, updated_at = now()`, kind, in.Enabled, raw, sealed); err != nil {
		return err
	}
	r.Nudge()
	return nil
}

// Test tries settings without saving them, and says what happened.
func (r *Reloader) Test(ctx context.Context, kind string, in Input) (string, error) {
	if !slices.Contains(Kinds, kind) || kind == "syslog_tls" {
		return "", auth.FormError("That can't be tested here.")
	}
	in.Enabled = true
	if err := clean(ctx, r.pool, kind, &in); err != nil {
		return "", err
	}
	secretText, err := r.resolve(ctx, kind, &in)
	if err != nil {
		return "", err
	}
	limited, cancel := context.WithTimeout(ctx, testWithin)
	defer cancel()
	switch kind {
	case "ldap":
		directory, err := buildLDAP(r.hooks.Auth, in.Settings, secretText)
		if err != nil {
			return "", auth.FormError(sentence(err))
		}
		if err := directory.Check(); err != nil {
			return "", auth.FormError("The directory refused or didn't answer: " + err.Error())
		}
		if in.BindDN == "" {
			return "Connected to the directory anonymously.", nil
		}
		return "Connected to the directory and signed in as " + in.BindDN + ".", nil
	case "saml":
		provider, err := buildSAML(limited, r.hooks.Auth, in.Settings, secretText)
		if err != nil {
			return "", auth.FormError(sentence(err))
		}
		info := provider.Info()
		if info.CertExpires != nil && info.CertExpires.Before(time.Now()) {
			return "", auth.FormError("The metadata's signing certificate expired on " + info.CertExpires.Format("2 January 2006") + ".")
		}
		message := "The metadata of " + info.EntityID + " is usable."
		if info.CertExpires != nil {
			message += " Its signing certificate is valid until " + info.CertExpires.Format("2 January 2006") + "."
		}
		return message + " Turn it on, then sign in once to confirm.", nil
	case "oidc":
		if _, err := auth.NewOIDC(limited, r.hooks.Auth, auth.OIDCConfig{Issuer: in.Issuer, ClientID: in.ClientID, ClientSecret: secretText, RedirectURL: in.RedirectURL, DefaultRole: in.Role}); err != nil {
			return "", auth.FormError(sentence(err))
		}
		return "Found the identity provider. Try signing in to confirm the client ID and secret, which can only be checked then.", nil
	case "oxidized":
		req, err := http.NewRequestWithContext(limited, http.MethodGet, strings.TrimRight(in.URL, "/")+"/nodes.json", nil)
		if err != nil {
			return "", auth.FormError("That address isn't usable.")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", auth.FormError("Oxidized didn't answer: " + err.Error())
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return "", auth.FormError(fmt.Sprintf("Oxidized answered with status %d.", res.StatusCode))
		}
		var nodes []json.RawMessage
		if err := json.NewDecoder(res.Body).Decode(&nodes); err != nil {
			return "", auth.FormError("Something answered, but it doesn't look like Oxidized.")
		}
		return fmt.Sprintf("Connected. Oxidized knows %d devices.", len(nodes)), nil
	}
	return "", nil
}

// Views returns what the settings page shows. Secrets stay here: only whether there is one.
func (r *Reloader) Views(ctx context.Context) (map[string]View, error) {
	out := map[string]View{}
	for _, kind := range Kinds {
		settings, _, hasSecret, err := r.read(ctx, kind)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		status, known := r.status[kind]
		r.mu.Unlock()
		if !known {
			status = Status{State: "off"}
			if settings.Enabled {
				status.State = "on"
			}
		}
		if r.hooks.Fixed[kind] {
			status = Status{State: "fixed"}
		}
		out[kind] = View{Settings: settings, HasSecret: hasSecret, Status: status}
	}
	return out, nil
}

// SyslogTLS loads the certificate for syslog over TLS, and a version that changes when it does.
func SyslogTLS(ctx context.Context, pool *pgxpool.Pool, box *secret.Box) (*tls.Config, string, error) {
	r := &Reloader{pool: pool, box: box}
	settings, plain, _, err := r.read(ctx, "syslog_tls")
	if err != nil {
		return nil, "", err
	}
	if settings.CertPEM == "" || plain == "" {
		return nil, "", errors.New("syslog over TLS needs a certificate and private key")
	}
	pair, err := tls.X509KeyPair([]byte(settings.CertPEM), []byte(plain))
	if err != nil {
		return nil, "", fmt.Errorf("syslog over TLS certificate: %w", err)
	}
	sum := sha256.Sum256([]byte(settings.CertPEM + plain))
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, hex.EncodeToString(sum[:8]), nil
}

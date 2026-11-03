// Package config loads and validates process settings from the environment.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all process settings. It is validated once at startup.
type Config struct {
	DatabaseURL     string
	Listen          string
	VictoriaURL     string
	SecretKey       []byte
	CookieSecure    bool
	SessionIdle     time.Duration
	SessionAbsolute time.Duration
	// TrustedProxies are the load balancers whose X-Forwarded-For header can be believed.
	TrustedProxies  []netip.Prefix
	TLSCert, TLSKey string
	// MetricsToken protects the Prometheus endpoint. Empty leaves the endpoint off.
	MetricsToken string
	// Listen addresses for receiving from devices. Empty leaves a listener off.
	SyslogUDP, SyslogTCP, SyslogTLS, TrapListen string
	// Roles chooses what this instance runs, so that busy parts can run on their own servers.
	Roles map[string]bool
	// OIDC is set when single sign-on is configured.
	OIDCIssuer, OIDCClientID, OIDCClientSecret, OIDCRedirectURL, OIDCTenant, OIDCRole, OIDCLabel string
}

// Load reads settings from the environment and reports every problem at once.
func Load() (Config, error) {
	cfg := Config{
		DatabaseURL:     os.Getenv("NOCONE_DATABASE_URL"),
		Listen:          envOr("NOCONE_LISTEN", "127.0.0.1:8080"),
		VictoriaURL:     strings.TrimRight(envOr("NOCONE_VM_URL", "http://127.0.0.1:8428"), "/"),
		SessionIdle:     12 * time.Hour,
		SessionAbsolute: 7 * 24 * time.Hour,
	}
	var errs []error
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("NOCONE_DATABASE_URL is required"))
	}
	cfg.TLSCert = os.Getenv("NOCONE_TLS_CERT")
	cfg.TLSKey = os.Getenv("NOCONE_TLS_KEY")
	cfg.MetricsToken = os.Getenv("NOCONE_METRICS_TOKEN")
	cfg.SyslogUDP = os.Getenv("NOCONE_SYSLOG_UDP")
	cfg.SyslogTCP = os.Getenv("NOCONE_SYSLOG_TCP")
	cfg.SyslogTLS = os.Getenv("NOCONE_SYSLOG_TLS")
	cfg.TrapListen = os.Getenv("NOCONE_TRAP_LISTEN")
	if cfg.SyslogTLS != "" && cfg.TLSCert == "" {
		errs = append(errs, errors.New("NOCONE_SYSLOG_TLS needs NOCONE_TLS_CERT and NOCONE_TLS_KEY"))
	}
	cfg.OIDCIssuer = os.Getenv("NOCONE_OIDC_ISSUER")
	cfg.OIDCClientID = os.Getenv("NOCONE_OIDC_CLIENT_ID")
	cfg.OIDCClientSecret = os.Getenv("NOCONE_OIDC_CLIENT_SECRET")
	cfg.OIDCRedirectURL = os.Getenv("NOCONE_OIDC_REDIRECT_URL")
	cfg.OIDCTenant = envOr("NOCONE_OIDC_TENANT", "Default")
	cfg.OIDCRole = os.Getenv("NOCONE_OIDC_ROLE")
	cfg.OIDCLabel = os.Getenv("NOCONE_OIDC_LABEL")
	if cfg.OIDCIssuer != "" && (cfg.OIDCClientID == "" || cfg.OIDCRedirectURL == "") {
		errs = append(errs, errors.New("NOCONE_OIDC_ISSUER also needs NOCONE_OIDC_CLIENT_ID and NOCONE_OIDC_REDIRECT_URL"))
	}
	cfg.Roles = map[string]bool{}
	known := map[string]bool{"api": true, "poller": true, "alerts": true, "ingest": true, "checks": true}
	for _, role := range strings.Split(envOr("NOCONE_ROLES", "api,poller,alerts,ingest,checks"), ",") {
		role = strings.TrimSpace(role)
		if !known[role] {
			errs = append(errs, fmt.Errorf("NOCONE_ROLES: unknown role %q", role))
		}
		cfg.Roles[role] = true
	}
	if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
		errs = append(errs, errors.New("NOCONE_TLS_CERT and NOCONE_TLS_KEY must be set together"))
	}
	for _, item := range strings.FieldsFunc(os.Getenv("NOCONE_TRUSTED_PROXIES"), func(r rune) bool { return r == ',' || r == ' ' }) {
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			addr, addrErr := netip.ParseAddr(item)
			if addrErr != nil {
				errs = append(errs, fmt.Errorf("NOCONE_TRUSTED_PROXIES: %q is not an address or CIDR", item))
				continue
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
	}
	secure, err := strconv.ParseBool(envOr("NOCONE_COOKIE_SECURE", "true"))
	if err != nil {
		errs = append(errs, fmt.Errorf("NOCONE_COOKIE_SECURE: %w", err))
	}
	cfg.CookieSecure = secure
	key, err := loadKey()
	if err != nil {
		errs = append(errs, err)
	}
	cfg.SecretKey = key
	return cfg, errors.Join(errs...)
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// loadKey reads the 32-byte key that encrypts device credentials. It lives outside the database.
func loadKey() ([]byte, error) {
	encoded := os.Getenv("NOCONE_SECRET_KEY")
	if path := os.Getenv("NOCONE_SECRET_KEY_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("NOCONE_SECRET_KEY_FILE: %w", err)
		}
		encoded = string(data)
	}
	if encoded == "" {
		return nil, errors.New("NOCONE_SECRET_KEY or NOCONE_SECRET_KEY_FILE is required")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("secret key is not valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("secret key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// settings is every setting a file can hold. An unknown name in a file is refused, because a
// misspelt one would otherwise be silently ignored and could, for instance, leave a safeguard off.
var settings = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`
		DATABASE_URL VM_URL LISTEN COOKIE_SECURE TRUSTED_PROXIES ROLES METRICS_TOKEN TLS_CERT TLS_KEY
		SECRET_KEY_FILE VAULT_ADDR VAULT_TOKEN_FILE VAULT_KEY_PATH
		SYSLOG_UDP SYSLOG_TCP SYSLOG_TLS TRAP_LISTEN FLOW_LISTEN METRIC_SPOOL METRIC_SPOOL_MB
		LDAP_URL LDAP_STARTTLS LDAP_CA_FILE LDAP_BIND_DN LDAP_BIND_PASSWORD_FILE LDAP_BASE_DN LDAP_USER_FILTER LDAP_ADMIN_GROUP LDAP_OPERATOR_GROUP LDAP_ROLE LDAP_TENANT
		SAML_ROOT_URL SAML_METADATA_URL SAML_METADATA_FILE SAML_CERT SAML_KEY SAML_TENANT SAML_ROLE SAML_LABEL
		OIDC_ISSUER OIDC_CLIENT_ID OIDC_CLIENT_SECRET OIDC_REDIRECT_URL OIDC_TENANT OIDC_ROLE OIDC_LABEL
		OTLP_ENDPOINT OXIDIZED_URL LOGS_URL GNMI_CA_FILE GNMI_SKIP_VERIFY`) {
		settings[name] = true
	}
}

// applyFile reads YAML settings, named as the environment variables are without NOCONE_ and in
// lower case. The environment wins, so that one setting can be overridden without editing the file.
func applyFile(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("NOCONE_CONFIG_FILE: %w", err)
	}
	var values map[string]any
	if err := yaml.Unmarshal(data, &values); err != nil {
		return fmt.Errorf("NOCONE_CONFIG_FILE: %w", err)
	}
	var errs []error
	for name, value := range values {
		key := strings.ToUpper(name)
		if !settings[key] {
			errs = append(errs, fmt.Errorf("NOCONE_CONFIG_FILE: unknown setting %q", name))
			continue
		}
		switch value.(type) {
		case string, bool, int:
		default:
			errs = append(errs, fmt.Errorf("NOCONE_CONFIG_FILE: %s must be a single value", name))
			continue
		}
		if _, set := os.LookupEnv("NOCONE_" + key); !set {
			if err := os.Setenv("NOCONE_"+key, fmt.Sprint(value)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// readVaultKey fetches the encryption key from HashiCorp Vault or OpenBao's KV version 2 store, so
// it needn't be on the server's disk. It's read at startup, which needs the secret store to be up.
func readVaultKey(address, tokenFile, path string) (string, error) {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" {
		return "", errors.New("NOCONE_VAULT_ADDR is not a valid address")
	}
	if base.Scheme != "https" && base.Hostname() != "127.0.0.1" {
		return "", errors.New("NOCONE_VAULT_ADDR must use https, because the encryption key passes over this link")
	}
	if tokenFile == "" || path == "" {
		return "", errors.New("NOCONE_VAULT_ADDR also needs NOCONE_VAULT_TOKEN_FILE and NOCONE_VAULT_KEY_PATH, such as secret/data/nocone")
	}
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return "", fmt.Errorf("NOCONE_VAULT_TOKEN_FILE: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(address, "/")+"/v1/"+strings.TrimLeft(path, "/"), nil)
	if err != nil {
		return "", errors.New("NOCONE_VAULT_KEY_PATH is not valid")
	}
	req.Header.Set("X-Vault-Token", strings.TrimSpace(string(token)))
	// The token goes with the request, and the answer becomes the encryption key, so a redirect may
	// not lead away from the address that was checked above.
	client := &http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("the secret store redirected too many times")
		}
		if next.URL.Scheme != base.Scheme || next.URL.Host != base.Host {
			return errors.New("the secret store redirected to a different address")
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("reach the secret store: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the secret store answered with status %d", res.StatusCode)
	}
	var body struct {
		Data struct {
			Data struct {
				Key string `json:"key"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("read the secret store's answer: %w", err)
	}
	if body.Data.Data.Key == "" {
		return "", errors.New(`the secret store's entry has no field called "key"`)
	}
	return body.Data.Data.Key, nil
}

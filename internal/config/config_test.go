package config

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func base(t *testing.T) {
	t.Helper()
	t.Setenv("NOCONE_DATABASE_URL", "postgres://x")
	t.Setenv("NOCONE_VM_URL", "http://vm")
	t.Setenv("NOCONE_SECRET_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	for _, name := range []string{"NOCONE_LISTEN", "NOCONE_VAULT_ADDR", "NOCONE_CONFIG_FILE", "NOCONE_SECRET_KEY_FILE", "NOCONE_FLOW_LISTEN"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func write(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestConfigFile(t *testing.T) {
	base(t)
	t.Setenv("NOCONE_CONFIG_FILE", write(t, "listen: 127.0.0.1:9999\nflow_listen: 127.0.0.1:2055\n"))
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.FlowListen != "127.0.0.1:2055" {
		t.Fatalf("%+v", cfg)
	}
	os.Unsetenv("NOCONE_FLOW_LISTEN")
	t.Setenv("NOCONE_LISTEN", "127.0.0.1:1111")
	if cfg, err = Load(); err != nil || cfg.Listen != "127.0.0.1:1111" {
		t.Fatalf("the environment should win: %q %v", cfg.Listen, err)
	}
}

func TestLogStoreIsTheBundledOneUnlessToldOtherwise(t *testing.T) {
	base(t)
	bundled := BundledLogStore
	t.Cleanup(func() { BundledLogStore = bundled })
	load := func(setting string) string {
		t.Helper()
		t.Setenv("NOCONE_LOGS_URL", setting)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.LogsURL
	}
	// A container or a build from source has no bundled store, and keeps syslog in PostgreSQL.
	BundledLogStore = filepath.Join(t.TempDir(), "missing")
	if got := load(""); got != "" {
		t.Fatalf("without a bundled store: %q", got)
	}
	if got := load("http://logs.example:9428/"); got != "http://logs.example:9428" {
		t.Fatalf("a named store: %q", got)
	}
	// A package brings one, and it is used without any setting.
	BundledLogStore = write(t, "")
	if got := load(""); got != BundledLogsURL {
		t.Fatalf("with a bundled store: %q", got)
	}
	if got := load("http://logs.example:9428"); got != "http://logs.example:9428" {
		t.Fatalf("a named store beside a bundled one: %q", got)
	}
	for _, off := range []string{"off", "OFF", " postgres "} {
		if got := load(off); got != "" {
			t.Fatalf("%q should keep syslog in PostgreSQL, got %q", off, got)
		}
	}
}

func TestConfigFileRefusesMistakes(t *testing.T) {
	for name, content := range map[string]string{
		"misspelt":            "lisen: 127.0.0.1:1\n",
		"secret kept in file": "secret_key: abc\n",
		"not a value":         "listen: [a, b]\n",
		"not yaml":            "::: {",
	} {
		t.Run(name, func(t *testing.T) {
			base(t)
			t.Setenv("NOCONE_CONFIG_FILE", write(t, content))
			if _, err := Load(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	base(t)
	t.Setenv("NOCONE_CONFIG_FILE", "/nonexistent/file")
	if _, err := Load(); err == nil {
		t.Fatal("a missing file was accepted")
	}
}

func TestKeyFromVault(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	var token, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, path = r.Header.Get("X-Vault-Token"), r.URL.Path
		if token != "s.lab" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"data":{"key":"` + key + `"},"metadata":{"version":1}}}`))
	}))
	defer srv.Close()
	base(t)
	os.Unsetenv("NOCONE_SECRET_KEY")
	t.Setenv("NOCONE_VAULT_ADDR", srv.URL)
	t.Setenv("NOCONE_VAULT_TOKEN_FILE", write(t, "s.lab\n"))
	t.Setenv("NOCONE_VAULT_KEY_PATH", "secret/data/nocone")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.SecretKey) != strings.Repeat("k", 32) || path != "/v1/secret/data/nocone" {
		t.Fatalf("%q %s", cfg.SecretKey, path)
	}
	t.Setenv("NOCONE_VAULT_TOKEN_FILE", write(t, "s.wrong"))
	if _, err := Load(); err == nil {
		t.Fatal("a refused token gave a key")
	}
	t.Setenv("NOCONE_VAULT_ADDR", "http://vault.example.com")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("plain http to another host: %v", err)
	}
}

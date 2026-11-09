package config

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// The secret store's token isn't sent on to wherever a redirect points.
func TestVaultRedirectStaysOnTheAddress(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = leaked || r.Header.Get("X-Vault-Token") != ""
		_, _ = w.Write([]byte(`{"data":{"data":{"key":"QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE="}}}`))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	base(t)
	os.Unsetenv("NOCONE_SECRET_KEY")
	t.Setenv("NOCONE_VAULT_ADDR", srv.URL)
	t.Setenv("NOCONE_VAULT_TOKEN_FILE", write(t, "s.lab\n"))
	t.Setenv("NOCONE_VAULT_KEY_PATH", "secret/data/nocone")
	if _, err := Load(); err == nil {
		t.Fatal("followed a redirect to another server")
	}
	if leaked {
		t.Fatal("the token reached another server")
	}
}

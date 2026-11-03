package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// fakeProvider is a minimal OpenID Connect provider, so the real client code runs end to end.
type fakeProvider struct {
	srv     *httptest.Server
	key     *rsa.PrivateKey
	subject string
	name    string
	nonce   string
	issuer  string // what tokens claim, to test rejection
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{key: key, subject: "abc-123", name: "sso.person"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/auth", "token_endpoint": p.srv.URL + "/token",
			"jwks_uri": p.srv.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, nil)
		if err != nil {
			t.Error(err)
			return
		}
		issuer := p.issuer
		if issuer == "" {
			issuer = p.srv.URL
		}
		raw, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": issuer, "sub": p.subject, "aud": "client-id", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
			"nonce": p.nonce, "preferred_username": p.name, "name": "SSO Person",
		}).Serialize()
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": raw})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func TestOIDCSignIn(t *testing.T) {
	svc, pool := testService(t)
	ctx := context.Background()
	p := newFakeProvider(t)
	o, err := NewOIDC(ctx, svc, OIDCConfig{Issuer: p.srv.URL, ClientID: "client-id", ClientSecret: "s", RedirectURL: "https://nocone/cb", TenantName: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	redirect, state, nonce, err := o.Start()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(redirect)
	if err != nil || u.Query().Get("state") != state || u.Query().Get("nonce") != nonce {
		t.Fatalf("redirect %s", redirect)
	}
	p.nonce = nonce
	user, session, err := o.Finish(ctx, "code", nonce, client)
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "sso.person" || user.Role != "viewer" {
		t.Fatalf("new user %+v", user)
	}
	if _, err := svc.Authenticate(ctx, session); err != nil {
		t.Fatal(err)
	}
	// Signing in again finds the same account, even after the name changes at the provider.
	p.name = "renamed"
	again, _, err := o.Finish(ctx, "code", nonce, client)
	if err != nil || again.ID != user.ID {
		t.Fatalf("second sign-in %+v %v", again, err)
	}

	// A token for a different nonce or a different issuer is refused.
	if _, _, err := o.Finish(ctx, "code", "other-nonce", client); err == nil {
		t.Fatal("wrong nonce accepted")
	}
	p.issuer = "https://evil.example"
	if _, _, err := o.Finish(ctx, "code", nonce, client); err == nil {
		t.Fatal("wrong issuer accepted")
	}
	p.issuer = ""

	// A provider user named like a local admin must not get that account.
	p.subject, p.name = "attacker", "admin"
	if _, _, err := o.Finish(ctx, "code", nonce, client); !errors.Is(err, ErrSSOConflict) {
		t.Fatalf("takeover by name: %v", err)
	}

	// Disabling a linked account keeps it out.
	p.subject, p.name = "abc-123", "sso.person"
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.Finish(ctx, "code", nonce, client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled account signed in: %v", err)
	}

	// An SSO account has no usable password.
	if _, err := pool.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Login(ctx, "sso.person", "", client); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("empty password: %v", err)
	}
}

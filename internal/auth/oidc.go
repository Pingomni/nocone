package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/Pingomni/nocone/internal/db"
)

// OIDCConfig describes a single sign-on provider.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret, RedirectURL string
	TenantName                                  string // new accounts join this tenant
	DefaultRole                                 string // and get this role, viewer unless set
	Label                                       string // the sign-in button's text
}

// OIDC signs users in through an identity provider.
type OIDC struct {
	svc      *Service
	cfg      OIDCConfig
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth    oauth2.Config
}

// NewOIDC contacts the provider for its settings.
func NewOIDC(ctx context.Context, svc *Service, cfg OIDCConfig) (*OIDC, error) {
	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("reach identity provider: %w", err)
	}
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = "viewer"
	}
	if !validRole(cfg.DefaultRole) {
		return nil, fmt.Errorf("unknown default role %q", cfg.DefaultRole)
	}
	if cfg.Label == "" {
		cfg.Label = "Sign in with single sign-on"
	}
	return &OIDC{
		svc: svc, cfg: cfg, provider: provider,
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		oauth: oauth2.Config{
			ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, RedirectURL: cfg.RedirectURL,
			Endpoint: provider.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile", "email"},
		},
	}, nil
}

// Label is the sign-in button's text.
func (o *OIDC) Label() string { return o.cfg.Label }

// Start returns where to send the browser, and the state and nonce to remember in a cookie.
func (o *OIDC) Start() (redirect, state, nonce string, err error) {
	if state, err = randomValue(); err != nil {
		return "", "", "", err
	}
	if nonce, err = randomValue(); err != nil {
		return "", "", "", err
	}
	return o.oauth.AuthCodeURL(state, oidc.Nonce(nonce)), state, nonce, nil
}

func randomValue() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ErrSSOConflict means an existing local account has the same username. Linking it automatically
// would let whoever controls that name at the provider take over the account.
var ErrSSOConflict = errors.New("a local account already has this username")

var safeName = regexp.MustCompile(`[^a-z0-9._@-]`)

// Finish exchanges the provider's code, checks the token and signs the user in.
func (o *OIDC) Finish(ctx context.Context, code, nonce string, client Client) (User, string, error) {
	token, err := o.oauth.Exchange(ctx, code)
	if err != nil {
		return User{}, "", fmt.Errorf("exchange code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return User{}, "", errors.New("provider returned no ID token")
	}
	idToken, err := o.verifier.Verify(ctx, raw)
	if err != nil {
		return User{}, "", fmt.Errorf("verify ID token: %w", err)
	}
	if idToken.Nonce != nonce {
		return User{}, "", errors.New("ID token nonce doesn't match")
	}
	var claims struct {
		Username string `json:"preferred_username"`
		Email    string `json:"email"`
		Name     string `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return User{}, "", fmt.Errorf("read claims: %w", err)
	}
	subject := o.cfg.Issuer + "|" + idToken.Subject
	user, err := o.findOrCreate(ctx, subject, claims.Username, claims.Email, claims.Name, client)
	if err != nil {
		return User{}, "", err
	}
	session, err := o.svc.startSession(ctx, user, client, "sso")
	if err != nil {
		return User{}, "", err
	}
	return user, session, nil
}

func (o *OIDC) findOrCreate(ctx context.Context, subject, username, email, name string, client Client) (User, error) {
	var user User
	err := o.svc.pool.QueryRow(ctx, `
		SELECT id::text, tenant_id::text, username, display_name, role FROM users WHERE oidc_subject = $1 AND disabled_at IS NULL`, subject).
		Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("find account: %w", err)
	}
	// A linked but disabled account must stay out, rather than be recreated.
	var disabled bool
	if err := o.svc.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE oidc_subject = $1)`, subject).Scan(&disabled); err != nil {
		return User{}, err
	}
	if disabled {
		return User{}, ErrInvalidCredentials
	}
	chosen := strings.TrimSpace(username)
	if chosen == "" {
		chosen = email
	}
	chosen = safeName.ReplaceAllString(NormalizeUsername(chosen), "")
	if chosen == "" || len(chosen) > maxUsernameLen {
		return User{}, errors.New("the identity provider gave no usable username")
	}
	// Nobody can use a password on this account: the hash is of a discarded random value.
	unusable, err := randomValue()
	if err != nil {
		return User{}, err
	}
	hash, err := HashPassword(unusable)
	if err != nil {
		return User{}, err
	}
	var tenantID string
	if err := o.svc.pool.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name = $1`, o.cfg.TenantName).Scan(&tenantID); err != nil {
		return User{}, fmt.Errorf("find tenant %q: %w", o.cfg.TenantName, err)
	}
	err = db.InTenant(ctx, o.svc.pool, tenantID, func(tx pgx.Tx) error {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username = $1)`, chosen).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return ErrSSOConflict
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, display_name, password_hash, role, oidc_subject) VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING id::text, tenant_id::text, username, display_name, role`, tenantID, chosen, truncate(name, 128), hash, o.cfg.DefaultRole, subject).
			Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Role)
		if err != nil {
			return err
		}
		return Audit(ctx, tx, tenantID, user.ID, user.Username, "user.create", user.Username, client.IP, map[string]any{"role": user.Role, "source": "sso"})
	})
	return user, err
}

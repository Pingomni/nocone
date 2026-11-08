package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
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
		Verified *bool  `json:"email_verified"`
		Name     string `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return User{}, "", fmt.Errorf("read claims: %w", err)
	}
	// An address the provider hasn't verified may belong to someone else, and can link an account
	// prepared for them, so it's only used when the provider says it checked it.
	if claims.Verified == nil || !*claims.Verified {
		claims.Email = ""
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
	return o.svc.provisionExternal(ctx, externalProfile{
		Tenant: o.cfg.TenantName, Subject: subject, Username: username, Email: email, Name: name, Role: o.cfg.DefaultRole, Source: "sso",
	}, client)
}

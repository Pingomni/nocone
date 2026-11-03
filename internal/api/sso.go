package api

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/Pingomni/nocone/internal/auth"
)

// UseOIDC turns on single sign-on.
func (s *Server) UseOIDC(o *auth.OIDC) { s.oidc = o }

func (s *Server) handleAuthOptions(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"sso": false}
	if s.oidc != nil {
		out = map[string]any{"sso": true, "label": s.oidc.Label()}
	}
	writeJSON(w, http.StatusOK, out)
}

const oidcCookie = "nocone_oidc"

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeError(w, http.StatusNotFound, "Single sign-on isn't set up.")
		return
	}
	redirect, state, nonce, err := s.oidc.Start()
	if err != nil {
		slog.Error("start sso", "error", err)
		writeError(w, http.StatusInternalServerError, "Sign-in is unavailable. Try again shortly.")
		return
	}
	// Lax, unlike the session cookie, because the provider's redirect back is a cross-site navigation.
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: state + "." + nonce, Path: "/api/v1/auth/oidc", MaxAge: 600, HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	failed := func(message string) {
		http.Redirect(w, r, "/?sso_error="+url.QueryEscape(message), http.StatusFound)
	}
	if s.oidc == nil {
		writeError(w, http.StatusNotFound, "Single sign-on isn't set up.")
		return
	}
	cookie, err := r.Cookie(oidcCookie)
	if err != nil {
		failed("Sign-in timed out. Try again.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Path: "/api/v1/auth/oidc", MaxAge: -1, HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
	state, nonce, ok := strings.Cut(cookie.Value, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(state), []byte(r.URL.Query().Get("state"))) != 1 {
		failed("Sign-in couldn't be verified. Try again.")
		return
	}
	if r.URL.Query().Get("error") != "" {
		failed("The identity provider refused the sign-in.")
		return
	}
	_, token, err := s.oidc.Finish(r.Context(), r.URL.Query().Get("code"), nonce, clientOf(r))
	switch {
	case errors.Is(err, auth.ErrSSOConflict):
		failed("A local account already uses this username. Ask an administrator to resolve it.")
	case errors.Is(err, auth.ErrInvalidCredentials):
		failed("This account is disabled.")
	case err != nil:
		slog.Error("finish sso", "error", err)
		failed("Sign-in failed. Try again, or ask an administrator.")
	default:
		s.setSessionCookie(w, token, 7*24*3600)
		http.Redirect(w, r, "/", http.StatusFound)
	}
}

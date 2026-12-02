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

// UseSAML turns on SAML single sign-on.
func (s *Server) UseSAML(m *auth.SAML) { s.saml.Store(m) }

// UseOIDC turns on single sign-on.
func (s *Server) UseOIDC(o *auth.OIDC) { s.oidc.Store(o) }

func (s *Server) handleAuthOptions(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"sso": false}
	if m := s.saml.Load(); m != nil {
		out = map[string]any{"sso": true, "label": m.Label(), "url": "/api/v1/auth/saml/start"}
	} else if o := s.oidc.Load(); o != nil {
		out = map[string]any{"sso": true, "label": o.Label(), "url": "/api/v1/auth/oidc/start"}
	}
	writeJSON(w, http.StatusOK, out)
}

const oidcCookie = "nocone_oidc"

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	oidc := s.oidc.Load()
	if oidc == nil {
		writeError(w, http.StatusNotFound, "Single sign-on isn't set up.")
		return
	}
	redirect, state, nonce, err := oidc.Start()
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
	oidc := s.oidc.Load()
	if oidc == nil {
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
	// An empty state would match an empty query parameter, so a planted cookie could pass.
	if !ok || state == "" || nonce == "" || subtle.ConstantTimeCompare([]byte(state), []byte(r.URL.Query().Get("state"))) != 1 {
		failed("Sign-in couldn't be verified. Try again.")
		return
	}
	if r.URL.Query().Get("error") != "" {
		failed("The identity provider refused the sign-in.")
		return
	}
	_, token, err := oidc.Finish(r.Context(), r.URL.Query().Get("code"), nonce, clientOf(r))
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

const samlCookie = "nocone_saml"

func (s *Server) handleSAMLMetadata(w http.ResponseWriter, _ *http.Request) {
	saml := s.saml.Load()
	if saml == nil {
		writeError(w, http.StatusNotFound, "SAML isn't set up.")
		return
	}
	data, err := saml.Metadata()
	if err != nil {
		slog.Error("saml metadata", "error", err)
		writeError(w, http.StatusInternalServerError, "Couldn't build the metadata.")
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	if _, err := w.Write(data); err != nil {
		slog.Debug("write saml metadata", "error", err)
	}
}

func (s *Server) handleSAMLStart(w http.ResponseWriter, r *http.Request) {
	saml := s.saml.Load()
	if saml == nil {
		writeError(w, http.StatusNotFound, "SAML isn't set up.")
		return
	}
	redirect, requestID, err := saml.Start(r.Context())
	if err != nil {
		slog.Error("start saml", "error", err)
		writeError(w, http.StatusInternalServerError, "Sign-in is unavailable. Try again shortly.")
		return
	}
	http.SetCookie(w, s.samlRequestCookie(requestID, 600))
	http.Redirect(w, r, redirect, http.StatusFound)
}

// samlRequestCookie has to travel on the provider's cross-site POST, which needs SameSite=None and
// so Secure. SAML therefore needs HTTPS. It holds only the request ID, which is useless elsewhere.
func (s *Server) samlRequestCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: samlCookie, Value: value, Path: "/api/v1/auth/saml", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteNoneMode}
}

func (s *Server) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	failed := func(message string) {
		http.Redirect(w, r, "/?sso_error="+url.QueryEscape(message), http.StatusSeeOther)
	}
	saml := s.saml.Load()
	if saml == nil {
		writeError(w, http.StatusNotFound, "SAML isn't set up.")
		return
	}
	cookie, err := r.Cookie(samlCookie)
	// An empty request ID would accept a response that answers no request.
	if err != nil || cookie.Value == "" {
		saml.NoteFailure(auth.ErrSAMLNoRequest)
		failed("Sign-in timed out. Try again.")
		return
	}
	http.SetCookie(w, s.samlRequestCookie("", -1))
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	_, token, err := saml.Finish(r.Context(), r, cookie.Value, clientOf(r))
	if err != nil {
		saml.NoteFailure(err)
	}
	switch {
	case errors.Is(err, auth.ErrSSOConflict):
		failed("A local account already uses this username. Ask an administrator to resolve it.")
	case errors.Is(err, auth.ErrInvalidCredentials):
		failed("This account is disabled.")
	case errors.Is(err, auth.ErrNoSignInAccess):
		failed("You haven't been given access here. Ask an administrator.")
	case err != nil:
		slog.Warn("finish saml", "error", err)
		failed("Sign-in failed. Try again, or ask an administrator.")
	default:
		s.setSessionCookie(w, token, 7*24*3600)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

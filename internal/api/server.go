// Package api serves the public REST API and the web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/metrics"
)

const maxBodyBytes = 1 << 20

type ctxKey int

const (
	userKey ctxKey = iota
	tokenKey
)

// Server holds the HTTP handlers and their dependencies.
type Server struct {
	auth         *auth.Service
	devices      *device.Store
	metrics      *metrics.Client
	alerts       *alert.Store
	cookieSecure bool
	ui           fs.FS
}

// New builds a Server. ui is the built web app, or nil to serve only the API.
func New(authSvc *auth.Service, devices *device.Store, metricsClient *metrics.Client, alerts *alert.Store, cookieSecure bool, ui fs.FS) *Server {
	return &Server{auth: authSvc, devices: devices, metrics: metricsClient, alerts: alerts, cookieSecure: cookieSecure, ui: ui}
}

// Handler returns the full route tree.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer, s.securityHeaders, sameOrigin)
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(middleware.SetHeader("Cache-Control", "no-store"))
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/login/verify", s.handleLoginVerify)
		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Get("/auth/me", s.handleMe)
			r.Post("/auth/logout", s.handleLogout)
			s.accountRoutes(r)
			s.deviceRoutes(r)
			s.alertRoutes(r)
		})
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "Not found.")
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if s.ui != nil {
		r.Handle("/*", s.uiHandler())
	}
	return r
}

func (s *Server) cookieName() string {
	if s.cookieSecure {
		return "__Host-nocone_session"
	}
	return "nocone_session"
}

func (s *Server) setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName(),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user, token, err := s.auth.Login(r.Context(), req.Username, req.Password, clientOf(r))
	var required *auth.TwoFactorRequired
	if errors.As(err, &required) {
		writeJSON(w, http.StatusOK, map[string]any{"two_factor_required": true, "ticket": required.Ticket})
		return
	}
	s.finishSignIn(w, user, token, err)
}

func (s *Server) handleLoginVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
		Code   string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user, token, err := s.auth.VerifySecondFactor(r.Context(), req.Ticket, req.Code, clientOf(r))
	switch {
	case errors.Is(err, auth.ErrTicketInvalid):
		writeJSON(w, http.StatusGone, map[string]any{"error": "Sign-in expired. Enter your username and password again.", "restart": true})
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "That code isn't right. Try again.")
	default:
		s.finishSignIn(w, user, token, err)
	}
}

func (s *Server) finishSignIn(w http.ResponseWriter, user auth.User, token string, err error) {
	var locked *auth.LockedError
	switch {
	case errors.As(err, &locked):
		minutes := int(locked.RetryAfter.Minutes()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(int(locked.RetryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts. Try again in "+plural(minutes, "minute")+".")
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "Incorrect username or password.")
	case err != nil:
		slog.Error("sign-in", "error", err)
		writeError(w, http.StatusInternalServerError, "Sign-in is unavailable. Try again shortly.")
	default:
		s.setSessionCookie(w, token, int((7 * 24 * time.Hour).Seconds()))
		writeJSON(w, http.StatusOK, user)
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, userFrom(r.Context()))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token, _ := r.Context().Value(tokenKey).(string)
	if err := s.auth.Logout(r.Context(), token, userFrom(r.Context()), clientOf(r)); err != nil {
		slog.Error("sign-out", "error", err)
		writeError(w, http.StatusInternalServerError, "Couldn't sign you out. Try again.")
		return
	}
	s.setSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(s.cookieName())
		if err != nil {
			writeError(w, http.StatusUnauthorized, "Sign in to continue.")
			return
		}
		user, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if errors.Is(err, auth.ErrUnauthenticated) {
			writeError(w, http.StatusUnauthorized, "Sign in to continue.")
			return
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) { // the browser moved on, which isn't a fault
				slog.Error("authenticate", "error", err)
			}
			writeError(w, http.StatusInternalServerError, "Couldn't check your session.")
			return
		}
		// Accounts with a temporary password can only do what's needed to replace it.
		if user.MustChangePassword && !passwordChangeAllowed[r.Method+" "+r.URL.Path] {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Change your password to continue.", "code": "password_change_required"})
			return
		}
		ctx := context.WithValue(r.Context(), userKey, user)
		ctx = context.WithValue(ctx, tokenKey, cookie.Value)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

var passwordChangeAllowed = map[string]bool{
	"GET /api/v1/auth/me":           true,
	"POST /api/v1/auth/logout":      true,
	"POST /api/v1/account/password": true,
}

func userFrom(ctx context.Context) auth.User {
	user, _ := ctx.Value(userKey).(auth.User)
	return user
}

// clientOf uses the socket address only. Forwarded headers can be forged, so they
// must not feed lockout until a trusted proxy can be configured.
func clientOf(r *http.Request) auth.Client {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return auth.Client{IP: host, UserAgent: r.UserAgent()}
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		if s.cookieSecure {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin blocks cross-site state changes, including login CSRF, using browser-set headers.
// Non-browser API clients send neither header and carry no ambient cookies.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host {
				writeError(w, http.StatusForbidden, "Cross-site request blocked.")
				return
			}
		} else if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, "Cross-site request blocked.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// uiHandler serves built assets and falls back to the app shell for client-side routes.
func (s *Server) uiHandler() http.Handler {
	files := http.FileServerFS(s.ui)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if info, err := fs.Stat(s.ui, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.ui, "index.html")
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "Request is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "Request body is not valid JSON.")
		}
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "Request body is not valid JSON.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("write response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

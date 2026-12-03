// Package api serves the public REST API and the web UI.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/buildinfo"
	"github.com/Pingomni/nocone/internal/checks"
	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/configbackup"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/discovery"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/forward"
	"github.com/Pingomni/nocone/internal/gnmi"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/ipam"
	"github.com/Pingomni/nocone/internal/logstore"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/sources"
	"github.com/Pingomni/nocone/internal/support"
	"github.com/Pingomni/nocone/internal/sysconfig"
	"github.com/Pingomni/nocone/internal/templates"
	"github.com/Pingomni/nocone/internal/trace"
	"github.com/Pingomni/nocone/internal/tracing"
	"github.com/Pingomni/nocone/internal/update"
	"github.com/Pingomni/nocone/internal/webpush"
	"github.com/Pingomni/nocone/internal/webtls"
)

const maxBodyBytes = 1 << 20

type ctxKey int

const (
	userKey ctxKey = iota
	tokenKey
)

// Server holds the HTTP handlers and their dependencies.
type Server struct {
	recorder      *faults.Recorder
	captures      *support.Captures
	startedAt     time.Time
	logStore      *logstore.Client
	forwarding    *forward.Store
	push          *webpush.Service
	updates       *update.Checker
	sources       *sources.Store
	templates     *templates.Store
	configRules   *configbackup.Rules
	diskMu        sync.Mutex
	diskCheckedAt time.Time
	diskWarning   *diskWarning
	// ipamProbe replaces the real ping when testing subnet scans.
	ipamProbe ipam.Prober
	// ipamResolver replaces real DNS when testing lookups.
	ipamResolver ipam.Resolver
	// traceEngine replaces real packets when testing path tracing.
	traceEngine   trace.Tracer
	auth          *auth.Service
	devices       *device.Store
	metrics       *metrics.Client
	alerts        *alert.Store
	discovery     *discovery.Service
	checks        *checks.Service
	oidc          atomic.Pointer[auth.OIDC]
	saml          atomic.Pointer[auth.SAML]
	configs       atomic.Pointer[configbackup.Store]
	system        *sysconfig.Reloader
	webTLS        *webtls.Manager
	settings      ServerSettings
	portReader    PortReader
	oidReader     OIDReader
	syslogManager *ingest.Manager
	live          *liveCache
	gnmi          *gnmi.Store
	sites         *collector.Store
	profiles      *profile.Library
	cookieSecure  bool
	ui            fs.FS
	proxies       []netip.Prefix
	metricsToken  string
	pool          *pgxpool.Pool
	limits        *rateLimiter
	requests      atomic.Int64
	serverErrors  atomic.Int64
}

// TrustProxies sets the load balancers whose X-Forwarded-For header is believed.
func (s *Server) TrustProxies(proxies []netip.Prefix) { s.proxies = proxies }

// UseChecks attaches service checks.
func (s *Server) UseChecks(c *checks.Service) { s.checks = c }

// UseDiscovery attaches network discovery and the profile library.
func (s *Server) UseDiscovery(d *discovery.Service, profiles *profile.Library) {
	s.discovery = d
	s.profiles = profiles
}

// realClient replaces the socket address with the client's when the request came through a trusted
// proxy. Walking from the right skips only proxies we trust, because anything further left could
// have been written by the client itself.
func (s *Server) realClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err == nil && s.trusted(host) {
			hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			for i := len(hops) - 1; i >= 0; i-- {
				hop := strings.TrimSpace(hops[i])
				if _, err := netip.ParseAddr(hop); err != nil {
					break
				}
				if !s.trusted(hop) {
					r.RemoteAddr = net.JoinHostPort(hop, "0")
					break
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) trusted(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range s.proxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// New builds a Server. ui is the built web app, or nil to serve only the API.
func New(authSvc *auth.Service, devices *device.Store, metricsClient *metrics.Client, alerts *alert.Store, cookieSecure bool, ui fs.FS) *Server {
	return &Server{startedAt: time.Now().UTC(), live: newLiveCache(), limits: newRateLimiter(50, 200), auth: authSvc, devices: devices, metrics: metricsClient, alerts: alerts, cookieSecure: cookieSecure, ui: ui}
}

// Handler returns the full route tree.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer, tracing.Middleware, s.countRequests, s.realClient, s.securityHeaders, sameOrigin)
	// The app's script is over a megabyte and a device's page reads several hundred kilobytes of
	// JSON, both of which shrink to a fifth or less. Done here and not left to a proxy in front,
	// because a proxy's defaults compress neither. Downloads that are already packed are left alone.
	r.Use(middleware.Compress(5, "text/html", "text/css", "text/javascript", "application/javascript", "application/json",
		"image/svg+xml", "text/plain", "text/csv", "application/x-ndjson"))
	s.mountSCIM(r)
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(middleware.SetHeader("Cache-Control", "no-store"), s.limits.middleware)
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/login/verify", s.handleLoginVerify)
		r.Get("/auth/options", s.handleAuthOptions)
		r.Get("/branding", s.handleBranding)
		r.Get("/branding/logo", s.handleBrandingLogo)
		r.Group(func(r chi.Router) {
			r.Use(s.requireCollector)
			r.Post("/collector/claim", s.handleCollectorClaim)
			r.Post("/collector/results", s.handleCollectorResults)
			r.Get("/collector/download", s.handleCollectorDownload)
		})
		r.Get("/auth/oidc/start", s.handleOIDCStart)
		r.Get("/auth/oidc/callback", s.handleOIDCCallback)
		r.Get("/auth/saml/metadata", s.handleSAMLMetadata)
		r.Get("/auth/saml/start", s.handleSAMLStart)
		r.Post("/auth/saml/acs", s.handleSAMLACS)
		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth, s.guardViewOnly)
			r.Get("/auth/me", s.handleMe)
			r.Get("/version", s.handleVersion)
			r.Post("/auth/logout", s.handleLogout)
			s.accountRoutes(r)
			s.deviceRoutes(r)
			s.alertRoutes(r)
			s.billRoutes(r)
			s.problemRoutes(r)
			s.ipamRoutes(r)
			s.traceRoutes(r)
			s.customOIDRoutes(r)
			s.dashboardRoutes(r)
			s.portRuleRoutes(r)
			s.syslogFilterRoutes(r)
			s.ddosRoutes(r)
			s.escalationRoutes(r)
			s.actionRoutes(r)
			s.forwardingRoutes(r)
			s.pushRoutes(r)
			s.sourceRoutes(r)
			s.templateRoutes(r)
			s.configRuleRoutes(r)
			s.setupRuleRoutes(r)
			s.deviceFieldRoutes(r)
			s.reportRoutes(r)
		})
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "Not found.")
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Get("/readyz", s.handleReady)
	r.Get("/metrics", s.handleMetrics)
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

// handleVersion is behind sign-in, so that strangers can't match this install against known bugs.
func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": buildinfo.Version})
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
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			user, err := s.auth.AuthenticateTokenFrom(r.Context(), bearer, clientOf(r).IP)
			if errors.Is(err, auth.ErrUnauthenticated) {
				writeError(w, http.StatusUnauthorized, "That API token isn't valid.")
				return
			}
			if err != nil {
				slog.Error("authenticate token", "error", err)
				writeError(w, http.StatusInternalServerError, "Couldn't check your token.")
				return
			}
			user.HomeTenantID = user.TenantID // a token always works in its own tenant
			ctx := db.WithDeviceScope(context.WithValue(r.Context(), userKey, user), user.DeviceScope())
			ctx = netguard.ForTenant(ctx, user.TenantID)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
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
		// Accounts in a tenant that requires two-factor sign-in can only set it up, once they've
		// replaced a temporary password; otherwise each step would wait for the other.
		if user.TwoFactorRequired && !user.MustChangePassword && !twoFactorSetupAllowed[r.Method+" "+r.URL.Path] {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Set up two-factor sign-in to continue.", "code": "two_factor_required"})
			return
		}
		if user.HomeTenantID == "" {
			user.HomeTenantID = user.TenantID
		}
		// Someone's own account (password, two-factor sign-in, tokens) belongs to their own tenant,
		// whichever tenant they're working in.
		if strings.HasPrefix(r.URL.Path, "/api/v1/account/") && r.URL.Path != "/api/v1/account/dashboard" {
			user.TenantID = user.HomeTenantID
		}
		ctx := context.WithValue(r.Context(), userKey, user)
		ctx = context.WithValue(ctx, tokenKey, cookie.Value)
		ctx = db.WithDeviceScope(ctx, user.DeviceScope())
		// Anything this request dials for a device is held to the tenant's address policy.
		ctx = netguard.ForTenant(ctx, user.TenantID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

var twoFactorSetupAllowed = map[string]bool{
	"GET /api/v1/auth/me":             true,
	"POST /api/v1/auth/logout":        true,
	"POST /api/v1/account/2fa/setup":  true,
	"POST /api/v1/account/2fa/enable": true,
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

// clientOf returns the socket address, which realClient has already corrected if a trusted proxy
// forwarded the request.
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
		// An identity provider posts here across sites by design. The answer is proved by its
		// signature and by matching the request this browser started, not by where it came from.
		if r.URL.Path == "/api/v1/auth/saml/acs" {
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
		switch name {
		case "manifest.webmanifest":
			writeManifest(w)
			return
		case "sw.js", "offline.html":
			// A worker that browsers kept for a day would hold back every later change to it.
			w.Header().Set("Cache-Control", "no-cache")
		}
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
		s.servePage(w, r)
	})
}

var (
	pageIcon  = regexp.MustCompile(`<link rel="(icon|apple-touch-icon)"[^>]*>`)
	pageTitle = regexp.MustCompile(`<title>[^<]*</title>`)
)

// brandPage puts the installation's own name and logo into the app's page, so the browser's tab
// shows them from the first byte. Left to the script, some browsers keep the icon they saw first.
func brandPage(page []byte, b branding.Brand) []byte {
	if b.Custom {
		page = pageTitle.ReplaceAllLiteral(page, []byte("<title>"+html.EscapeString(b.Name)+"</title>"))
	}
	if b.HasLogo {
		logo := fmt.Sprintf("/api/v1/branding/logo?v=%d", b.Version)
		page = pageIcon.ReplaceAll(page, []byte(`<link rel="$1" href="`+logo+`" />`))
	}
	return page
}

// servePage sends the app's page, which is never stored: it names the scripts of this version.
func (s *Server) servePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	page, err := fs.ReadFile(s.ui, "index.html")
	if err != nil {
		http.ServeFileFS(w, r, s.ui, "index.html")
		return
	}
	page = brandPage(page, branding.Current())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(page))
}

// writeManifest describes the app to a browser that installs it, under the installation's own name.
func writeManifest(w http.ResponseWriter) {
	name := branding.Name()
	icon := func(src, sizes, purpose string) map[string]string {
		return map[string]string{"src": src, "sizes": sizes, "type": "image/png", "purpose": purpose}
	}
	shortcut := func(name, url string) map[string]any {
		return map[string]any{"name": name, "url": url, "icons": []map[string]string{icon("/icons/icon-192.png", "192x192", "any")}}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":               "/",
		"name":             name,
		"short_name":       name,
		"description":      "Network monitoring: devices, traffic, alerts and the network map.",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#0F1318",
		"theme_color":      "#0D7F78",
		"icons": []map[string]string{
			icon("/icons/icon-192.png", "192x192", "any"),
			icon("/icons/icon-512.png", "512x512", "any"),
			icon("/icons/maskable-512.png", "512x512", "maskable"),
		},
		"shortcuts": []map[string]any{shortcut("What needs attention", "/alerts"), shortcut("Devices", "/devices"), shortcut("Network map", "/map")},
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeLargeJSON(w, r, dst, maxBodyBytes)
}

// decodeLargeJSON reads a body of up to limit bytes, for the few routes that need more than
// decodeJSON allows. The limit is set here, so a caller can't forget it.
func decodeLargeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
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

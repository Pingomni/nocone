package api

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ingest"
)

// ServerSettings is what the settings page shows. It holds no secrets or addresses of other
// systems, only whether each thing is on, because it describes how the whole installation runs.
type ServerSettings struct {
	Roles              []string `json:"roles"`
	SessionIdleHours   int      `json:"session_idle_hours"`
	SessionMaxHours    int      `json:"session_max_hours"`
	SecureCookies      bool     `json:"secure_cookies"`
	BuiltInTLS         bool     `json:"built_in_tls"`
	TrustedProxies     int      `json:"trusted_proxies"`
	MetricSpool        bool     `json:"metric_spool"`
	PrometheusEndpoint bool     `json:"prometheus_endpoint"`
	Tracing            bool     `json:"tracing"`
	Listeners          []Toggle `json:"listeners"`
	SignIn             []Toggle `json:"sign_in"`
	Integrations       []Toggle `json:"integrations"`
}

// Toggle is one feature and whether it's on.
type Toggle struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

// UseSettings gives the settings page what to show.
func (s *Server) UseSettings(settings ServerSettings) { s.settings = settings }

func (s *Server) handleSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settings)
}

func (s *Server) handleGetTenantSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.auth.GetTenantSettings(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "read settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleSaveTenantSettings(w http.ResponseWriter, r *http.Request) {
	var req auth.TenantSettings
	if !decodeJSON(w, r, &req) {
		return
	}
	saved, err := s.auth.SaveTenantSettings(r.Context(), userFrom(r.Context()), clientOf(r).IP, req)
	if err != nil {
		accountError(w, "save settings", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) auditSettings(r *http.Request, username string, settings ingest.ListenerSettings) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, username, "settings.syslog_listeners", "syslog", clientOf(r).IP, map[string]any{
			"udp_enabled": settings.UDPEnabled, "udp_port": settings.UDPPort, "tcp_enabled": settings.TCPEnabled, "tcp_port": settings.TCPPort,
		})
	})
	if err != nil {
		slog.Error("audit syslog settings", "error", err)
	}
}

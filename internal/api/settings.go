package api

import (
	"context"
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
	// LogStore is where syslog is kept: "PostgreSQL" or "VictoriaLogs".
	LogStore     string   `json:"log_store"`
	Listeners    []Toggle `json:"listeners"`
	SignIn       []Toggle `json:"sign_in"`
	Integrations []Toggle `json:"integrations"`
}

// Toggle is one feature and whether it's on.
type Toggle struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

// UseSettings gives the settings page what to show.
func (s *Server) UseSettings(settings ServerSettings) { s.settings = settings }

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.liveSettings(r.Context()))
}

// liveSettings is the server's settings with the listeners as they are now. Listeners are switched
// on from the system page without a restart, so what the configuration file said at startup isn't
// the whole answer.
func (s *Server) liveSettings(ctx context.Context) ServerSettings {
	out := s.settings
	chosen, err := ingest.GetListenerSettings(ctx, s.dbPool())
	if err != nil {
		return out
	}
	configured := map[string]bool{}
	for _, t := range s.settings.Listeners {
		configured[t.Name] = t.On
	}
	out.Listeners = nil
	for _, t := range []Toggle{
		{"Syslog over UDP", chosen.UDPEnabled}, {"Syslog over TCP", chosen.TCPEnabled}, {"Syslog over TLS", chosen.TLSEnabled},
		{"SNMP traps", chosen.TrapEnabled}, {"NetFlow and IPFIX", chosen.FlowEnabled},
	} {
		out.Listeners = append(out.Listeners, Toggle{Name: t.Name, On: t.On || configured[t.Name]})
	}
	return out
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

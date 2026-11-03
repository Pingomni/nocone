package api

import "net/http"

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

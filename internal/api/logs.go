package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/logstore"
)

const (
	defaultLogPage = 100
	maxLogPage     = 500
	maxLogOffset   = 1_000_000
)

type logPage struct {
	deviceID, query string
	from, to        *time.Time
	limit, offset   int
}

// readLogPage reads what the three logs have in common, and answers for itself if something's wrong.
func readLogPage(w http.ResponseWriter, r *http.Request) (logPage, bool) {
	q := r.URL.Query()
	page := logPage{deviceID: q.Get("device"), query: q.Get("q"), limit: defaultLogPage}
	if page.deviceID != "" && !uuidPattern.MatchString(page.deviceID) {
		writeError(w, http.StatusBadRequest, "Unknown device.")
		return page, false
	}
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v >= 1 {
		page.limit = min(v, maxLogPage)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		page.offset = min(v, maxLogOffset)
	}
	for name, dst := range map[string]**time.Time{"from": &page.from, "to": &page.to} {
		if text := q.Get(name); text != "" {
			at, err := time.Parse(time.RFC3339, text)
			if err != nil {
				writeError(w, http.StatusBadRequest, "That date isn't valid.")
				return page, false
			}
			*dst = &at
		}
	}
	return page, true
}

func oneOf(value string, allowed ...string) bool {
	if value == "" {
		return true
	}
	for _, a := range allowed {
		if a == value {
			return true
		}
	}
	return false
}

func (s *Server) handleEventLog(w http.ResponseWriter, r *http.Request) {
	page, ok := readLogPage(w, r)
	if !ok {
		return
	}
	severity, category := r.URL.Query().Get("severity"), r.URL.Query().Get("category")
	if !oneOf(severity, "good", "warning", "serious", "critical") || !oneOf(category, "availability", "port", "network", "config", "hardware", "system", "security", "health") {
		writeError(w, http.StatusBadRequest, "Unknown filter.")
		return
	}
	items, total, err := s.devices.SearchEvents(r.Context(), userFrom(r.Context()).TenantID, device.EventSearch{
		DeviceID: page.deviceID, Query: page.query, Severity: severity, Category: category, From: page.from, To: page.to, Limit: page.limit, Offset: page.offset,
	})
	if err != nil {
		s.fail(w, "search events", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

func (s *Server) handleSyslogLog(w http.ResponseWriter, r *http.Request) {
	page, ok := readLogPage(w, r)
	if !ok {
		return
	}
	severity := 7
	if v, err := strconv.Atoi(r.URL.Query().Get("severity")); err == nil && v >= 0 && v <= 7 {
		severity = v
	}
	items, total, err := s.logs().Page(r.Context(), userFrom(r.Context()).TenantID, ingest.LogSearch{
		DeviceID: page.deviceID, Query: page.query, MaxSeverity: severity, From: page.from, To: page.to, Limit: page.limit, Offset: page.offset,
	})
	if err != nil {
		s.fail(w, "search syslog", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

func (s *Server) handleAlertLog(w http.ResponseWriter, r *http.Request) {
	page, ok := readLogPage(w, r)
	if !ok {
		return
	}
	severity, state := r.URL.Query().Get("severity"), r.URL.Query().Get("state")
	if !oneOf(severity, "warning", "serious", "critical") || !oneOf(state, "firing", "resolved") {
		writeError(w, http.StatusBadRequest, "Unknown filter.")
		return
	}
	items, total, err := s.alerts.SearchLog(r.Context(), userFrom(r.Context()).TenantID, alert.LogSearch{
		DeviceID: page.deviceID, Query: page.query, Severity: severity, State: state, From: page.from, To: page.to, Limit: page.limit, Offset: page.offset,
	})
	if err != nil {
		s.fail(w, "search alert log", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "items": items})
}

// UseLogStore reads stored syslog from a log store instead of the database.
func (s *Server) UseLogStore(store *logstore.Client) { s.logStore = store }

// logs is where stored syslog is read from.
func (s *Server) logs() ingest.Logs { return ingest.Logs{Pool: s.dbPool(), Store: s.logStore} }

// UseSyslogManager attaches the listeners on this server. It's nil on one that doesn't receive syslog.
func (s *Server) UseSyslogManager(manager *ingest.Manager) { s.syslogManager = manager }

// handleSyslogSettings says what's chosen, and what this server is really doing. Listening on a
// port affects every tenant, so it's for platform administrators.
func (s *Server) handleSyslogSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := ingest.GetListenerSettings(r.Context(), s.dbPool())
	if err != nil {
		s.fail(w, "read syslog settings", err)
		return
	}
	out := map[string]any{"settings": settings, "receives_here": s.syslogManager != nil}
	if s.syslogManager != nil {
		out["status"] = s.syslogManager.Status()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSaveSyslogSettings(w http.ResponseWriter, r *http.Request) {
	var req ingest.ListenerSettings
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	user := userFrom(r.Context())
	if err := ingest.SaveListenerSettings(r.Context(), s.dbPool(), req); err != nil {
		s.fail(w, "save syslog settings", err)
		return
	}
	s.auditSettings(r, user.Username, req)
	w.WriteHeader(http.StatusNoContent)
}

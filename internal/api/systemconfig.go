package api

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/sysconfig"
)

// UseSystemConfig lets the settings page change sign-in and integrations while the server runs.
func (s *Server) UseSystemConfig(r *sysconfig.Reloader) { s.system = r }

// systemConfigRoutes are for platform administrators: these settings affect every tenant.
func (s *Server) systemConfigRoutes(r chi.Router) {
	r.Get("/platform/config", s.handleSystemConfig)
	r.Put("/platform/config/listeners", s.handleSaveSystemListeners)
	r.Put("/platform/config/{kind}", s.handleSaveSystemService)
	r.Post("/platform/config/{kind}/test", s.handleTestSystemService)
}

func (s *Server) handleSystemConfig(w http.ResponseWriter, r *http.Request) {
	listeners, err := ingest.GetListenerSettings(r.Context(), s.dbPool())
	if err != nil {
		s.fail(w, "read system settings", err)
		return
	}
	out := map[string]any{"listeners": listeners, "receives_here": s.syslogManager != nil, "services": map[string]sysconfig.View{}}
	if s.syslogManager != nil {
		out["status"] = s.syslogManager.Status()
	}
	if s.system != nil {
		views, err := s.system.Views(r.Context())
		if err != nil {
			s.fail(w, "read system settings", err)
			return
		}
		out["services"] = views
	}
	if m := s.saml.Load(); m != nil {
		out["saml"] = m.Info()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) auditSystem(r *http.Request, action, target string, detail map[string]any) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, action, target, clientOf(r).IP, detail)
	})
	if err != nil {
		slog.Error("audit system settings", "error", err)
	}
}

func (s *Server) handleSaveSystemListeners(w http.ResponseWriter, r *http.Request) {
	var in ingest.ListenerSettings
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := in.ValidateAll(); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if err := ingest.SaveAllListeners(r.Context(), s.dbPool(), in); err != nil {
		s.fail(w, "save listeners", err)
		return
	}
	s.auditSystem(r, "settings.listeners", "listeners", map[string]any{
		"syslog_udp": in.UDPEnabled, "syslog_tcp": in.TCPEnabled, "syslog_tls": in.TLSEnabled, "traps": in.TrapEnabled, "flows": in.FlowEnabled, "address": in.ListenAddress,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) systemError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	if errors.As(err, &form) {
		writeError(w, http.StatusBadRequest, form.Error())
		return
	}
	s.fail(w, action, err)
}

func (s *Server) handleSaveSystemService(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if s.system == nil || !slices.Contains(sysconfig.Kinds, kind) {
		writeError(w, http.StatusNotFound, "Unknown setting.")
		return
	}
	var in sysconfig.Input
	if !decodeLargeJSON(w, r, &in, 4<<20) {
		return
	}
	if err := s.system.Save(r.Context(), kind, in); err != nil {
		s.systemError(w, "save system settings", err)
		return
	}
	// The record says a secret changed, and never what it is.
	s.auditSystem(r, "settings."+kind, kind, map[string]any{"enabled": in.Enabled, "secret_changed": in.Secret != "" || in.ClearSecret})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestSystemService(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if s.system == nil || !slices.Contains(sysconfig.Kinds, kind) {
		writeError(w, http.StatusNotFound, "Unknown setting.")
		return
	}
	var in sysconfig.Input
	if !decodeLargeJSON(w, r, &in, 4<<20) {
		return
	}
	message, err := s.system.Test(r.Context(), kind, in)
	if err != nil {
		s.systemError(w, "test system settings", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": message})
}

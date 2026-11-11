package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/configbackup"
)

// UseConfigRules gives the server the store of configuration rules.
func (s *Server) UseConfigRules(rules *configbackup.Rules) { s.configRules = rules }

func (s *Server) configRuleRoutes(r chi.Router) {
	// Findings name devices and rules, never a configuration's lines, so anyone who can read
	// configurations can read them. Rules look into every configuration, so they need their own say.
	read := r.With(requirePermission(auth.PermConfigView), requireUnscoped, s.needConfigRules)
	read.Get("/config-rules", s.handleListConfigRules)
	read.Get("/config-rules/findings", s.handleConfigFindings)
	manage := r.With(requirePermission(auth.PermConfigRules), requireUnscoped, s.needConfigRules)
	manage.Post("/config-rules", s.handleSaveConfigRule)
	manage.Post("/config-rules/preview", s.handlePreviewConfigRule)
	manage.With(validParam("ruleID")).Put("/config-rules/{ruleID}", s.handleSaveConfigRule)
	manage.With(validParam("ruleID")).Delete("/config-rules/{ruleID}", s.handleDeleteConfigRule)
}

func (s *Server) needConfigRules(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.configRules == nil {
			writeError(w, http.StatusServiceUnavailable, "Configuration rules aren't available on this server.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) configRuleError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, configbackup.ErrRuleNotFound):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListConfigRules(w http.ResponseWriter, r *http.Request) {
	list, err := s.configRules.List(r.Context(), userFrom(r.Context()).TenantID)
	if !s.configRuleError(w, "list configuration rules", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleConfigFindings(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("device")
	if deviceID != "" && !uuidPattern.MatchString(deviceID) {
		writeError(w, http.StatusBadRequest, "That isn't a device.")
		return
	}
	list, err := s.configRules.Findings(r.Context(), userFrom(r.Context()).TenantID, deviceID)
	if !s.configRuleError(w, "list configuration findings", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleSaveConfigRule(w http.ResponseWriter, r *http.Request) {
	var rule configbackup.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	id, err := s.configRules.Save(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "ruleID"), rule)
	if !s.configRuleError(w, "save configuration rule", err) {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handlePreviewConfigRule(w http.ResponseWriter, r *http.Request) {
	var rule configbackup.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	preview, err := s.configRules.Preview(r.Context(), userFrom(r.Context()).TenantID, rule)
	if !s.configRuleError(w, "preview configuration rule", err) {
		writeJSON(w, http.StatusOK, preview)
	}
}

func (s *Server) handleDeleteConfigRule(w http.ResponseWriter, r *http.Request) {
	err := s.configRules.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "ruleID"))
	if !s.configRuleError(w, "delete configuration rule", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

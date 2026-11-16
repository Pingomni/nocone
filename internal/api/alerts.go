package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) alertRoutes(r chi.Router) {
	r.Get("/alerts", s.handleFiringAlerts)
	r.Get("/alerts/history", s.handleAlertHistory)
	r.With(requirePermission(auth.PermAlertsAck), validParam("alertID")).Post("/alerts/{alertID}/ack", s.handleAckAlert)
	r.With(requirePermission(auth.PermAlertsAck), validParam("alertID")).Post("/alerts/{alertID}/ignore", s.handleIgnoreAlert)
	r.Get("/alert-rules", s.handleListRules)
	r.Get("/alert-rules/catalog", s.handleCheckerCatalog)
	r.Get("/alert-rules/suggestions", s.handleRuleSuggestions)
	r.Post("/alert-rules/test", s.handleTestChecker)
	r.With(validParam("ruleID")).Get("/alert-rules/{ruleID}/entries", s.handleCheckerEntries)
	// Rules cover every device in the tenant, so a user limited to some devices can't change them,
	// like maintenance windows and checks.
	r.With(requirePermission(auth.PermAlertRules), requireUnscoped).Post("/alert-rules", s.handleCreateRule)
	r.Post("/alert-rules/preview", s.handlePreviewRule)
	r.With(requirePermission(auth.PermAlertRules), requireUnscoped, validParam("ruleID")).Patch("/alert-rules/{ruleID}", s.handleUpdateRule)
	r.With(requirePermission(auth.PermAlertRules), requireUnscoped, validParam("ruleID")).Delete("/alert-rules/{ruleID}", s.handleDeleteRule)
	r.Group(func(r chi.Router) {
		// Channels hold credentials and make outbound requests, so they need their own permission.
		r.Use(requirePermission(auth.PermNotifications), requireUnscoped)
		r.Get("/channels", s.handleListChannels)
		r.Post("/channels", s.handleCreateChannel)
		r.Post("/channels/template-preview", s.handleTemplatePreview)
		r.With(validParam("channelID")).Patch("/channels/{channelID}", s.handleUpdateChannel)
		r.With(validParam("channelID")).Delete("/channels/{channelID}", s.handleDeleteChannel)
		r.With(validParam("channelID")).Post("/channels/{channelID}/test", s.handleTestChannel)
	})
}

func validParam(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !uuidPattern.MatchString(chi.URLParam(r, name)) {
				writeError(w, http.StatusNotFound, "Not found.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func alertError(w http.ResponseWriter, what string, err error) {
	var form auth.FormError
	var delivery *alert.DeliveryError
	switch {
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.As(err, &delivery):
		writeError(w, http.StatusBadGateway, "Couldn't deliver: "+delivery.Reason)
	case errors.Is(err, alert.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found.")
	default:
		if !errors.Is(err, context.Canceled) {
			slog.Error(what, "error", err)
		}
		writeError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
	}
}

func (s *Server) handleFiringAlerts(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("open") == "1" {
		alerts, err := s.alerts.Open(r.Context(), userFrom(r.Context()).TenantID)
		if err != nil {
			alertError(w, "list open alerts", err)
			return
		}
		writeJSON(w, http.StatusOK, alerts)
		return
	}
	device := r.URL.Query().Get("device")
	if device != "" && !uuidPattern.MatchString(device) {
		writeError(w, http.StatusBadRequest, "Unknown device.")
		return
	}
	alerts, err := s.alerts.Firing(r.Context(), userFrom(r.Context()).TenantID, device)
	if err != nil {
		alertError(w, "list alerts", err)
		return
	}
	writeJSON(w, http.StatusOK, alerts)
}

func (s *Server) handleAlertHistory(w http.ResponseWriter, r *http.Request) {
	alerts, err := s.alerts.History(r.Context(), userFrom(r.Context()).TenantID, r.URL.Query().Get("device"), 100)
	if err != nil {
		alertError(w, "alert history", err)
		return
	}
	writeJSON(w, http.StatusOK, alerts)
}

func (s *Server) handleAckAlert(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.Acknowledge(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "alertID")); err != nil {
		alertError(w, "acknowledge alert", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleIgnoreAlert(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Until   *time.Time `json:"until"`
		UntilOK bool       `json:"until_ok"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if err := s.alerts.IgnoreAlert(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "alertID"), input.Until, input.UntilOK); err != nil {
		alertError(w, "ignore alert", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCheckerCatalog(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entity_types": alert.Catalog(), "device_fields": alert.DeviceMatchFields()})
}

func (s *Server) handleTestChecker(w http.ResponseWriter, r *http.Request) {
	var rule alert.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	rule.Kind = "checker"
	if rule.Name == "" {
		rule.Name = "Test"
	}
	if err := rule.Validate(); err != nil {
		alertError(w, "validate checker", err)
		return
	}
	tested, err := s.alerts.TestChecker(r.Context(), userFrom(r.Context()).TenantID, rule)
	if err != nil {
		alertError(w, "test checker", err)
		return
	}
	writeJSON(w, http.StatusOK, tested)
}

func (s *Server) handleCheckerEntries(w http.ResponseWriter, r *http.Request) {
	rule, tested, err := s.alerts.Entries(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "ruleID"))
	if err != nil {
		alertError(w, "list checker entries", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rule": rule, "matched": tested.Matched, "failing": tested.Failing, "entries": tested.Entries})
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.alerts.Rules(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		alertError(w, "list rules", err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) handlePreviewRule(w http.ResponseWriter, r *http.Request) {
	var rule alert.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	if rule.Name == "" {
		rule.Name = "Preview"
	}
	if err := rule.Validate(); err != nil {
		alertError(w, "validate rule", err)
		return
	}
	matches, err := s.alerts.Preview(r.Context(), userFrom(r.Context()).TenantID, rule)
	if err != nil {
		alertError(w, "preview rule", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var rule alert.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	if err := rule.Validate(); err != nil {
		alertError(w, "validate rule", err)
		return
	}
	if err := s.alerts.CreateRule(r.Context(), userFrom(r.Context()), clientOf(r).IP, rule); err != nil {
		alertError(w, "create rule", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if !decodeJSON(w, r, &raw) {
		return
	}
	var rule alert.Rule
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &rule) != nil || json.Unmarshal(raw, &fields) != nil {
		writeError(w, http.StatusBadRequest, "Request body is not valid JSON.")
		return
	}
	// A client that doesn't know about templates leaves a rule in the one it is in.
	_, named := fields["template_id"]
	rule.KeepTemplate = !named
	if err := rule.Validate(); err != nil {
		alertError(w, "validate rule", err)
		return
	}
	if err := s.alerts.UpdateRule(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "ruleID"), rule); err != nil {
		alertError(w, "update rule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.DeleteRule(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "ruleID")); err != nil {
		alertError(w, "delete rule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.alerts.Channels(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		alertError(w, "list channels", err)
		return
	}
	writeJSON(w, http.StatusOK, channels)
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req alert.NewChannel
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.alerts.CreateChannel(r.Context(), userFrom(r.Context()), clientOf(r).IP, req); err != nil {
		alertError(w, "create channel", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	var req alert.ChannelUpdate
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.alerts.UpdateChannel(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "channelID"), req); err != nil {
		alertError(w, "update channel", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.DeleteChannel(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "channelID")); err != nil {
		alertError(w, "delete channel", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.TestChannel(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "channelID")); err != nil {
		alertError(w, "test channel", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMaintenance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Minutes < 0 || req.Minutes > 7*24*60 {
		writeError(w, http.StatusBadRequest, "Maintenance can last up to 7 days.")
		return
	}
	var until *time.Time
	if req.Minutes > 0 {
		t := time.Now().Add(time.Duration(req.Minutes) * time.Minute)
		until = &t
	}
	if err := s.devices.SetMaintenance(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), until); err != nil {
		s.fail(w, "set maintenance", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTemplatePreview fills a message template in with a sample alert, or says what's wrong with it.
func (s *Server) handleTemplatePreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Template string `json:"template"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Template) > 2000 {
		writeError(w, http.StatusBadRequest, "The message template must be at most 2000 characters.")
		return
	}
	text, err := alert.RenderTemplate(req.Template, alert.SampleMessage())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": capitalize(err.Error()) + "."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}

// handleRuleSuggestions returns rules that mostly fire for problems that clear by themselves, with
// the longer wait that would have spared most of those alerts.
func (s *Server) handleRuleSuggestions(w http.ResponseWriter, r *http.Request) {
	list, err := s.alerts.Suggestions(r.Context(), userFrom(r.Context()).TenantID, time.Now())
	if err != nil {
		alertError(w, "suggest rule settings", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

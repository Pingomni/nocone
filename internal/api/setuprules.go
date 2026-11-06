package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

func (s *Server) setupRuleRoutes(r chi.Router) {
	r.Get("/setup-rules", s.handleListSetupRules)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/setup-rules", s.handleAddSetupRule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/setup-rules/preview", s.handlePreviewSetupRule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("ruleID")).Delete("/setup-rules/{ruleID}", s.handleDeleteSetupRule)
}

func (s *Server) setupRuleError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, device.ErrUnknownSetupRule):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListSetupRules(w http.ResponseWriter, r *http.Request) {
	var list []device.SetupRule
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		list, err = device.ListSetupRules(r.Context(), tx)
		return err
	})
	if !s.setupRuleError(w, "list setup rules", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleAddSetupRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		device.SetupRule
		Existing bool `json:"existing"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user := userFrom(r.Context())
	var id string
	var applied int
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		id, applied, err = device.AddSetupRule(r.Context(), tx, user, clientOf(r).IP, req.SetupRule, req.Existing)
		return err
	})
	if !s.setupRuleError(w, "add setup rule", err) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "applied": applied})
	}
}

func (s *Server) handlePreviewSetupRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rules    []device.GroupRule `json:"rules"`
		MatchAny bool               `json:"match_any"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var names []string
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		names, err = device.PreviewSetupRule(r.Context(), tx, req.Rules, req.MatchAny)
		return err
	})
	if !s.setupRuleError(w, "preview setup rule", err) {
		if names == nil {
			names = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"devices": names})
	}
}

func (s *Server) handleDeleteSetupRule(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return device.DeleteSetupRule(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "ruleID"))
	})
	if !s.setupRuleError(w, "delete setup rule", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

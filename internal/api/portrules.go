package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/portrule"
)

func (s *Server) portRuleRoutes(r chi.Router) {
	r.Get("/port-rules", s.handleListPortRules)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/port-rules", s.handleAddPortRule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/port-rules/preview", s.handlePreviewPortRule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("ruleID")).Delete("/port-rules/{ruleID}", s.handleDeletePortRule)
}

func (s *Server) handleListPortRules(w http.ResponseWriter, r *http.Request) {
	var rules []portrule.Rule
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		rules, err = portrule.List(r.Context(), tx)
		return err
	})
	if err != nil {
		s.fail(w, "list port rules", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "types": portrule.Types})
}

// portRuleError writes the answer for a failed call, and reports whether there was one.
func (s *Server) portRuleError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, portrule.ErrUnknown):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handlePreviewPortRule(w http.ResponseWriter, r *http.Request) {
	var rule portrule.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	if rule.Action == "" {
		rule.Action = portrule.Mute
	}
	var ports, devices int
	var examples []string
	err := rule.Validate()
	if err == nil {
		err = db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
			var err error
			ports, devices, examples, err = portrule.Preview(r.Context(), tx, rule)
			return err
		})
	}
	if !s.portRuleError(w, "preview port rule", err) {
		if examples == nil {
			examples = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ports": ports, "devices": devices, "examples": examples})
	}
}

func (s *Server) handleAddPortRule(w http.ResponseWriter, r *http.Request) {
	var rule portrule.Rule
	if !decodeJSON(w, r, &rule) {
		return
	}
	user := userFrom(r.Context())
	var id string
	var changed int
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		id, changed, err = portrule.Add(r.Context(), tx, user, clientOf(r).IP, rule)
		return err
	})
	if !s.portRuleError(w, "add port rule", err) {
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "changed": changed})
	}
}

func (s *Server) handleDeletePortRule(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return portrule.Delete(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "ruleID"))
	})
	if !s.portRuleError(w, "delete port rule", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

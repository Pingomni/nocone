package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) handleSignInRules(w http.ResponseWriter, r *http.Request) {
	rules, tenants, err := s.auth.SignInRules(r.Context())
	if err != nil {
		s.fail(w, "list sign-in rules", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "tenants": tenants})
}

func (s *Server) handleAddSignInRule(w http.ResponseWriter, r *http.Request) {
	var in auth.SignInRule
	if !decodeJSON(w, r, &in) {
		return
	}
	if !uuidPattern.MatchString(in.TenantID) {
		writeError(w, http.StatusBadRequest, "Choose a tenant.")
		return
	}
	for _, id := range append([]string{}, in.GroupIDs...) {
		if !uuidPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "Choose a device group.")
			return
		}
	}
	if in.CustomRoleID != "" && !uuidPattern.MatchString(in.CustomRoleID) {
		writeError(w, http.StatusBadRequest, "Choose a role.")
		return
	}
	if err := s.auth.AddSignInRule(r.Context(), userFrom(r.Context()), in, clientOf(r)); err != nil {
		accountError(w, "add sign-in rule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteSignInRule(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteSignInRule(r.Context(), userFrom(r.Context()), chi.URLParam(r, "ruleID"), clientOf(r)); err != nil {
		accountError(w, "remove sign-in rule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

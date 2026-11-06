package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) handleMyTenants(w http.ResponseWriter, r *http.Request) {
	list, err := s.auth.TenantsFor(r.Context(), userFrom(r.Context()))
	if err != nil {
		s.fail(w, "list tenants", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSwitchTenant(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	token := sessionToken(r)
	if user.ViaToken || token == "" {
		writeError(w, http.StatusBadRequest, "An API token always works in its own tenant.")
		return
	}
	var req struct {
		TenantID string `json:"tenant_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.auth.SwitchTenant(r.Context(), token, user, req.TenantID, clientOf(r))
	if errors.Is(err, auth.ErrNoTenantAccess) {
		writeError(w, http.StatusForbidden, "You don't have access to that tenant.")
		return
	}
	if err != nil {
		s.fail(w, "switch tenant", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTenantGrants(w http.ResponseWriter, r *http.Request) {
	list, err := s.auth.TenantGrants(r.Context())
	if err != nil {
		s.fail(w, "list tenant access", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGrantTenant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		TenantID string `json:"tenant_id"`
		Role     string `json:"role"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !uuidPattern.MatchString(req.TenantID) {
		writeError(w, http.StatusBadRequest, "Choose a tenant.")
		return
	}
	if err := s.auth.GrantTenant(r.Context(), userFrom(r.Context()), req.Username, req.TenantID, req.Role, clientOf(r)); err != nil {
		accountError(w, "grant tenant", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRevokeTenant(w http.ResponseWriter, r *http.Request) {
	err := s.auth.RevokeTenant(r.Context(), userFrom(r.Context()), chi.URLParam(r, "userID"), chi.URLParam(r, "tenantID"), clientOf(r))
	if err != nil {
		accountError(w, "revoke tenant", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

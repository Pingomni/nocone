package api

import (
	"errors"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

// requirePermission lets through operators, administrators and custom roles granting this action.
func requirePermission(permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !userFrom(r.Context()).Can(permission) {
				writeError(w, http.StatusForbidden, "Your role doesn't allow this.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func requirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r.Context())
		// A token can't reach this, so that a leaked one can't create tenants.
		if !user.PlatformAdmin || user.ViaToken {
			writeError(w, http.StatusForbidden, "Only platform administrators can do this.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func roleError(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, auth.ErrRoleNotFound) {
		writeError(w, http.StatusNotFound, "Role not found.")
		return
	}
	accountError(w, what, err)
}

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.auth.ListRoles(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list roles", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": roles, "permissions": auth.Permissions, "order": auth.PermissionOrder, "admin_permissions": auth.AdminPermissions})
}

type roleRequest struct {
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request) {
	var req roleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.CreateRole(r.Context(), userFrom(r.Context()), clientOf(r).IP, req.Name, req.Permissions); err != nil {
		roleError(w, "create role", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request) {
	var req roleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.UpdateRole(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "roleID"), req.Name, req.Permissions); err != nil {
		roleError(w, "update role", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteRole(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "roleID")); err != nil {
		roleError(w, "delete role", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetUserRole(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RoleID string `json:"role_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.RoleID != "" && !uuidPattern.MatchString(req.RoleID) {
		writeError(w, http.StatusNotFound, "Role not found.")
		return
	}
	if err := s.auth.SetUserCustomRole(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "userID"), req.RoleID); err != nil {
		roleError(w, "set user role", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListTenants(w http.ResponseWriter, r *http.Request) {
	tenants, err := s.auth.ListTenants(r.Context())
	if err != nil {
		s.fail(w, "list tenants", err)
		return
	}
	writeJSON(w, http.StatusOK, tenants)
}

func (s *Server) handleSuspendTenant(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.auth.SetTenantSuspended(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "tenantID"), suspend); err != nil {
			accountError(w, "suspend tenant", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleInternalTargets lets a tenant's devices reach this server's own and the provider's
// addresses, or stops it.
func (s *Server) handleInternalTargets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Allowed bool `json:"allowed"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id := chi.URLParam(r, "tenantID")
	if err := s.auth.SetInternalTargets(r.Context(), userFrom(r.Context()), clientOf(r).IP, id, req.Allowed); err != nil {
		accountError(w, "set internal targets", err)
		return
	}
	netguard.Forget(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteTenant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id := chi.URLParam(r, "tenantID")
	if err := s.auth.DeleteTenant(r.Context(), userFrom(r.Context()), clientOf(r).IP, id, req.Name); err != nil {
		accountError(w, "delete tenant", err)
		return
	}
	// The database is already gone, so a metric store that's down is reported rather than a failure.
	metricsDeleted := true
	if err := s.metrics.DeleteTenant(r.Context(), id); err != nil {
		slog.Error("delete tenant metrics", "tenant", id, "error", err)
		metricsDeleted = false
	}
	logsDeleted := true
	if s.logStore != nil {
		if err := s.logStore.DeleteTenant(r.Context(), id); err != nil {
			slog.Error("delete tenant logs", "tenant", id, "error", err)
			logsDeleted = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"metrics_deleted": metricsDeleted, "logs_deleted": logsDeleted})
}

func (s *Server) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Username string `json:"username"`
		// OrgType is how the tenant will use NOCOne; empty leaves its administrator to choose.
		OrgType string `json:"org_type"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.OrgType != "" && !slices.Contains(auth.OrgTypes, req.OrgType) {
		writeError(w, http.StatusBadRequest, "Choose how the tenant will use "+branding.Name()+".")
		return
	}
	password, err := s.auth.CreateTenant(r.Context(), userFrom(r.Context()), clientOf(r).IP, req.Name, req.Username)
	if err != nil {
		accountError(w, "create tenant", err)
		return
	}
	if req.OrgType != "" {
		if err := s.auth.SetTenantType(r.Context(), req.Name, req.OrgType); err != nil {
			s.fail(w, "set tenant type", err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]string{"password": password})
}

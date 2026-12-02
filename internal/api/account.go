package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
)

func (s *Server) accountRoutes(r chi.Router) {
	r.Get("/auth/tenants", s.handleMyTenants)
	r.Post("/auth/tenant", s.handleSwitchTenant)
	r.Get("/tenant/profile", s.handleTenantProfile)
	r.Get("/account/preferences", s.handleGetPreferences)
	r.Put("/account/preferences", s.handleSavePreferences)
	r.Post("/account/password", s.handleChangePassword)
	r.Post("/account/2fa/setup", s.handleTwoFactorSetup)
	r.Post("/account/2fa/enable", s.handleTwoFactorEnable)
	r.Post("/account/2fa/disable", s.handleTwoFactorDisable)
	r.Get("/account/permissions", s.handleAccountPermissions)
	r.Get("/account/tokens", s.handleListTokens)
	r.Post("/account/tokens", s.handleCreateToken)
	r.With(validParam("tokenID")).Delete("/account/tokens/{tokenID}", s.handleRevokeToken)
	r.Group(func(r chi.Router) {
		r.Use(requirePlatformAdmin)
		r.Get("/platform/settings", s.handleSettings)
		s.systemConfigRoutes(r)
		s.httpsRoutes(r)
		s.updateRoutes(r)
		s.healthRoutes(r)
		r.Put("/platform/branding", s.handleSaveBranding)
		r.Get("/platform/syslog", s.handleSyslogSettings)
		r.Put("/platform/syslog", s.handleSaveSyslogSettings)
		r.Get("/platform/tenants", s.handleListTenants)
		r.Post("/platform/tenants", s.handleCreateTenant)
		r.With(validParam("tenantID")).Post("/platform/tenants/{tenantID}/suspend", s.handleSuspendTenant(true))
		r.With(validParam("tenantID")).Post("/platform/tenants/{tenantID}/resume", s.handleSuspendTenant(false))
		r.With(validParam("tenantID")).Post("/platform/tenants/{tenantID}/delete", s.handleDeleteTenant)
		r.With(validParam("tenantID")).Put("/platform/tenants/{tenantID}/internal-targets", s.handleInternalTargets)
		r.Get("/platform/tenant-access", s.handleTenantGrants)
		r.Post("/platform/tenant-access", s.handleGrantTenant)
		r.Get("/platform/signin-access", s.handleSignInRules)
		r.Post("/platform/signin-access", s.handleAddSignInRule)
		r.With(validParam("ruleID")).Delete("/platform/signin-access/{ruleID}", s.handleDeleteSignInRule)
		r.With(validUserID, validParam("tenantID")).Delete("/platform/tenant-access/{userID}/{tenantID}", s.handleRevokeTenant)
	})
	r.Group(func(r chi.Router) {
		r.Use(requireAdmin)
		r.Get("/settings", s.handleGetTenantSettings)
		r.Put("/tenant/profile", s.handleSaveTenantProfile)
		r.Put("/settings", s.handleSaveTenantSettings)
		r.Get("/integrations", s.handleIntegrations)
		r.With(validDeviceID).Get("/devices/{id}/gnmi", s.handleGetGNMI)
		r.With(validDeviceID).Put("/devices/{id}/gnmi", s.handleSaveGNMI)
		r.With(validDeviceID).Delete("/devices/{id}/gnmi", s.handleDeleteGNMI)
		r.Get("/roles", s.handleListRoles)
		r.Post("/roles", s.handleCreateRole)
		r.With(validParam("roleID")).Patch("/roles/{roleID}", s.handleUpdateRole)
		r.With(validParam("roleID")).Delete("/roles/{roleID}", s.handleDeleteRole)
		r.With(validUserID).Put("/users/{userID}/custom-role", s.handleSetUserRole)
		r.Get("/users", s.handleListUsers)
		r.Post("/users", s.handleCreateUser)
		r.Route("/users/{userID}", func(r chi.Router) {
			r.Use(validUserID)
			r.Patch("/", s.handleUpdateUser)
			r.Put("/scope", s.handleUserScope)
			r.Post("/password", s.handleResetPassword)
			r.Delete("/2fa", s.handleResetTwoFactor)
		})
	})
	// These were an administrator's alone. A custom role can now grant each one by itself. They act
	// on the whole tenant, so someone limited to some devices can't have them.
	with := func(permission string) chi.Router { return r.With(requirePermission(permission), requireUnscoped) }
	with(auth.PermReportSend).Get("/report-schedules", s.handleListSchedules)
	with(auth.PermReportSend).Post("/report-schedules", s.handleCreateSchedule)
	with(auth.PermReportSend).With(validParam("scheduleID")).Delete("/report-schedules/{scheduleID}", s.handleDeleteSchedule)
	with(auth.PermConfigView).With(validDeviceID).Get("/devices/{id}/config", s.handleDeviceConfig)
	with(auth.PermConfigView).With(validDeviceID).Get("/devices/{id}/config/versions", s.handleConfigVersions)
	with(auth.PermConfigView).With(validDeviceID, validParam("versionID")).Get("/devices/{id}/config/versions/{versionID}", s.handleConfigVersion)
	with(auth.PermCollectors).Get("/collectors", s.handleListCollectors)
	with(auth.PermCollectors).Post("/collectors", s.handleCreateCollector)
	with(auth.PermCollectors).Get("/collectors/download", s.handleCollectorDownload)
	with(auth.PermCollectors).With(validParam("collectorID")).Delete("/collectors/{collectorID}", s.handleDeleteCollector)
	with(auth.PermDeviceGroups).Get("/groups", s.handleListGroups)
	with(auth.PermDeviceGroups).Post("/groups", s.handleSaveGroup)
	with(auth.PermDeviceGroups).Post("/groups/preview", s.handlePreviewGroup)
	with(auth.PermDeviceGroups).With(validParam("groupID")).Put("/groups/{groupID}", s.handleSaveGroup)
	with(auth.PermDeviceGroups).With(validParam("groupID")).Delete("/groups/{groupID}", s.handleDeleteGroup)
	with(auth.PermAuditView).Get("/audit", s.handleAudit)
	with(auth.PermAuditView).Get("/audit/export", s.handleAuditExport)
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if userFrom(r.Context()).Role != "admin" {
			writeError(w, http.StatusForbidden, "Only administrators can do this.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validUserID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !uuidPattern.MatchString(chi.URLParam(r, "userID")) {
			writeError(w, http.StatusNotFound, "User not found.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// accountError writes the right response for an account operation's error.
func accountError(w http.ResponseWriter, what string, err error) {
	var form auth.FormError
	var locked *auth.LockedError
	switch {
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.As(err, &locked):
		minutes := int(locked.RetryAfter.Minutes()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(int(locked.RetryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "Too many failed attempts. Try again in "+plural(minutes, "minute")+".")
	case errors.Is(err, auth.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "User not found.")
	default:
		slog.Error(what, "error", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
	}
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.auth.ListTokens(r.Context(), userFrom(r.Context()))
	if err != nil {
		accountError(w, "list tokens", err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user.ViaToken {
		writeError(w, http.StatusForbidden, "Tokens can't create more tokens.")
		return
	}
	var req struct {
		Name     string `json:"name"`
		ReadOnly bool   `json:"read_only"`
		Days     int    `json:"days"`
		// Limited makes the token able to change only what Permissions lists.
		Limited     bool     `json:"limited"`
		Permissions []string `json:"permissions"`
		Networks    []string `json:"networks"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	token, err := s.auth.CreateScopedToken(r.Context(), user, auth.TokenOptions{Name: req.Name, ReadOnly: req.ReadOnly, Days: req.Days,
		Limited: req.Limited, Permissions: req.Permissions, Networks: req.Networks}, clientOf(r).IP)
	if err != nil {
		accountError(w, "create token", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"token": token})
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeToken(r.Context(), userFrom(r.Context()), chi.URLParam(r, "tokenID"), clientOf(r).IP); err != nil {
		accountError(w, "revoke token", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.devices.Groups(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		accountError(w, "list groups", err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

// handlePreviewGroup lists the devices rules would pick now, before the group is saved.
func (s *Server) handlePreviewGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rules    []device.GroupRule `json:"rules"`
		MatchAny bool               `json:"match_any"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ids, err := s.devices.MatchingDevices(r.Context(), userFrom(r.Context()).TenantID, req.Rules, req.MatchAny)
	if err != nil {
		accountError(w, "preview group", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"devices": ids})
}

func (s *Server) handleSaveGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string             `json:"name"`
		Devices  []string           `json:"devices"`
		Rules    []device.GroupRule `json:"rules"`
		MatchAny bool               `json:"match_any"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Rules) == 0 {
		req.Rules = nil // chosen by hand
	}
	for _, id := range req.Devices {
		if !uuidPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "Unknown device.")
			return
		}
	}
	err := s.devices.SaveGroup(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "groupID"), req.Name, req.Devices, req.Rules, req.MatchAny)
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Group not found.")
		return
	}
	if err != nil {
		accountError(w, "save group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	err := s.devices.DeleteGroup(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "groupID"))
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Group not found.")
		return
	}
	if err != nil {
		accountError(w, "delete group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUserScope(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scoped bool          `json:"scoped"`
		Groups []string      `json:"groups"` // full access to these groups, as before access had levels
		Access []auth.Access `json:"access"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	access := req.Access
	for _, id := range req.Groups {
		access = append(access, auth.Access{Kind: "group", ID: id})
	}
	if len(access) > 500 {
		writeError(w, http.StatusBadRequest, "That's too many entries; use a device group instead.")
		return
	}
	for _, a := range access {
		if !uuidPattern.MatchString(a.ID) {
			writeError(w, http.StatusBadRequest, "Unknown group or device.")
			return
		}
	}
	if err := s.auth.SetUserScope(r.Context(), userFrom(r.Context()), chi.URLParam(r, "userID"), req.Scoped, access, clientOf(r).IP); err != nil {
		accountError(w, "set user scope", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func sessionToken(r *http.Request) string {
	token, _ := r.Context().Value(tokenKey).(string)
	return token
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.ChangePassword(r.Context(), userFrom(r.Context()), sessionToken(r), req.Current, req.New, clientOf(r)); err != nil {
		accountError(w, "change password", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	setup, err := s.auth.BeginTwoFactor(r.Context(), userFrom(r.Context()), req.Password, clientOf(r))
	if err != nil {
		accountError(w, "begin two-factor", err)
		return
	}
	writeJSON(w, http.StatusOK, setup)
}

func (s *Server) handleTwoFactorEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	codes, err := s.auth.EnableTwoFactor(r.Context(), userFrom(r.Context()), sessionToken(r), req.Code, clientOf(r))
	if err != nil {
		accountError(w, "enable two-factor", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (s *Server) handleTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.DisableTwoFactor(r.Context(), userFrom(r.Context()), req.Password, clientOf(r)); err != nil {
		accountError(w, "disable two-factor", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.auth.ListUsers(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		accountError(w, "list users", err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.AdminCreateUser(r.Context(), userFrom(r.Context()), req.Username, req.DisplayName, req.Role, req.Password, clientOf(r).IP); err != nil {
		accountError(w, "create user", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Disabled    bool   `json:"disabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.auth.UpdateUser(r.Context(), userFrom(r.Context()), chi.URLParam(r, "userID"), req.DisplayName, req.Role, req.Disabled, clientOf(r).IP)
	if err != nil {
		accountError(w, "update user", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.auth.ResetPassword(r.Context(), userFrom(r.Context()), chi.URLParam(r, "userID"), req.Password, clientOf(r).IP); err != nil {
		accountError(w, "reset password", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResetTwoFactor(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.ResetTwoFactor(r.Context(), userFrom(r.Context()), chi.URLParam(r, "userID"), clientOf(r).IP); err != nil {
		accountError(w, "reset two-factor", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if err != nil {
		before = 0
	}
	entries, err := s.auth.ListAudit(r.Context(), userFrom(r.Context()).TenantID, before, 100)
	if err != nil {
		accountError(w, "list audit log", err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleGetPreferences(w http.ResponseWriter, r *http.Request) {
	p, err := s.auth.Preferences(r.Context(), userFrom(r.Context()))
	if err != nil {
		s.fail(w, "read preferences", err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleSavePreferences(w http.ResponseWriter, r *http.Request) {
	var p auth.Preferences
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if !decodeJSON(w, r, &p) {
		return
	}
	saved, err := s.auth.SavePreferences(r.Context(), userFrom(r.Context()), p)
	if err != nil {
		accountError(w, "save preferences", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

// handleTenantProfile tells anyone signed in how their tenant uses NOCOne, so the app can use its
// words, such as Projects or Customers, and show the parts it uses.
func (s *Server) handleTenantProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.auth.GetTenantProfile(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "read tenant profile", err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleSaveTenantProfile(w http.ResponseWriter, r *http.Request) {
	var p auth.TenantProfile
	if !decodeJSON(w, r, &p) {
		return
	}
	saved, err := s.auth.SaveTenantProfile(r.Context(), userFrom(r.Context()), clientOf(r).IP, p)
	if err != nil {
		accountError(w, "save tenant profile", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

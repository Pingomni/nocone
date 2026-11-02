package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) accountRoutes(r chi.Router) {
	r.Post("/account/password", s.handleChangePassword)
	r.Post("/account/2fa/setup", s.handleTwoFactorSetup)
	r.Post("/account/2fa/enable", s.handleTwoFactorEnable)
	r.Post("/account/2fa/disable", s.handleTwoFactorDisable)
	r.Group(func(r chi.Router) {
		r.Use(requireAdmin)
		r.Get("/users", s.handleListUsers)
		r.Post("/users", s.handleCreateUser)
		r.Route("/users/{userID}", func(r chi.Router) {
			r.Use(validUserID)
			r.Patch("/", s.handleUpdateUser)
			r.Post("/password", s.handleResetPassword)
			r.Delete("/2fa", s.handleResetTwoFactor)
		})
		r.Get("/audit", s.handleAudit)
	})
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

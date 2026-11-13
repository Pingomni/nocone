package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/problem"
)

func (s *Server) problemRoutes(r chi.Router) {
	r.Get("/problems", s.handleListProblems)
	r.Get("/problems/settings", s.handleProblemSettings)
	r.With(requirePermission(auth.PermCheckSettings), requireUnscoped).Put("/problems/settings", s.handleSaveProblemSettings)
	// Checking everything would close problems on devices a scoped user can't see.
	r.With(requirePermission(auth.PermDevicesPoll), requireUnscoped).Post("/problems/scan", s.handleScanProblems)
	r.With(validParam("problemID")).Get("/problems/{problemID}", s.handleGetProblem)
	r.With(requirePermission(auth.PermAlertsAck), validParam("problemID")).Post("/problems/{problemID}/ack", s.handleAckProblem)
	r.With(requirePermission(auth.PermAlertsAck), validParam("problemID")).Post("/problems/{problemID}/close", s.handleCloseProblem)
	r.With(validDeviceID).Get("/devices/{id}/problems", s.handleListProblems)
	r.With(requirePermission(auth.PermDevicesPoll), validDeviceID).Post("/devices/{id}/problems/scan", s.handleScanProblems)
}

func (s *Server) handleListProblems(w http.ResponseWriter, r *http.Request) {
	var from, to *time.Time
	for name, into := range map[string]**time.Time{"from": &from, "to": &to} {
		if text := r.URL.Query().Get(name); text != "" {
			at, err := time.Parse(time.RFC3339, text)
			if err != nil {
				writeError(w, http.StatusBadRequest, "That date isn't valid.")
				return
			}
			*into = &at
		}
	}
	list, err := problem.NewStore(s.dbPool()).List(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"), r.URL.Query().Get("state") == "resolved", from, to)
	if err != nil {
		s.fail(w, "list problems", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetProblem(w http.ResponseWriter, r *http.Request) {
	detail, err := problem.NewStore(s.dbPool()).Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "problemID"))
	if errors.Is(err, problem.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That problem doesn't exist, or it is about devices you can't see.")
		return
	}
	if err != nil {
		s.fail(w, "get problem", err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleScanProblems(w http.ResponseWriter, r *http.Request) {
	result, err := problem.NewStore(s.dbPool()).Scan(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"), time.Now())
	if errors.Is(err, problem.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That device no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, "scan for problems", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleAckProblem(w http.ResponseWriter, r *http.Request) {
	err := problem.NewStore(s.dbPool()).Acknowledge(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "problemID"), time.Now())
	if errors.Is(err, problem.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That problem has already cleared.")
		return
	}
	if err != nil {
		s.fail(w, "acknowledge problem", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCloseProblem(w http.ResponseWriter, r *http.Request) {
	err := problem.NewStore(s.dbPool()).Close(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "problemID"), time.Now())
	if errors.Is(err, problem.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That problem has already cleared.")
		return
	}
	if err != nil {
		s.fail(w, "close problem", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProblemSettings lists every automatic check, its limits and what this tenant changed.
func (s *Server) handleProblemSettings(w http.ResponseWriter, r *http.Request) {
	var settings problem.Settings
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		settings, err = problem.LoadSettings(r.Context(), tx)
		return err
	})
	if err != nil {
		s.fail(w, "load problem settings", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": problem.Checks, "settings": settings})
}

func (s *Server) handleSaveProblemSettings(w http.ResponseWriter, r *http.Request) {
	var req problem.Settings
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		if err := problem.SaveSettings(r.Context(), tx, req); err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "problems.settings", "", clientOf(r).IP, map[string]any{"disabled": req.Disabled, "limits": req.Limits})
	})
	if err != nil {
		s.fail(w, "save problem settings", err)
		return
	}
	// Scan again now, so problems from a check just turned off close, and new limits apply.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := problem.NewStore(s.dbPool()).Scan(ctx, user.TenantID, "", time.Now()); err != nil {
			slog.Warn("scan after settings change", "error", err)
		}
	}()
	writeJSON(w, http.StatusOK, req)
}

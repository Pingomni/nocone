package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/problem"
)

func (s *Server) problemRoutes(r chi.Router) {
	r.Get("/problems", s.handleListProblems)
	// Checking everything would close problems on devices a scoped user can't see.
	r.With(requirePermission(auth.PermDevicesPoll), requireUnscoped).Post("/problems/scan", s.handleScanProblems)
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

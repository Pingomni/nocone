package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/dashboard"
)

func (s *Server) dashboardRoutes(r chi.Router) {
	r.Get("/dashboards", s.handleListDashboards)
	r.Post("/dashboards", s.handleCreateDashboard)
	r.With(validParam("dashboardID")).Put("/dashboards/{dashboardID}", s.handleUpdateDashboard)
	r.With(validParam("dashboardID")).Delete("/dashboards/{dashboardID}", s.handleDeleteDashboard)
}

func (s *Server) dashboardError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, dashboard.ErrNotFound):
		writeError(w, http.StatusNotFound, "That dashboard doesn't exist, or isn't yours to change.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, action, err)
	}
}

func (s *Server) handleListDashboards(w http.ResponseWriter, r *http.Request) {
	list, err := dashboard.NewStore(s.dbPool()).List(r.Context(), userFrom(r.Context()))
	if err != nil {
		s.dashboardError(w, "list dashboards", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateDashboard(w http.ResponseWriter, r *http.Request) {
	var input dashboard.Input
	if !decodeLargeJSON(w, r, &input) {
		return
	}
	if err := input.Validate(); err != nil {
		s.dashboardError(w, "validate dashboard", err)
		return
	}
	id, err := dashboard.NewStore(s.dbPool()).Create(r.Context(), userFrom(r.Context()), input)
	if err != nil {
		s.dashboardError(w, "create dashboard", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleUpdateDashboard(w http.ResponseWriter, r *http.Request) {
	var input dashboard.Input
	if !decodeLargeJSON(w, r, &input) {
		return
	}
	if err := input.Validate(); err != nil {
		s.dashboardError(w, "validate dashboard", err)
		return
	}
	if err := dashboard.NewStore(s.dbPool()).Update(r.Context(), userFrom(r.Context()), chi.URLParam(r, "dashboardID"), input); err != nil {
		s.dashboardError(w, "save dashboard", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	if err := dashboard.NewStore(s.dbPool()).Delete(r.Context(), userFrom(r.Context()), chi.URLParam(r, "dashboardID")); err != nil {
		s.dashboardError(w, "delete dashboard", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

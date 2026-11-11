package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/ingest"
)

const filterPreviewMessages = 5000

func (s *Server) syslogFilterRoutes(r chi.Router) {
	r.Get("/syslog/filters", s.handleListSyslogFilters)
	r.With(requirePermission(auth.PermSyslogFilters), requireUnscoped).Post("/syslog/filters", s.handleAddSyslogFilter)
	r.With(requirePermission(auth.PermSyslogFilters), requireUnscoped).Post("/syslog/filters/preview", s.handlePreviewSyslogFilter)
	r.With(requirePermission(auth.PermSyslogFilters), requireUnscoped, validParam("filterID")).Delete("/syslog/filters/{filterID}", s.handleDeleteSyslogFilter)
}

func (s *Server) syslogFilterError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, ingest.ErrUnknownFilter):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListSyslogFilters(w http.ResponseWriter, r *http.Request) {
	var list []ingest.SyslogFilter
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		list, err = ingest.ListSyslogFilters(r.Context(), tx)
		return err
	})
	if !s.syslogFilterError(w, "list syslog filters", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleAddSyslogFilter(w http.ResponseWriter, r *http.Request) {
	var f ingest.SyslogFilter
	if !decodeJSON(w, r, &f) {
		return
	}
	user := userFrom(r.Context())
	var id string
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		id, err = ingest.AddSyslogFilter(r.Context(), tx, user, clientOf(r).IP, f)
		return err
	})
	if !s.syslogFilterError(w, "add syslog filter", err) {
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	}
}

func (s *Server) handlePreviewSyslogFilter(w http.ResponseWriter, r *http.Request) {
	var f ingest.SyslogFilter
	if !decodeJSON(w, r, &f) {
		return
	}
	if f.Action == "" {
		f.Action = ingest.FilterDrop
	}
	var preview ingest.FilterPreview
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		preview, err = ingest.PreviewSyslogFilter(r.Context(), tx, f, filterPreviewMessages)
		return err
	})
	if !s.syslogFilterError(w, "preview syslog filter", err) {
		writeJSON(w, http.StatusOK, preview)
	}
}

func (s *Server) handleDeleteSyslogFilter(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return ingest.DeleteSyslogFilter(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "filterID"))
	})
	if !s.syslogFilterError(w, "delete syslog filter", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

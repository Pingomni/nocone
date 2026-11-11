package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
)

func (s *Server) deviceFieldRoutes(r chi.Router) {
	r.Get("/device-fields", s.handleListDeviceFields)
	r.With(requirePermission(auth.PermDeviceFields), requireUnscoped).Post("/device-fields", s.handleSaveDeviceField)
	r.With(requirePermission(auth.PermDeviceFields), requireUnscoped, validParam("fieldID")).Put("/device-fields/{fieldID}", s.handleSaveDeviceField)
	r.With(requirePermission(auth.PermDeviceFields), requireUnscoped, validParam("fieldID")).Delete("/device-fields/{fieldID}", s.handleDeleteDeviceField)
}

func (s *Server) deviceFieldError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, device.ErrUnknownField):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListDeviceFields(w http.ResponseWriter, r *http.Request) {
	list, err := s.devices.Fields(r.Context(), userFrom(r.Context()).TenantID)
	if !s.deviceFieldError(w, "list device fields", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleSaveDeviceField(w http.ResponseWriter, r *http.Request) {
	var f device.Field
	if !decodeJSON(w, r, &f) {
		return
	}
	f.ID = chi.URLParam(r, "fieldID")
	id, err := s.devices.SaveField(r.Context(), userFrom(r.Context()), clientOf(r).IP, f)
	if s.deviceFieldError(w, "save device field", err) {
		return
	}
	status := http.StatusOK
	if f.ID == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]string{"id": id})
}

func (s *Server) handleDeleteDeviceField(w http.ResponseWriter, r *http.Request) {
	err := s.devices.DeleteField(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "fieldID"))
	if !s.deviceFieldError(w, "delete device field", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleSetDeviceFields(w http.ResponseWriter, r *http.Request) {
	var values map[string]string
	if !decodeJSON(w, r, &values) {
		return
	}
	err := s.devices.SetFieldValues(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), values)
	if !s.deviceFieldError(w, "set device fields", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

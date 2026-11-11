package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/forward"
)

// UseForwarding gives the server the store of audit log destinations.
func (s *Server) UseForwarding(store *forward.Store) { s.forwarding = store }

func (s *Server) forwardingRoutes(r chi.Router) {
	// Where the audit log is sent is itself sensitive: whoever sets it reads everything in it.
	manage := r.With(requirePermission(auth.PermAuditForward), requireUnscoped, s.needForwarding)
	manage.Get("/audit/forwarders", s.handleListForwarders)
	manage.Post("/audit/forwarders", s.handleSaveForwarder)
	manage.Post("/audit/forwarders/test", s.handleTestForwarder)
	manage.With(validParam("forwarderID")).Put("/audit/forwarders/{forwarderID}", s.handleSaveForwarder)
	manage.With(validParam("forwarderID")).Delete("/audit/forwarders/{forwarderID}", s.handleDeleteForwarder)
}

func (s *Server) needForwarding(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.forwarding == nil {
			writeError(w, http.StatusServiceUnavailable, "Audit forwarding isn't available on this server.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) forwardingError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, forward.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListForwarders(w http.ResponseWriter, r *http.Request) {
	list, err := s.forwarding.List(r.Context(), userFrom(r.Context()).TenantID)
	if !s.forwardingError(w, "list audit forwarders", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleSaveForwarder(w http.ResponseWriter, r *http.Request) {
	var f forward.Forwarder
	if !decodeJSON(w, r, &f) {
		return
	}
	id, err := s.forwarding.Save(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "forwarderID"), f)
	if !s.forwardingError(w, "save audit forwarder", err) {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

// handleTestForwarder sends one made-up record, with the settings as typed. An id fills in a
// stored secret or token that wasn't typed again.
func (s *Server) handleTestForwarder(w http.ResponseWriter, r *http.Request) {
	var f forward.Forwarder
	if !decodeJSON(w, r, &f) {
		return
	}
	id := f.ID
	if !uuidPattern.MatchString(id) {
		id = ""
	}
	err := s.forwarding.Test(r.Context(), userFrom(r.Context()), id, f)
	if !s.forwardingError(w, "test audit forwarder", err) {
		writeJSON(w, http.StatusOK, map[string]string{"message": "A test record was sent and accepted."})
	}
}

func (s *Server) handleDeleteForwarder(w http.ResponseWriter, r *http.Request) {
	err := s.forwarding.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "forwarderID"))
	if !s.forwardingError(w, "delete audit forwarder", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

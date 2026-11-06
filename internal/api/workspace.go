package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/workspace"
)

func (s *Server) workspaceStore() *workspace.Store { return workspace.NewStore(s.dbPool()) }

func (s *Server) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	out, err := s.workspaceStore().Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"))
	if errors.Is(err, workspace.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, "read workspace", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWorkspaceMember(kind string, add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a := workspace.Actor{User: userFrom(r.Context()), IP: clientOf(r).IP}
		change := s.workspaceStore().Unassign
		if add {
			change = s.workspaceStore().Assign
		}
		err := change(r.Context(), a, chi.URLParam(r, "itemID"), kind, chi.URLParam(r, "memberID"))
		if errors.Is(err, workspace.ErrNotFound) {
			writeError(w, http.StatusNotFound, "That no longer exists.")
			return
		}
		if err != nil {
			s.fail(w, "change workspace", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) workspaceError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, workspace.ErrNotFound):
		writeError(w, http.StatusNotFound, "That no longer exists.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, action, err)
	}
}

func (s *Server) handleWorkspaceRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.workspaceStore().GetRules(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"))
	if err != nil {
		s.workspaceError(w, "read workspace rules", err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) handleSaveWorkspaceRules(w http.ResponseWriter, r *http.Request) {
	var in workspace.Rules
	if !decodeJSON(w, r, &in) {
		return
	}
	a := workspace.Actor{User: userFrom(r.Context()), IP: clientOf(r).IP}
	if err := s.workspaceStore().SaveRules(r.Context(), a, chi.URLParam(r, "itemID"), in); err != nil {
		s.workspaceError(w, "save workspace rules", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAffected says which customers or projects a device, or one of its ports, belongs to.
func (s *Server) handleAffected(w http.ResponseWriter, r *http.Request) {
	device, port := r.URL.Query().Get("device"), r.URL.Query().Get("port")
	if !uuidPattern.MatchString(device) || (port != "" && !uuidPattern.MatchString(port)) {
		writeError(w, http.StatusBadRequest, "Name a device, and optionally one of its ports.")
		return
	}
	list, err := s.workspaceStore().AffectedBy(r.Context(), userFrom(r.Context()).TenantID, device, port)
	if err != nil {
		s.fail(w, "work out who is affected", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

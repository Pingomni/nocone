package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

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

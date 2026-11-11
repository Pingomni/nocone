package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) actionRoutes(r chi.Router) {
	// Runs, and which actions exist, are for anyone who can approve them. Where an action goes and
	// what it carries are only for those who manage them.
	approve := r.With(requirePermission(auth.PermActionApprove), requireUnscoped)
	approve.Get("/response-actions", s.handleListActions)
	approve.Get("/response-actions/runs", s.handleListActionRuns)
	approve.With(validParam("runID")).Post("/response-actions/runs/{runID}/approve", s.handleDecideRun(true))
	approve.With(validParam("runID")).Post("/response-actions/runs/{runID}/reject", s.handleDecideRun(false))
	approve.With(validParam("runID")).Post("/response-actions/runs/{runID}/again", s.handleRunAgain)
	manage := r.With(requirePermission(auth.PermActionsManage), requireUnscoped)
	manage.Post("/response-actions", s.handleSaveAction)
	manage.Post("/response-actions/test", s.handleTestAction)
	manage.With(validParam("actionID")).Put("/response-actions/{actionID}", s.handleSaveAction)
	manage.With(validParam("actionID")).Delete("/response-actions/{actionID}", s.handleDeleteAction)
}

func actionError(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, alert.ErrActionState) {
		writeError(w, http.StatusConflict, "That run isn't waiting any more.")
		return
	}
	alertError(w, what, err)
}

func (s *Server) handleListActions(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	list, err := s.alerts.Actions(r.Context(), user.TenantID, user.Can(auth.PermActionsManage))
	if err != nil {
		actionError(w, "list response actions", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleListActionRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.alerts.ActionRuns(r.Context(), userFrom(r.Context()).TenantID, 200)
	if err != nil {
		actionError(w, "list response action runs", err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleSaveAction(w http.ResponseWriter, r *http.Request) {
	var a alert.Action
	if !decodeJSON(w, r, &a) {
		return
	}
	id, err := s.alerts.SaveAction(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "actionID"), a)
	if err != nil {
		actionError(w, "save response action", err)
		return
	}
	status := http.StatusOK
	if chi.URLParam(r, "actionID") == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]string{"id": id})
}

// handleTestAction sends the request once with a sample alert. With an id and no settings, it
// tests the action as saved.
func (s *Server) handleTestAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string              `json:"id"`
		Config *alert.ActionConfig `json:"config"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user := userFrom(r.Context())
	var cfg alert.ActionConfig
	switch {
	case req.Config != nil:
		cfg = *req.Config
		if cfg.Secret == "" && uuidPattern.MatchString(req.ID) {
			if stored, err := s.alerts.StoredConfig(r.Context(), user.TenantID, req.ID); err == nil {
				cfg.Secret = stored.Secret
			}
		}
	case uuidPattern.MatchString(req.ID):
		stored, err := s.alerts.StoredConfig(r.Context(), user.TenantID, req.ID)
		if err != nil {
			actionError(w, "read response action", err)
			return
		}
		cfg = stored
	default:
		writeError(w, http.StatusBadRequest, "Enter where the action goes.")
		return
	}
	message, err := s.alerts.TestAction(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, sentenceCase(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": message})
}

func sentenceCase(text string) string {
	if text == "" {
		return "It failed."
	}
	out := []rune(text)
	if out[0] >= 'a' && out[0] <= 'z' {
		out[0] -= 'a' - 'A'
	}
	if last := out[len(out)-1]; last != '.' && last != '?' && last != '!' {
		out = append(out, '.')
	}
	return string(out)
}

func (s *Server) handleDeleteAction(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.DeleteAction(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "actionID")); err != nil {
		actionError(w, "delete response action", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDecideRun(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.alerts.DecideRun(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "runID"), approve); err != nil {
			actionError(w, "decide response action", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleRunAgain(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.RunAgain(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "runID")); err != nil {
		actionError(w, "run response action again", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

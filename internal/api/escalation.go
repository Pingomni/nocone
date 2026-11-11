package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
)

func (s *Server) escalationRoutes(r chi.Router) {
	// Anyone who can see rules can see the chains they follow; changing them goes with channels.
	r.Get("/escalation-policies", s.handleListEscalationPolicies)
	manage := r.With(requirePermission(auth.PermNotifications), requireUnscoped)
	manage.Post("/escalation-policies", s.handleSaveEscalationPolicy)
	manage.With(validParam("policyID")).Put("/escalation-policies/{policyID}", s.handleSaveEscalationPolicy)
	manage.With(validParam("policyID")).Delete("/escalation-policies/{policyID}", s.handleDeleteEscalationPolicy)
}

func (s *Server) handleListEscalationPolicies(w http.ResponseWriter, r *http.Request) {
	list, err := s.alerts.EscalationPolicies(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		alertError(w, "list escalation policies", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveEscalationPolicy(w http.ResponseWriter, r *http.Request) {
	var p alert.EscalationPolicy
	if !decodeJSON(w, r, &p) {
		return
	}
	id, err := s.alerts.SaveEscalationPolicy(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "policyID"), p)
	if err != nil {
		alertError(w, "save escalation policy", err)
		return
	}
	status := http.StatusOK
	if chi.URLParam(r, "policyID") == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]string{"id": id})
}

func (s *Server) handleDeleteEscalationPolicy(w http.ResponseWriter, r *http.Request) {
	if err := s.alerts.DeleteEscalationPolicy(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "policyID")); err != nil {
		alertError(w, "delete escalation policy", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAccountPermissions lists what the signed-in person may do beyond reading, in the order to
// show it, so they can limit a token to part of it.
func (s *Server) handleAccountPermissions(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	out := []item{}
	for _, id := range auth.PermissionOrder {
		if user.Can(id) {
			out = append(out, item{id, auth.Permissions[id]})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

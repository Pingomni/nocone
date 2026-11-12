package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/update"
)

// UseUpdates gives the server the checker for new releases.
func (s *Server) UseUpdates(checker *update.Checker) { s.updates = checker }

// updateRoutes are for platform administrators: installing a release changes the whole machine.
func (s *Server) updateRoutes(r chi.Router) {
	r.Get("/platform/update", s.handleUpdateInfo)
	r.Post("/platform/update/check", s.handleUpdateCheck)
	r.Post("/platform/update", s.handleUpdateStart)
}

func (s *Server) needUpdates(w http.ResponseWriter) bool {
	if s.updates == nil {
		writeError(w, http.StatusServiceUnavailable, "Updates aren't available on this server.")
		return false
	}
	return true
}

func (s *Server) handleUpdateInfo(w http.ResponseWriter, r *http.Request) {
	if s.needUpdates(w) {
		writeJSON(w, http.StatusOK, s.updates.Info(r.Context(), false))
	}
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.needUpdates(w) {
		writeJSON(w, http.StatusOK, s.updates.Info(r.Context(), true))
	}
}

func (s *Server) handleUpdateStart(w http.ResponseWriter, r *http.Request) {
	if !s.needUpdates(w) {
		return
	}
	user := userFrom(r.Context())
	version, err := s.updates.Request(r.Context(), user.Username)
	if err != nil {
		// Every reason is already in words for the person, with nothing secret in it.
		writeError(w, http.StatusConflict, sentenceCase(err.Error()))
		return
	}
	from := s.updates.Info(r.Context(), false).Current
	if err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "installation.update", version, clientOf(r).IP, map[string]any{"from": from, "to": version})
	}); err != nil {
		s.fail(w, "record update", err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.updates.Info(r.Context(), false))
}

package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/flow"
)

func (s *Server) ddosRoutes(r chi.Router) {
	r.Get("/ddos", s.handleDDoS)
	r.With(requirePermission(auth.PermDDoSSettings), requireUnscoped).Put("/ddos/settings", s.handleDDoSSettings)
}

// handleDDoS returns the tenant's detection settings and its attacks: those going on, then the
// most recent.
func (s *Server) handleDDoS(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > 90 {
		days = 30
	}
	var out struct {
		Settings flow.Settings `json:"settings"`
		Events   []flow.Event  `json:"events"`
	}
	err = db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		var err error
		if out.Settings, err = flow.LoadSettings(r.Context(), tx); err != nil {
			return err
		}
		out.Events, err = flow.Events(r.Context(), tx, time.Now().AddDate(0, 0, -days), 500)
		return err
	})
	if err != nil {
		s.fail(w, "read ddos events", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDDoSSettings(w http.ResponseWriter, r *http.Request) {
	var in flow.Settings
	if !decodeJSON(w, r, &in) {
		return
	}
	switch {
	case in.MinPPS < 100 || in.MinPPS > 1000000000:
		writeError(w, http.StatusBadRequest, "The minimum packet rate must be between 100 and 1,000,000,000 packets a second.")
		return
	case in.MinMbps < 1 || in.MinMbps > 10000000:
		writeError(w, http.StatusBadRequest, "The minimum traffic must be between 1 and 10,000,000 Mbps.")
		return
	case in.Factor < 1.5 || in.Factor > 100:
		writeError(w, http.StatusBadRequest, "How far above usual must be between 1.5 and 100 times.")
		return
	case len(in.Networks) > 20000:
		writeError(w, http.StatusBadRequest, "The list of networks is too long.")
		return
	}
	if _, err := flow.ParseNetworks(in.Networks); err != nil {
		writeError(w, http.StatusBadRequest, "Networks, "+err.Error()+".")
		return
	}
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		if err := flow.SaveSettings(r.Context(), tx, in); err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "ddos.settings", "DDoS detection", clientOf(r).IP,
			map[string]any{"enabled": in.Enabled, "min_pps": in.MinPPS, "min_mbps": in.MinMbps, "factor": in.Factor, "networks": in.Networks})
	})
	if err != nil {
		s.fail(w, "save ddos settings", err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

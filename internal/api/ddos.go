package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/flow"
	"github.com/Pingomni/nocone/internal/mitigate"
)

func (s *Server) ddosRoutes(r chi.Router) {
	r.Get("/ddos", s.handleDDoS)
	r.With(requirePermission(auth.PermDDoSSettings), requireUnscoped).Put("/ddos/settings", s.handleDDoSSettings)
	r.Get("/ddos/mitigation", s.handleMitigation)
	settings := r.With(requirePermission(auth.PermDDoSSettings), requireUnscoped)
	settings.Put("/ddos/mitigation/settings", s.handleMitigationSettings)
	settings.Post("/ddos/mitigation/peers", s.handleSavePeer)
	settings.With(validParam("peerID")).Put("/ddos/mitigation/peers/{peerID}", s.handleSavePeer)
	settings.With(validParam("peerID")).Delete("/ddos/mitigation/peers/{peerID}", s.handleDeletePeer)
	act := r.With(requirePermission(auth.PermDDoSMitigate), requireUnscoped)
	act.Post("/ddos/mitigations", s.handleStartMitigation)
	act.With(validParam("mitigationID")).Post("/ddos/mitigations/{mitigationID}/stop", s.handleStopMitigation)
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
	case in.MinSources != 0 && (in.MinSources < 10 || in.MinSources > 10000000):
		writeError(w, http.StatusBadRequest, "The number of different addresses must be 0 to turn the rule off, or between 10 and 10,000,000.")
		return
	case in.MinSynPPS != 0 && (in.MinSynPPS < 10 || in.MinSynPPS > 1000000000):
		writeError(w, http.StatusBadRequest, "New connections a second must be 0 to turn the rule off, or between 10 and 1,000,000,000.")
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
			map[string]any{"enabled": in.Enabled, "min_pps": in.MinPPS, "min_mbps": in.MinMbps, "factor": in.Factor, "networks": in.Networks, "watch_ports": in.WatchPorts, "min_sources": in.MinSources, "min_syn_pps": in.MinSynPPS})
	})
	if err != nil {
		s.fail(w, "save ddos settings", err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) mitigationError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, mitigate.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

// handleMitigation returns blackholes, and for those who may change them, the settings and routers.
func (s *Server) handleMitigation(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	var out struct {
		Settings    mitigate.Settings     `json:"settings"`
		Peers       []mitigate.Peer       `json:"peers"`
		Mitigations []mitigate.Mitigation `json:"mitigations"`
	}
	out.Peers = []mitigate.Peer{}
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		if out.Settings, err = mitigate.LoadSettings(r.Context(), tx); err != nil {
			return err
		}
		if user.Can(auth.PermDDoSSettings) && !user.Scoped {
			if out.Peers, err = mitigate.Peers(r.Context(), tx); err != nil {
				return err
			}
		}
		out.Mitigations, err = mitigate.Mitigations(r.Context(), tx, 200)
		return err
	})
	if !s.mitigationError(w, "read ddos mitigation", err) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) handleMitigationSettings(w http.ResponseWriter, r *http.Request) {
	var in mitigate.Settings
	if !decodeJSON(w, r, &in) {
		return
	}
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return mitigate.SaveSettings(r.Context(), tx, user, clientOf(r).IP, in)
	})
	if !s.mitigationError(w, "save ddos mitigation settings", err) {
		writeJSON(w, http.StatusOK, in)
	}
}

func (s *Server) handleSavePeer(w http.ResponseWriter, r *http.Request) {
	var in mitigate.Peer
	if !decodeJSON(w, r, &in) {
		return
	}
	user := userFrom(r.Context())
	var id string
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		id, err = mitigate.SavePeer(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "peerID"), in)
		return err
	})
	if !s.mitigationError(w, "save bgp peer", err) {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handleDeletePeer(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return mitigate.DeletePeer(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "peerID"))
	})
	if !s.mitigationError(w, "delete bgp peer", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleStartMitigation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target  string `json:"target"`
		Minutes int    `json:"minutes"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	user := userFrom(r.Context())
	var id string
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		id, err = mitigate.Start(r.Context(), tx, user, clientOf(r).IP, in.Target, in.Minutes)
		return err
	})
	if !s.mitigationError(w, "start blackhole", err) {
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	}
}

func (s *Server) handleStopMitigation(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return mitigate.Stop(r.Context(), tx, user, clientOf(r).IP, chi.URLParam(r, "mitigationID"))
	})
	if !s.mitigationError(w, "end blackhole", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

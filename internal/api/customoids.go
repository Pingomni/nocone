package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/poller"
)

// OIDReader reads one OID from a device straight away.
type OIDReader interface {
	ReadOID(ctx context.Context, deviceID, oid string) (poller.OIDReading, error)
}

// UseOIDReader attaches what tries a custom OID on a device. Without it, trying isn't available.
func (s *Server) UseOIDReader(reader OIDReader) { s.oidReader = reader }

func (s *Server) customOIDRoutes(r chi.Router) {
	r.Route("/custom-oids", func(r chi.Router) {
		manage := requirePermission(auth.PermDevicesManage)
		r.Get("/", s.handleListCustomOIDs)
		r.With(manage, requireUnscoped).Post("/", s.handleSaveCustomOID)
		r.With(manage).Post("/test", s.handleTestCustomOID)
		r.With(manage, requireUnscoped, validParam("oidID")).Put("/{oidID}", s.handleSaveCustomOID)
		r.With(manage, requireUnscoped, validParam("oidID")).Delete("/{oidID}", s.handleDeleteCustomOID)
	})
}

func (s *Server) customOIDError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, device.ErrOIDNotFound):
		writeError(w, http.StatusNotFound, "That custom OID no longer exists.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, action, err)
	}
}

func (s *Server) handleListCustomOIDs(w http.ResponseWriter, r *http.Request) {
	list, err := s.devices.CustomOIDs(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.customOIDError(w, "list custom OIDs", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveCustomOID(w http.ResponseWriter, r *http.Request) {
	var in device.CustomOID
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.DeviceIDs) > 5000 {
		writeError(w, http.StatusBadRequest, "Choose fewer devices.")
		return
	}
	in.ID = chi.URLParam(r, "oidID")
	saved, err := s.devices.SaveCustomOID(r.Context(), userFrom(r.Context()), clientOf(r).IP, in)
	if err != nil {
		s.customOIDError(w, "save custom OID", err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteCustomOID(w http.ResponseWriter, r *http.Request) {
	if err := s.devices.DeleteCustomOID(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "oidID")); err != nil {
		s.customOIDError(w, "delete custom OID", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTestCustomOID reads an OID from one device now, to show what it holds before it's saved.
func (s *Server) handleTestCustomOID(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceID string `json:"device_id"`
		OID      string `json:"oid"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	check := device.CustomOID{Name: "test", OID: in.OID}
	if err := check.Check(); err != nil {
		s.customOIDError(w, "test custom OID", err)
		return
	}
	if !uuidPattern.MatchString(in.DeviceID) {
		writeError(w, http.StatusBadRequest, "Choose a device to try it on.")
		return
	}
	if s.oidReader == nil {
		writeError(w, http.StatusNotFound, "Trying an OID isn't available on this server.")
		return
	}
	// The device must be one this person can see.
	d, err := s.devices.Get(r.Context(), userFrom(r.Context()).TenantID, in.DeviceID)
	if err != nil {
		s.fail(w, "get device", err)
		return
	}
	if d.CollectorSite != "" {
		writeError(w, http.StatusConflict, "This device is polled from a remote site, which this server can't reach directly. Save the OID and its first reading appears after the next poll.")
		return
	}
	if d.SNMPVersion == "none" {
		writeError(w, http.StatusBadRequest, "This device is monitored by ping only, so it has no SNMP to read.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	reading, err := s.oidReader.ReadOID(ctx, in.DeviceID, check.OID)
	switch {
	case errors.Is(err, poller.ErrNoSuchOID):
		writeError(w, http.StatusUnprocessableEntity, "The device answered, but has nothing at that OID. Check the number, and that it ends with the right index, such as .0 for a single value.")
		return
	case err != nil:
		slog.Debug("test custom OID", "device", in.DeviceID, "error", err)
		writeError(w, http.StatusBadGateway, "The device didn't answer.")
		return
	}
	writeJSON(w, http.StatusOK, reading)
}

package api

import (
	"fmt"
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/gnmi"
)

const (
	maxTelemetryPath = 1024
	// maxTelemetryRows keeps the page usable on a device that streams thousands of values.
	maxTelemetryRows = 500
)

// TelemetryValue is the latest number streamed for one path.
type TelemetryValue struct {
	Path  string  `json:"path"`
	Value float64 `json:"value"`
}

// handleDeviceTelemetry lists what a device has streamed lately. Unlike its settings, anyone who
// can see the device can read this, as with its other graphs.
func (s *Server) handleDeviceTelemetry(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	query := fmt.Sprintf(`last_over_time(nocone_gnmi_value{tenant="%s",device="%s"}[15m])`, user.TenantID, id)
	values, err := s.metrics.QueryVector(r.Context(), query, "path")
	if err != nil {
		s.fail(w, "read telemetry", err)
		return
	}
	rows := make([]TelemetryValue, 0, len(values))
	for path, value := range values {
		rows = append(rows, TelemetryValue{Path: path, Value: value})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Path < rows[j].Path })
	if len(rows) > maxTelemetryRows {
		rows = rows[:maxTelemetryRows]
	}
	writeJSON(w, http.StatusOK, rows)
}

// UseGNMI attaches streaming telemetry.
func (s *Server) UseGNMI(store *gnmi.Store) { s.gnmi = store }

// gnmiDevice checks that the device is in this tenant, and that the user may see it.
func (s *Server) gnmiDevice(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if s.gnmi == nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return "", false
	}
	if _, err := s.devices.Get(r.Context(), userFrom(r.Context()).TenantID, id); err != nil {
		writeError(w, http.StatusNotFound, "Device not found.")
		return "", false
	}
	return id, true
}

func (s *Server) handleGetGNMI(w http.ResponseWriter, r *http.Request) {
	id, ok := s.gnmiDevice(w, r)
	if !ok {
		return
	}
	info, err := s.gnmi.Get(r.Context(), userFrom(r.Context()).TenantID, id)
	if err != nil {
		s.fail(w, "read gNMI target", err)
		return
	}
	if info == nil {
		writeError(w, http.StatusNotFound, "Streaming isn't set up for this device.")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleSaveGNMI(w http.ResponseWriter, r *http.Request) {
	id, ok := s.gnmiDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Address  string   `json:"address"`
		Username string   `json:"username"`
		Password string   `json:"password"`
		Paths    []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.gnmi.Save(r.Context(), userFrom(r.Context()).TenantID, id, req.Address, gnmi.Credentials{Username: req.Username, Password: req.Password}, req.Paths)
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteGNMI(w http.ResponseWriter, r *http.Request) {
	id, ok := s.gnmiDevice(w, r)
	if !ok {
		return
	}
	if err := s.gnmi.Delete(r.Context(), userFrom(r.Context()).TenantID, id); err != nil {
		s.fail(w, "delete gNMI target", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

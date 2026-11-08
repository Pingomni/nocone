package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/configbackup"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// UseConfigBackup attaches an Oxidized server, which keeps device configuration backups. A nil store
// leaves the feature off.
func (s *Server) UseConfigBackup(store *configbackup.Store) { s.configs.Store(store) }

func (s *Server) handleIntegrations(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"config_backup": s.configs.Load() != nil})
}

// configDevice checks that the feature is on and the device can be seen.
func (s *Server) configDevice(w http.ResponseWriter, r *http.Request) (device.Device, bool) {
	if s.configs.Load() == nil {
		writeError(w, http.StatusNotFound, "Configuration backup isn't set up.")
		return device.Device{}, false
	}
	d, err := s.devices.Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Device not found.")
		return device.Device{}, false
	}
	return d, true
}

// auditConfigView records that someone read a configuration, and must succeed before it's shown.
func (s *Server) auditConfigView(w http.ResponseWriter, r *http.Request, d device.Device) bool {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "device.config_view", deviceLabel(d), clientOf(r).IP, nil)
	})
	if err != nil {
		s.fail(w, "record configuration view", err)
		return false
	}
	return true
}

// writeConfigText sends plain text with no sniffing: a configuration is data, and must never run as a page.
func writeConfigText(w http.ResponseWriter, text []byte) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := w.Write(text); err != nil {
		slog.Debug("write configuration", "error", err)
	}
}

// handleDeviceConfig shows a device's backed-up configuration, and keeps it if it's new. It's limited
// to administrators and recorded, because configurations hold passwords, even for users who can see the device.
func (s *Server) handleDeviceConfig(w http.ResponseWriter, r *http.Request) {
	d, ok := s.configDevice(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	config, err := s.configs.Load().Fetch(ctx, userFrom(r.Context()).TenantID, d.DisplayName, d.SysName, d.Host)
	if errors.Is(err, configbackup.ErrNotFound) {
		writeError(w, http.StatusNotFound, "The backup server has no configuration for this device.")
		return
	}
	if err != nil {
		slog.Warn("read configuration backup", "device", d.ID, "error", err)
		writeError(w, http.StatusBadGateway, "The configuration backup server isn't answering.")
		return
	}
	if !s.auditConfigView(w, r, d) {
		return
	}
	if _, err := s.configs.Load().Record(r.Context(), userFrom(r.Context()).TenantID, d.ID, config); err != nil {
		slog.Error("store configuration", "device", d.ID, "error", err)
	}
	writeConfigText(w, config)
}

// handleConfigVersions lists when a device's configuration changed, which holds no secrets, but it stays
// with the rest of this feature.
func (s *Server) handleConfigVersions(w http.ResponseWriter, r *http.Request) {
	d, ok := s.configDevice(w, r)
	if !ok {
		return
	}
	versions, err := s.configs.Load().Versions(r.Context(), userFrom(r.Context()).TenantID, d.ID)
	if err != nil {
		s.fail(w, "list configuration versions", err)
		return
	}
	writeJSON(w, http.StatusOK, versions)
}

func (s *Server) handleConfigVersion(w http.ResponseWriter, r *http.Request) {
	d, ok := s.configDevice(w, r)
	if !ok {
		return
	}
	current, previous, hasPrevious, err := s.configs.Load().Text(r.Context(), userFrom(r.Context()).TenantID, d.ID, chi.URLParam(r, "versionID"))
	if errors.Is(err, configbackup.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That version no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, "read configuration version", err)
		return
	}
	if !s.auditConfigView(w, r, d) {
		return
	}
	if r.URL.Query().Get("view") != "diff" {
		writeConfigText(w, []byte(current))
		return
	}
	if !hasPrevious {
		writeError(w, http.StatusNotFound, "This is the first version, so there's nothing to compare it with.")
		return
	}
	text, _, _, comparable := configbackup.Diff(previous, current)
	if !comparable {
		writeError(w, http.StatusUnprocessableEntity, "These versions are too different to compare.")
		return
	}
	writeConfigText(w, []byte(text))
}

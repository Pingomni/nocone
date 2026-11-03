package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

const maxConfigBytes = 16 << 20

// UseOxidized links to an Oxidized server, which keeps device configuration backups. NOCOne only
// reads from it, so it never holds a device's login.
func (s *Server) UseOxidized(address string) { s.oxidized = strings.TrimRight(address, "/") }

func (s *Server) handleIntegrations(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"config_backup": s.oxidized != ""})
}

// handleDeviceConfig shows a device's backed-up configuration. It's limited to administrators and
// recorded, because configurations hold passwords, even for users who can see the device.
func (s *Server) handleDeviceConfig(w http.ResponseWriter, r *http.Request) {
	if s.oxidized == "" {
		writeError(w, http.StatusNotFound, "Configuration backup isn't set up.")
		return
	}
	user := userFrom(r.Context())
	d, err := s.devices.Get(r.Context(), user.TenantID, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "Device not found.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	// Oxidized knows a device by the name in its own list, so try the likely ones.
	var config []byte
	found := false
	for _, name := range []string{d.DisplayName, d.SysName, d.Host} {
		if name == "" {
			continue
		}
		config, err = s.fetchConfig(ctx, name)
		if err == nil {
			found = true
			break
		}
		if !errors.Is(err, errNoConfig) {
			slog.Warn("read configuration backup", "device", d.ID, "error", err)
			writeError(w, http.StatusBadGateway, "The configuration backup server isn't answering.")
			return
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "The backup server has no configuration for this device.")
		return
	}
	err = db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "device.config_view", deviceLabel(d), clientOf(r).IP, nil)
	})
	if err != nil {
		s.fail(w, "record configuration view", err)
		return
	}
	// Plain text and no sniffing: a configuration is data, and must never run as a page.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := w.Write(config); err != nil {
		slog.Debug("write configuration", "error", err)
	}
}

var errNoConfig = errors.New("no configuration")

func (s *Server) fetchConfig(ctx context.Context, name string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.oxidized+"/node/fetch/"+url.PathEscape(name), nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusInternalServerError {
		return nil, errNoConfig // Oxidized answers 500 for a node it doesn't know
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxConfigBytes))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || strings.HasPrefix(string(data), "node not found") {
		return nil, errNoConfig
	}
	return data, nil
}

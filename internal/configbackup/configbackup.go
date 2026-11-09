// Package configbackup reads device configurations from Oxidized and keeps each distinct version,
// so that changes can be seen even when Oxidized's own storage has no history.
package configbackup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

const (
	maxConfigBytes = 16 << 20
	// keepVersions is per device. Configurations are encrypted and rarely change, so this is years
	// of history for most, and a limit for a device that changes on every read.
	keepVersions  = 50
	checkInterval = time.Hour
	fetchTimeout  = 20 * time.Second
)

// ErrNotFound means the backup server has nothing for the device.
var ErrNotFound = errors.New("no configuration")

// Store reads from Oxidized and keeps versions. NOCOne only reads from Oxidized, so it never holds
// a device's login.
type Store struct {
	pool    *pgxpool.Pool
	box     *secret.Box
	address string
	client  *http.Client

	nodesMu sync.Mutex
	nodes   []oxidizedNode
	nodesAt time.Time
}

// oxidizedNode is one entry of Oxidized's node list.
type oxidizedNode struct {
	Name  string `json:"name"`
	IP    string `json:"ip"`
	Group string `json:"group"`
}

// NewStore returns nil if no address is set, meaning that the feature is off.
func NewStore(pool *pgxpool.Pool, box *secret.Box, address string) *Store {
	if address == "" {
		return nil
	}
	return &Store{pool: pool, box: box, address: strings.TrimRight(address, "/"), client: &http.Client{Timeout: fetchTimeout}}
}

// Fetch asks for a tenant's device by each of its names in turn, as Oxidized knows it by the name
// in its own list.
//
// One Oxidized serves the whole installation, and device names and addresses are chosen by each
// tenant. Once there is more than one tenant, a device is therefore looked up only in the Oxidized
// group named after its tenant, which the platform administrator chose, so one tenant can't name a
// device after another tenant's router and read its configuration.
func (s *Store) Fetch(ctx context.Context, tenantID string, names ...string) ([]byte, error) {
	group, err := s.groupOf(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		// Oxidized may find a node by name or address wherever it is, whatever group the request
		// names, so the node is first confirmed to be in this tenant's group.
		if group != "" {
			inGroup, err := s.inGroup(ctx, group, name)
			if err != nil {
				return nil, err
			}
			if !inGroup {
				continue
			}
		}
		config, err := s.fetchOne(ctx, group, name)
		if err == nil {
			return config, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	return nil, ErrNotFound
}

// inGroup says whether Oxidized lists a node with this name or address in the group. The list is
// read at most once a minute.
func (s *Store) inGroup(ctx context.Context, group, name string) (bool, error) {
	s.nodesMu.Lock()
	defer s.nodesMu.Unlock()
	if time.Since(s.nodesAt) > time.Minute {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.address+"/nodes.json", nil)
		if err != nil {
			return false, err
		}
		res, err := s.client.Do(req)
		if err != nil {
			return false, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return false, fmt.Errorf("node list: status %d", res.StatusCode)
		}
		var nodes []oxidizedNode
		if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&nodes); err != nil {
			return false, fmt.Errorf("node list: %w", err)
		}
		s.nodes, s.nodesAt = nodes, time.Now()
	}
	for _, n := range s.nodes {
		if n.Group == group && (n.Name == name || n.IP == name) {
			return true, nil
		}
	}
	return false, nil
}

// groupOf returns the Oxidized group of a tenant, or "" on an installation with a single tenant.
func (s *Store) groupOf(ctx context.Context, tenantID string) (string, error) {
	var name string
	var tenants int
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name, (SELECT count(*) FROM tenants) FROM tenants WHERE id = $1`, tenantID).Scan(&name, &tenants)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil || tenants <= 1 {
		return "", err
	}
	return name, nil
}

func (s *Store) fetchOne(ctx context.Context, group, name string) ([]byte, error) {
	path := "/node/fetch/" + url.PathEscape(name)
	if group != "" {
		path = "/node/fetch/" + url.PathEscape(group) + "/" + url.PathEscape(name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.address+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusInternalServerError {
		return nil, ErrNotFound // Oxidized answers 500 for a node it doesn't know
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxConfigBytes))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || strings.HasPrefix(string(data), "node not found") {
		return nil, ErrNotFound
	}
	return data, nil
}

// Version describes one stored configuration, without its text.
type Version struct {
	ID        string    `json:"id"`
	FetchedAt time.Time `json:"fetched_at"`
	Lines     int       `json:"lines"`
	Added     int       `json:"added"`
	Removed   int       `json:"removed"`
}

// Versions lists a device's history, newest first.
func (s *Store) Versions(ctx context.Context, tenantID, deviceID string) ([]Version, error) {
	out := []Version{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, fetched_at, lines, added, removed FROM device_configs WHERE device_id = $1 ORDER BY fetched_at DESC, id`, deviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v Version
			if err := rows.Scan(&v.ID, &v.FetchedAt, &v.Lines, &v.Added, &v.Removed); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

// Text returns one version, and the one before it if there is one.
func (s *Store) Text(ctx context.Context, tenantID, deviceID, versionID string) (current, previous string, hasPrevious bool, err error) {
	var sealed, older []byte
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var at time.Time
		if err := tx.QueryRow(ctx, `SELECT sealed, fetched_at FROM device_configs WHERE id = $1 AND device_id = $2`, versionID, deviceID).Scan(&sealed, &at); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT sealed FROM device_configs WHERE device_id = $1 AND fetched_at < $2 ORDER BY fetched_at DESC LIMIT 1`, deviceID, at).Scan(&older)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, ErrNotFound
	}
	if err != nil {
		return "", "", false, err
	}
	plain, err := s.box.Open(sealed, sealContext(deviceID))
	if err != nil {
		return "", "", false, err
	}
	if older != nil {
		before, err := s.box.Open(older, sealContext(deviceID))
		if err != nil {
			return "", "", false, err
		}
		return string(plain), string(before), true, nil
	}
	return string(plain), "", false, nil
}

func sealContext(deviceID string) string { return "config:" + deviceID }

// Record stores a configuration if it differs from the latest one, and notes the change on the device.
func (s *Store) Record(ctx context.Context, tenantID, deviceID string, config []byte) (changed bool, err error) {
	digest := sha256.Sum256(config)
	sealed, err := s.box.Seal(config, sealContext(deviceID))
	if err != nil {
		return false, err
	}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		// With several servers, only one records a given change.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('config:' || $1))`, deviceID); err != nil {
			return err
		}
		var lastDigest, lastSealed []byte
		err := tx.QueryRow(ctx, `SELECT digest, sealed FROM device_configs WHERE device_id = $1 ORDER BY fetched_at DESC LIMIT 1`, deviceID).Scan(&lastDigest, &lastSealed)
		first := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !first {
			return err
		}
		if !first && string(lastDigest) == string(digest[:]) {
			return nil
		}
		added, removed := 0, 0
		if !first {
			before, err := s.box.Open(lastSealed, sealContext(deviceID))
			if err != nil {
				return err
			}
			_, added, removed, _ = Diff(string(before), string(config))
		}
		lines := len(splitLines(string(config)))
		if _, err := tx.Exec(ctx, `INSERT INTO device_configs (tenant_id, device_id, digest, sealed, lines, added, removed) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			tenantID, deviceID, digest[:], sealed, lines, added, removed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM device_configs WHERE device_id = $1 AND id NOT IN (
				SELECT id FROM device_configs WHERE device_id = $1 ORDER BY fetched_at DESC LIMIT $2)`, deviceID, keepVersions); err != nil {
			return err
		}
		changed = !first
		if changed {
			_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, 'warning', $3)`, tenantID, deviceID,
				fmt.Sprintf("Configuration changed: %d lines added, %d removed", added, removed))
			return err
		}
		return nil
	})
	return changed, err
}

// Run checks every device on a schedule. Several servers can run it: the work repeats, but
// Record stores each change once.
func (s *Store) Run(ctx context.Context) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := s.CheckAll(ctx); err != nil && ctx.Err() == nil {
			slog.Error("check configurations", "error", err)
		}
		timer.Reset(checkInterval)
	}
}

// CheckAll reads each device's configuration once.
func (s *Store) CheckAll(ctx context.Context) error {
	type target struct{ id, tenant, display, name, host string }
	var targets []target
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, display_name, sys_name, host FROM devices WHERE `+db.TenantActive)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.id, &t.tenant, &t.display, &t.name, &t.host); err != nil {
				return err
			}
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		config, err := s.Fetch(ctx, t.tenant, t.display, t.name, t.host)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			// The server is down, so the other devices would only wait for it too.
			return fmt.Errorf("read configuration of %s: %w", t.id, err)
		}
		if _, err := s.Record(ctx, t.tenant, t.id, config); err != nil {
			slog.Error("store configuration", "device", t.id, "error", err)
		}
	}
	return nil
}

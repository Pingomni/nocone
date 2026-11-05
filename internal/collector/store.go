// Package collector lets a remote site poll its own devices and report to the server over HTTPS.
package collector

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

// TokenPrefix marks collector tokens, which are told apart from user API tokens.
const TokenPrefix = "nocol_"

// ErrUnknown means no collector has this token, or no such collector exists in the tenant.
var ErrUnknown = errors.New("unknown collector")

// Identity is an authenticated collector.
type Identity struct {
	ID, TenantID, Site string
}

// Info is a collector as listed to administrators.
type Info struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Site       string     `json:"site"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	CreatedAt  time.Time  `json:"created_at"`
	Devices    int        `json:"devices"`
}

// Store is the server's side of collectors.
type Store struct {
	pool   *pgxpool.Pool
	box    *secret.Box
	poller *poller.Poller
}

// NewStore creates a Store. Results are applied through p.
func NewStore(pool *pgxpool.Pool, box *secret.Box, p *poller.Poller) *Store {
	return &Store{pool: pool, box: box, poller: p}
}

func hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Create registers a collector and returns its token, which is only shown once.
func (s *Store) Create(ctx context.Context, user auth.User, ip, name, site string) (string, error) {
	name, site = strings.TrimSpace(name), strings.TrimSpace(site)
	if name == "" || len(name) > 128 {
		return "", auth.FormError("Enter a name of up to 128 characters.")
	}
	if site == "" || len(site) > 128 {
		return "", auth.FormError("Enter a site name of up to 128 characters.")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO collectors (tenant_id, name, site, token_hash) VALUES ($1, $2, $3, $4)`, user.TenantID, name, site, hash(token))
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return auth.FormError("A collector with that name already exists.")
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "collector.create", name, ip, map[string]any{"site": site})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// List returns a tenant's collectors.
func (s *Store) List(ctx context.Context, tenantID string) ([]Info, error) {
	out := []Info{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.id::text, c.name, c.site, c.last_seen_at, c.created_at, (SELECT count(*) FROM devices d WHERE d.collector_site = c.site)
			FROM collectors c ORDER BY c.site, c.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var i Info
			if err := rows.Scan(&i.ID, &i.Name, &i.Site, &i.LastSeenAt, &i.CreatedAt, &i.Devices); err != nil {
				return err
			}
			out = append(out, i)
		}
		return rows.Err()
	})
	return out, err
}

// Delete removes a collector, which stops its token working.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM collectors WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknown
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "collector.delete", name, ip, nil)
	})
}

// Authenticate resolves a token, and records that the collector was heard from.
func (s *Store) Authenticate(ctx context.Context, token string) (Identity, error) {
	var id Identity
	if !strings.HasPrefix(token, TokenPrefix) {
		return id, ErrUnknown
	}
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `UPDATE collectors SET last_seen_at = now() WHERE token_hash = $1 AND `+db.TenantActive+` RETURNING id::text, tenant_id::text, site`, hash(token)).
			Scan(&id.ID, &id.TenantID, &id.Site)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return id, ErrUnknown
	}
	return id, err
}

// Claim hands a collector the devices due at its site. Each is pushed into the future in the same
// transaction, so that two collectors can't take the same one. If a collector dies, its devices
// come due again and another at the site picks them up.
func (s *Store) Claim(ctx context.Context, who Identity, limit int) ([]poller.Target, error) {
	targets := []poller.Target{}
	err := db.InTenant(ctx, s.pool, who.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM devices WHERE collector_site = $1 AND next_poll_at <= now()
				ORDER BY next_poll_at LIMIT $2 FOR UPDATE SKIP LOCKED
			)
			UPDATE devices d SET next_poll_at = now() + make_interval(secs => d.poll_interval_s)
			FROM due WHERE d.id = due.id
			RETURNING d.id::text, d.host, d.port, d.poll_interval_s, d.snmp_secret, d.disabled_kinds`, who.Site, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t poller.Target
			var sealed []byte
			if err := rows.Scan(&t.ID, &t.Host, &t.Port, &t.Interval, &sealed, &t.DisabledKinds); err != nil {
				return err
			}
			plain, err := s.box.Open(sealed, t.ID)
			if err != nil {
				return fmt.Errorf("open credentials of %s: %w", t.ID, err)
			}
			var creds snmp.Credentials
			if err := json.Unmarshal(plain, &creds); err != nil {
				return err
			}
			t.SNMP = creds
			targets = append(targets, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		for i := range targets {
			custom, err := device.CustomOIDsFor(ctx, tx, targets[i].ID)
			if err != nil {
				return err
			}
			targets[i].Custom = poller.CustomReads(custom)
		}
		return nil
	})
	return targets, err
}

var validStatus = map[string]bool{"up": true, "snmp_down": true, "down": true}

// ApplyResults stores what a collector reports. A result is refused unless its device belongs
// to this collector's tenant and site, so that one site can't write another's data.
func (s *Store) ApplyResults(ctx context.Context, who Identity, results []poller.Result) (applied int, err error) {
	for _, result := range results {
		if result.At.IsZero() || !validStatus[result.Status] || result.Status == "up" && result.Data == nil {
			continue
		}
		var job poller.Job
		lookup := db.InTenant(ctx, s.pool, who.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, host, port, poll_interval_s FROM devices WHERE id = $1 AND collector_site = $2`, result.DeviceID, who.Site).
				Scan(&job.ID, &job.TenantID, &job.Host, &job.Port, &job.Interval)
		})
		if errors.Is(lookup, pgx.ErrNoRows) {
			continue
		}
		if lookup != nil {
			return applied, lookup
		}
		if result.At.After(time.Now().Add(5 * time.Minute)) {
			continue // a wrong clock must not block all later results for this device
		}
		if err := s.poller.Apply(ctx, job, result); err != nil {
			// Data the database refuses will never succeed, and retrying it would block the site.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
				slog.Error("discard unusable result", "device", result.DeviceID, "error", err)
				continue
			}
			return applied, err
		}
		applied++
	}
	return applied, nil
}

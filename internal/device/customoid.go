package device

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// ErrOIDNotFound means no such custom OID is visible to the tenant.
var ErrOIDNotFound = errors.New("custom OID not found")

// CustomOID is an SNMP value someone chose to graph, read from the devices it's added to.
type CustomOID struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	OID         string    `json:"oid"`
	Counter     bool      `json:"counter"`
	Unit        string    `json:"unit"`
	Scale       float64   `json:"scale"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	// Devices it's read from, and how many of them.
	DeviceIDs []string `json:"device_ids"`
}

// CustomEntityKey is the entity key a custom OID's reading is stored under on each device.
func CustomEntityKey(id string) string { return "custom-" + id }

var numericOID = regexp.MustCompile(`^[0-9]+(\.[0-9]+){2,127}$`)

// MaxCustomOIDs keeps one tenant from turning every poll into hundreds of extra requests.
const MaxCustomOIDs = 200

// Check tidies a custom OID and says what's wrong with it, if anything.
func (c *CustomOID) Check() error {
	c.Name = strings.TrimSpace(c.Name)
	c.OID = strings.TrimPrefix(strings.TrimSpace(c.OID), ".")
	c.Unit = strings.TrimSpace(c.Unit)
	c.Description = strings.TrimSpace(c.Description)
	if c.Scale == 0 {
		c.Scale = 1
	}
	switch {
	case c.Name == "" || len(c.Name) > 80:
		return auth.FormError("Give it a name of up to 80 characters.")
	case !numericOID.MatchString(c.OID):
		return auth.FormError("The OID must be numeric, such as 1.3.6.1.4.1.14988.1.1.1.3.1.4.1. Names from MIBs aren't understood.")
	case len(c.Unit) > 16:
		return auth.FormError("Keep the unit to 16 characters.")
	case len(c.Description) > 500:
		return auth.FormError("Keep the description to 500 characters.")
	case c.Scale < -1e12 || c.Scale > 1e12:
		return auth.FormError("Choose a smaller multiplier.")
	}
	return nil
}

// CustomOIDs lists the tenant's custom OIDs, with the devices each is read from.
func (s *Store) CustomOIDs(ctx context.Context, tenantID string) ([]CustomOID, error) {
	out := []CustomOID{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.id::text, c.name, c.oid, c.counter, c.unit, c.scale, c.description, c.created_at,
				COALESCE(array_agg(d.device_id::text ORDER BY d.device_id) FILTER (WHERE d.device_id IS NOT NULL), '{}')
			FROM custom_oids c LEFT JOIN device_custom_oids d ON d.custom_oid_id = c.id
			GROUP BY c.id ORDER BY lower(c.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c CustomOID
			if err := rows.Scan(&c.ID, &c.Name, &c.OID, &c.Counter, &c.Unit, &c.Scale, &c.Description, &c.CreatedAt, &c.DeviceIDs); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// SaveCustomOID creates a custom OID, or changes one when it has an ID, and sets the devices it's
// read from. Devices dropped from the list lose its readings; their graphs stay in the metric store.
func (s *Store) SaveCustomOID(ctx context.Context, user auth.User, ip string, c CustomOID) (CustomOID, error) {
	if err := c.Check(); err != nil {
		return c, err
	}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if c.ID == "" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM custom_oids`).Scan(&n); err != nil {
				return err
			}
			if n >= MaxCustomOIDs {
				return auth.FormError("There are already 200 custom OIDs. Remove one you don't use first.")
			}
			if err := tx.QueryRow(ctx, `INSERT INTO custom_oids (tenant_id, name, oid, counter, unit, scale, description) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text, created_at`,
				user.TenantID, c.Name, c.OID, c.Counter, c.Unit, c.Scale, c.Description).Scan(&c.ID, &c.CreatedAt); err != nil {
				return err
			}
		} else {
			var oldOID string
			var oldCounter bool
			err := tx.QueryRow(ctx, `SELECT oid, counter FROM custom_oids WHERE id = $1`, c.ID).Scan(&oldOID, &oldCounter)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOIDNotFound
			}
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `UPDATE custom_oids SET name = $2, oid = $3, counter = $4, unit = $5, scale = $6, description = $7 WHERE id = $1 RETURNING created_at`,
				c.ID, c.Name, c.OID, c.Counter, c.Unit, c.Scale, c.Description).Scan(&c.CreatedAt); err != nil {
				return err
			}
			// A different OID or kind of value is a different reading: start it again rather than
			// working a rate out across the change.
			if oldOID != c.OID || oldCounter != c.Counter {
				if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE kind = 'custom' AND key = $1`, CustomEntityKey(c.ID)); err != nil {
					return err
				}
			}
		}
		// Only devices this person can see can be added, and only those can be taken off.
		var visible []string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(id::text), '{}') FROM devices WHERE id::text = ANY($1)`, uniq(c.DeviceIDs)).Scan(&visible); err != nil {
			return err
		}
		if len(visible) != len(uniq(c.DeviceIDs)) {
			return auth.FormError("One of the chosen devices no longer exists.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM entities e USING device_custom_oids d
			WHERE d.custom_oid_id = $1 AND e.device_id = d.device_id AND e.kind = 'custom' AND e.key = $2 AND NOT d.device_id::text = ANY($3)`, c.ID, CustomEntityKey(c.ID), visible); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM device_custom_oids WHERE custom_oid_id = $1 AND NOT device_id::text = ANY($2)`, c.ID, visible); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_custom_oids (tenant_id, device_id, custom_oid_id) SELECT $1, d::uuid, $2 FROM unnest($3::text[]) d ON CONFLICT DO NOTHING`, user.TenantID, c.ID, visible); err != nil {
			return err
		}
		c.DeviceIDs = visible
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "custom_oid.save", c.Name, ip, map[string]any{"id": c.ID, "oid": c.OID, "devices": len(visible)})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return c, auth.FormError("A custom OID with that name already exists.")
	}
	return c, err
}

// DeleteCustomOID removes a custom OID and its readings on every device.
func (s *Store) DeleteCustomOID(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM custom_oids WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOIDNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE kind = 'custom' AND key = $1`, CustomEntityKey(id)); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "custom_oid.delete", name, ip, map[string]any{"id": id})
	})
}

// CustomOIDsFor lists what's to be read from one device, for the poller: what was added to it, and
// what its templates add. It runs as the system.
func CustomOIDsFor(ctx context.Context, tx pgx.Tx, deviceID string) ([]CustomOID, error) {
	rows, err := tx.Query(ctx, `SELECT c.id::text, c.name, c.oid, c.counter, c.unit, c.scale FROM custom_oids c
		WHERE c.id IN (SELECT custom_oid_id FROM device_custom_oids WHERE device_id = $1
			UNION SELECT o.custom_oid_id FROM template_oids o JOIN template_devices t ON t.template_id = o.template_id WHERE t.device_id = $1)
		ORDER BY c.name`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomOID{}
	for rows.Next() {
		var c CustomOID
		if err := rows.Scan(&c.ID, &c.Name, &c.OID, &c.Counter, &c.Unit, &c.Scale); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func uniq(list []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range list {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

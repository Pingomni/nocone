package device

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// Group is a named set of devices used to limit what users can see.
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Devices []string `json:"devices"`
}

// Groups lists a tenant's device groups.
func (s *Store) Groups(ctx context.Context, tenantID string) ([]Group, error) {
	out := []Group{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT g.id::text, g.name, ARRAY(SELECT m.device_id::text FROM device_group_members m WHERE m.group_id = g.id)
			FROM device_groups g ORDER BY lower(g.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g Group
			if err := rows.Scan(&g.ID, &g.Name, &g.Devices); err != nil {
				return err
			}
			out = append(out, g)
		}
		return rows.Err()
	})
	return out, err
}

// SaveGroup creates a group, or replaces one when id is given, setting its members.
func (s *Store) SaveGroup(ctx context.Context, user auth.User, ip, id, name string, devices []string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var err error
		if id == "" {
			err = tx.QueryRow(ctx, `INSERT INTO device_groups (tenant_id, name) VALUES ($1, $2) RETURNING id::text`, user.TenantID, name).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `UPDATE device_groups SET name = $2 WHERE id = $1 RETURNING id::text`, id, name).Scan(&id)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return auth.FormError("A group with that name already exists.")
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM device_group_members WHERE group_id = $1`, id); err != nil {
			return err
		}
		// Selecting through devices means row-level security rejects another tenant's IDs.
		if _, err := tx.Exec(ctx, `
			INSERT INTO device_group_members (group_id, device_id, tenant_id)
			SELECT $1, d.id, d.tenant_id FROM devices d WHERE d.id = ANY($2::uuid[])`, id, devices); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "group.save", name, ip, map[string]any{"devices": len(devices)})
	})
}

// DeleteGroup removes a group.
func (s *Store) DeleteGroup(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM device_groups WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "group.delete", name, ip, nil)
	})
}

// VisibleDeviceIDs returns the devices the current scope can see, for building metric queries.
func (s *Store) VisibleDeviceIDs(ctx context.Context, tenantID string) ([]string, error) {
	out := []string{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM devices`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

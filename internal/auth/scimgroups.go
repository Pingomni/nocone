package auth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/db"
)

// ErrGroupNotFound means no such group exists in the tenant.
var ErrGroupNotFound = errors.New("group not found")

// ErrGroupNameTaken means the tenant already has a group with that name.
var ErrGroupNameTaken = errors.New("that group name is already in use")

// ProvisionedGroup is a group pushed by an identity provider. A member of one named exactly like a
// device group gets access to it, and becomes limited to the device groups they've been given.
// Leaving takes that access away but keeps the limit, so that losing a group can never widen what
// someone sees. Lifting the limit is an administrator's decision, on the Users page.
type ProvisionedGroup struct {
	ID          string
	DisplayName string
	ExternalID  string
	Members     []string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ListProvisionedGroups returns a tenant's groups, or the one with this name if it's given.
func (s *Service) ListProvisionedGroups(ctx context.Context, tenantID, name string) ([]ProvisionedGroup, error) {
	out := []ProvisionedGroup{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT g.id::text, g.display_name, g.external_id, g.created_at, g.updated_at,
				ARRAY(SELECT m.user_id::text FROM scim_group_members m WHERE m.group_id = g.id ORDER BY m.user_id)
			FROM scim_groups g WHERE g.tenant_id = $1 AND ($2 = '' OR g.display_name = $2) ORDER BY g.display_name`, tenantID, name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g ProvisionedGroup
			if err := rows.Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt, &g.Members); err != nil {
				return err
			}
			out = append(out, g)
		}
		return rows.Err()
	})
	return out, err
}

// GetProvisionedGroup returns one group.
func (s *Service) GetProvisionedGroup(ctx context.Context, tenantID, id string) (ProvisionedGroup, error) {
	var g ProvisionedGroup
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT g.id::text, g.display_name, g.external_id, g.created_at, g.updated_at,
				ARRAY(SELECT m.user_id::text FROM scim_group_members m WHERE m.group_id = g.id ORDER BY m.user_id)
			FROM scim_groups g WHERE g.id = $1 AND g.tenant_id = $2`, id, tenantID).
			Scan(&g.ID, &g.DisplayName, &g.ExternalID, &g.CreatedAt, &g.UpdatedAt, &g.Members)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return g, ErrGroupNotFound
	}
	return g, err
}

func checkGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 256 {
		return "", FormError("A group needs a displayName of up to 256 characters.")
	}
	return name, nil
}

// CreateProvisionedGroup adds a group and its first members.
func (s *Service) CreateProvisionedGroup(ctx context.Context, admin User, ip, name, externalID string, members []string) (ProvisionedGroup, error) {
	name, err := checkGroupName(name)
	if err != nil {
		return ProvisionedGroup{}, err
	}
	var id string
	err = db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO scim_groups (tenant_id, display_name, external_id) VALUES ($1, $2, $3) RETURNING id::text`, admin.TenantID, name, externalID).Scan(&id)
		if isUniqueViolation(err) {
			return ErrGroupNameTaken
		}
		if err != nil {
			return err
		}
		if err := setGroupMembers(ctx, tx, admin.TenantID, id, name, name, members); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "scim.group_create", name, ip, map[string]any{"members": len(members)})
	})
	if err != nil {
		return ProvisionedGroup{}, err
	}
	return s.GetProvisionedGroup(ctx, admin.TenantID, id)
}

// UpdateProvisionedGroup applies a full new state, which every kind of SCIM change comes down to.
func (s *Service) UpdateProvisionedGroup(ctx context.Context, admin User, ip, id, name, externalID string, members []string) (ProvisionedGroup, error) {
	name, err := checkGroupName(name)
	if err != nil {
		return ProvisionedGroup{}, err
	}
	err = db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		var oldName string
		err := tx.QueryRow(ctx, `SELECT display_name FROM scim_groups WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, id, admin.TenantID).Scan(&oldName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGroupNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE scim_groups SET display_name = $2, external_id = $3, updated_at = now() WHERE id = $1`, id, name, externalID)
		if isUniqueViolation(err) {
			return ErrGroupNameTaken
		}
		if err != nil {
			return err
		}
		if err := setGroupMembers(ctx, tx, admin.TenantID, id, oldName, name, members); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "scim.group_update", name, ip, map[string]any{"members": len(members)})
	})
	if err != nil {
		return ProvisionedGroup{}, err
	}
	return s.GetProvisionedGroup(ctx, admin.TenantID, id)
}

// DeleteProvisionedGroup removes a group and the access it gave.
func (s *Service) DeleteProvisionedGroup(ctx context.Context, admin User, ip, id string) error {
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `SELECT display_name FROM scim_groups WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, id, admin.TenantID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGroupNotFound
		}
		if err != nil {
			return err
		}
		if err := setGroupMembers(ctx, tx, admin.TenantID, id, name, name, nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM scim_groups WHERE id = $1`, id); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "scim.group_delete", name, ip, nil)
	})
}

// setGroupMembers makes the membership match, and moves device group access to follow it. Only
// accounts SCIM manages can be members. The users table has no row security, so it filters by tenant.
func setGroupMembers(ctx context.Context, tx pgx.Tx, tenantID, groupID, oldName, newName string, members []string) error {
	wanted := map[string]bool{}
	for _, id := range members {
		wanted[id] = true
	}
	ids := make([]string, 0, len(wanted))
	for id := range wanted {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var valid int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE tenant_id = $1 AND scim_managed AND id = ANY($2::uuid[])`, tenantID, ids).Scan(&valid); err != nil {
		return err
	}
	if valid != len(ids) {
		return FormError("A member isn't a user provisioned through SCIM.")
	}
	current, err := groupMemberIDs(ctx, tx, groupID)
	if err != nil {
		return err
	}
	// A renamed group may stop matching one device group and start matching another, so old access
	// goes first, for everyone, and new access follows.
	if _, err := tx.Exec(ctx, `
		DELETE FROM user_group_access WHERE user_id = ANY($1::uuid[])
		AND group_id IN (SELECT id FROM device_groups WHERE tenant_id = $2 AND name = $3)`, current, tenantID, oldName); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM scim_group_members WHERE group_id = $1`, groupID); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO scim_group_members (group_id, user_id) SELECT $1, unnest($2::uuid[])`, groupID, ids); err != nil {
		return err
	}
	var deviceGroup string
	err = tx.QueryRow(ctx, `SELECT id::text FROM device_groups WHERE tenant_id = $1 AND name = $2`, tenantID, newName).Scan(&deviceGroup)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // Kept for the provider, but it means nothing here until a device group has this name.
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET scoped = true, updated_at = now() WHERE tenant_id = $1 AND scim_managed AND id = ANY($2::uuid[])`, tenantID, ids); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO user_group_access (user_id, group_id) SELECT unnest($1::uuid[]), $2 ON CONFLICT DO NOTHING`, ids, deviceGroup)
	return err
}

func groupMemberIDs(ctx context.Context, tx pgx.Tx, groupID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT user_id::text FROM scim_group_members WHERE group_id = $1`, groupID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

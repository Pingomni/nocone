package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Pingomni/nocone/internal/db"
)

// Actions a custom role can grant. Operators can take the first group without one.
const (
	PermDevicesManage = "devices.manage"
	PermDevicesPoll   = "devices.poll"
	PermMaintenance   = "devices.maintenance"
	PermAlertsAck     = "alerts.ack"
	PermAlertRules    = "alerts.rules"
	PermChecksManage  = "checks.manage"
	PermAgentReport   = "agent.report"
	PermIPAMManage    = "ipam.manage"
	PermTraceManage   = "traces.manage"
	PermActionApprove = "actions.approve"
	PermDDoSMitigate  = "ddos.mitigate"
	PermReportsManage = "reports.manage"
)

// Actions that are an administrator's unless a custom role grants them: each changes how the
// whole tenant is monitored or told, or shows what most people shouldn't see.
const (
	PermNotifications = "notifications.manage"
	PermSyslogFilters = "syslog.filters"
	PermDDoSSettings  = "ddos.settings"
	PermCheckSettings = "checks.settings"
	PermDeviceFields  = "devices.fields"
	PermDeviceGroups  = "devices.groups"
	PermCollectors    = "collectors.manage"
	PermReportSend    = "reports.schedule"
	PermConfigView    = "config.view"
	PermAuditView     = "audit.view"
	PermActionsManage = "actions.manage"
	PermAuditForward  = "audit.forward"
	PermConfigRules   = "config.rules"
)

// Permissions lists every action a custom role can grant, with its description.
var Permissions = map[string]string{
	PermDevicesManage: "Add, edit and delete devices, and run discovery",
	PermDevicesPoll:   "Poll a device on demand",
	PermMaintenance:   "Set maintenance windows",
	PermAlertsAck:     "Acknowledge alerts",
	PermAlertRules:    "Create, change and delete alert rules",
	PermChecksManage:  "Create and delete service checks",
	PermAgentReport:   "Send agent reports",
	PermIPAMManage:    "Change the IP address plan, and scan subnets",
	PermTraceManage:   "Add, change and delete monitored paths",
	PermActionApprove: "Approve, reject and re-run response actions",
	PermDDoSMitigate:  "Blackhole an address under attack, and end a blackhole",
	PermReportsManage: "Save, change and delete custom reports",
	PermNotifications: "Manage notification channels and escalation policies",
	PermSyslogFilters: "Add and delete syslog filters",
	PermDDoSSettings:  "Change DDoS detection and blackholing settings",
	PermCheckSettings: "Turn automatic checks on and off, and change their limits",
	PermDeviceFields:  "Manage custom device fields",
	PermDeviceGroups:  "Manage device groups",
	PermCollectors:    "Add and remove remote collectors",
	PermReportSend:    "Schedule reports by email",
	PermConfigView:    "Read device configuration backups",
	PermAuditView:     "Read and export the audit log",
	PermActionsManage: "Create and change response actions",
	PermAuditForward:  "Choose where the audit log is sent on to",
	PermConfigRules:   "Create and change configuration rules",
}

// AdminPermissions are the ones operators don't have unless a custom role grants them.
var AdminPermissions = map[string]bool{
	PermNotifications: true, PermSyslogFilters: true, PermDDoSSettings: true, PermCheckSettings: true, PermDeviceFields: true,
	PermDeviceGroups: true, PermCollectors: true, PermReportSend: true, PermConfigView: true, PermAuditView: true, PermActionsManage: true, PermAuditForward: true, PermConfigRules: true,
}

// PermissionOrder is the order to list permissions in: everyday ones first.
var PermissionOrder = []string{
	PermDevicesManage, PermDevicesPoll, PermMaintenance, PermAlertsAck, PermAlertRules, PermChecksManage, PermAgentReport, PermIPAMManage, PermTraceManage, PermActionApprove, PermDDoSMitigate, PermReportsManage,
	PermNotifications, PermSyslogFilters, PermDDoSSettings, PermCheckSettings, PermDeviceFields, PermDeviceGroups, PermCollectors, PermReportSend, PermConfigView, PermAuditView, PermActionsManage, PermAuditForward, PermConfigRules,
}

// Can reports whether a user may take an action. Administrators can take them all, and operators
// all but the administrator's own; anyone else needs a custom role that grants it.
func (u User) Can(permission string) bool {
	if u.Role == "admin" || slices.Contains(u.Permissions, permission) {
		return true
	}
	return u.Role == "operator" && !AdminPermissions[permission]
}

// Role is a custom role.
type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	Users       int      `json:"users"`
}

// ErrRoleNotFound means no such role exists in this tenant.
var ErrRoleNotFound = errors.New("role not found")

func cleanRole(name string, permissions []string) (string, []string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return "", nil, FormError("Enter a name of up to 64 characters.")
	}
	out := []string{}
	for _, p := range permissions {
		if _, ok := Permissions[p]; !ok {
			return "", nil, FormError("Unknown permission: " + truncate(p, 64) + ".")
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return name, out, nil
}

// rolePermissions reads what a custom role grants. Roles are protected by row-level security, unlike
// users, so this runs inside the user's tenant. Most users have no custom role, and skip the query.
func (s *Service) rolePermissions(ctx context.Context, tenantID, roleID string) ([]string, error) {
	if roleID == "" {
		return nil, nil
	}
	var out []string
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT permissions FROM roles WHERE id = $1`, roleID).Scan(&out)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return out, err
}

// ListRoles returns a tenant's custom roles.
func (s *Service) ListRoles(ctx context.Context, tenantID string) ([]Role, error) {
	out := []Role{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id::text, r.name, r.permissions, (SELECT count(*) FROM users u WHERE u.custom_role_id = r.id) FROM roles r ORDER BY r.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Role
			if err := rows.Scan(&r.ID, &r.Name, &r.Permissions, &r.Users); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func roleConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return FormError("A role with that name already exists.")
	}
	return err
}

// CreateRole adds a custom role.
func (s *Service) CreateRole(ctx context.Context, admin User, ip, name string, permissions []string) error {
	name, permissions, err := cleanRole(name, permissions)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO roles (tenant_id, name, permissions) VALUES ($1, $2, $3)`, admin.TenantID, name, permissions); err != nil {
			return roleConflict(err)
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "role.create", name, ip, map[string]any{"permissions": permissions})
	})
}

// UpdateRole changes a custom role, which takes effect on its users' next request.
func (s *Service) UpdateRole(ctx context.Context, admin User, ip, id, name string, permissions []string) error {
	name, permissions, err := cleanRole(name, permissions)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE roles SET name = $2, permissions = $3 WHERE id = $1`, id, name, permissions)
		if err != nil {
			return roleConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrRoleNotFound
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "role.update", name, ip, map[string]any{"permissions": permissions})
	})
}

// DeleteRole removes a custom role. Its users keep what a viewer can do.
func (s *Service) DeleteRole(ctx context.Context, admin User, ip, id string) error {
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM roles WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoleNotFound
		}
		if err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "role.delete", name, ip, nil)
	})
}

// SetUserCustomRole gives a user a custom role, or takes it away with an empty roleID. A user with
// a custom role has the viewer role underneath, so the two can't add up to more than was meant.
func (s *Service) SetUserCustomRole(ctx context.Context, admin User, ip, userID, roleID string) error {
	if err := guardTarget(ctx, s.pool, admin, userID); err != nil {
		return err
	}
	if roleID == "" {
		return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
			var username string
			err := tx.QueryRow(ctx, `UPDATE users SET custom_role_id = NULL, updated_at = now() WHERE id = $1 AND tenant_id = $2 RETURNING username`, userID, admin.TenantID).Scan(&username)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrUserNotFound
			}
			if err != nil {
				return err
			}
			return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.update", username, ip, map[string]any{"custom_role": nil})
		})
	}
	var displayName string
	var disabled bool
	if err := s.pool.QueryRow(ctx, `SELECT display_name, disabled_at IS NOT NULL FROM users WHERE id = $1 AND tenant_id = $2`, userID, admin.TenantID).Scan(&displayName, &disabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		return err
	}
	err := db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM roles WHERE id = $1)`, roleID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrRoleNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	// This also refuses to demote the last administrator.
	if err := s.UpdateUser(ctx, admin, userID, displayName, "viewer", disabled, ip); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, admin.TenantID, func(tx pgx.Tx) error {
		var username string
		if err := tx.QueryRow(ctx, `UPDATE users SET custom_role_id = $2, updated_at = now() WHERE id = $1 AND tenant_id = $3 RETURNING username`, userID, roleID, admin.TenantID).Scan(&username); err != nil {
			return err
		}
		return Audit(ctx, tx, admin.TenantID, admin.ID, admin.Username, "user.update", username, ip, map[string]any{"custom_role": roleID})
	})
}

// TenantInfo is a tenant as listed to platform administrators.
type TenantInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Users     int       `json:"users"`
	Devices   int       `json:"devices"`
	CreatedAt time.Time `json:"created_at"`
	// SuspendedAt is set while the tenant can't sign in and nothing runs for it.
	SuspendedAt *time.Time `json:"suspended_at"`
	// InternalTargets lets the tenant's devices, scans, gNMI targets and traceroutes reach this
	// server's own addresses and, on a hosted server, the provider's network.
	InternalTargets bool `json:"internal_targets"`
}

// ListTenants returns every tenant. Callers must have checked that the user is a platform administrator.
func (s *Service) ListTenants(ctx context.Context) ([]TenantInfo, error) {
	out := []TenantInfo{}
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT t.id::text, t.name, (SELECT count(*) FROM users u WHERE u.tenant_id = t.id), (SELECT count(*) FROM devices d WHERE d.tenant_id = t.id), t.created_at, t.suspended_at, t.internal_targets
			FROM tenants t ORDER BY t.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t TenantInfo
			if err := rows.Scan(&t.ID, &t.Name, &t.Users, &t.Devices, &t.CreatedAt, &t.SuspendedAt, &t.InternalTargets); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// CreateTenant makes a tenant with a first administrator, who must choose a new password when
// signing in. It returns that one-time password.
func (s *Service) CreateTenant(ctx context.Context, actor User, ip, name, username string) (string, error) {
	name = strings.TrimSpace(name)
	username = NormalizeUsername(username)
	if name == "" || len(name) > 128 {
		return "", FormError("Enter a tenant name of up to 128 characters.")
	}
	if username == "" || len(username) > maxUsernameLen || safeName.MatchString(username) {
		return "", FormError("The administrator's username must use letters, digits and . _ @ - only.")
	}
	password, err := randomValue()
	if err != nil {
		return "", err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", err
	}
	var tenantID string
	err = db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		var userID string
		err := tx.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) RETURNING id::text`, name).Scan(&tenantID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return FormError("A tenant with that name already exists.")
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO users (tenant_id, username, password_hash, role, must_change_password) VALUES ($1, $2, $3, 'admin', true) RETURNING id::text`, tenantID, username, hash).Scan(&userID)
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return FormError("That username is already in use.")
		}
		return err
	})
	if err != nil {
		return "", err
	}
	// Each tenant's audit log only takes its own records, so that they can't be forged across tenants.
	for _, entry := range []struct {
		tenant, action, target string
		detail                 map[string]any
	}{
		{actor.TenantID, "tenant.create", name, map[string]any{"administrator": username}},
		{tenantID, "user.create", username, map[string]any{"role": "admin"}},
	} {
		err := db.InTenant(ctx, s.pool, entry.tenant, func(tx pgx.Tx) error {
			return Audit(ctx, tx, entry.tenant, actor.ID, actor.Username, entry.action, entry.target, ip, entry.detail)
		})
		if err != nil {
			return "", err
		}
	}
	return password, nil
}

// SetTenantSuspended stops or restarts a tenant. Suspending ends its sessions; its data is kept. An
// administrator can't do this to their own tenant, which could lock everyone out of this page.
func (s *Service) SetTenantSuspended(ctx context.Context, actor User, ip, tenantID string, suspend bool) error {
	if tenantID == actor.HomeTenantID || tenantID == actor.TenantID {
		return FormError("You can't suspend your own tenant.")
	}
	var name string
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE tenants SET suspended_at = CASE WHEN $2 THEN COALESCE(suspended_at, now()) END
			WHERE id = $1 RETURNING name`, tenantID, suspend).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return FormError("That tenant no longer exists.")
		}
		if err != nil {
			return err
		}
		if suspend {
			_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE tenant_id = $1)`, tenantID)
		}
		return err
	})
	if err != nil {
		return err
	}
	action := "tenant.resume"
	if suspend {
		action = "tenant.suspend"
	}
	return db.InTenant(ctx, s.pool, actor.HomeTenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, actor.HomeTenantID, actor.ID, actor.Username, action, name, ip, nil)
	})
}

// SetInternalTargets lets a tenant reach internal addresses, or stops it. Only a platform
// administrator calls it: the operator's own tenant needs it to monitor this server and its
// network, and a customer must not have it.
func (s *Service) SetInternalTargets(ctx context.Context, actor User, ip, tenantID string, allowed bool) error {
	var name string
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE tenants SET internal_targets = $2 WHERE id = $1 RETURNING name`, tenantID, allowed).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return FormError("That tenant no longer exists.")
		}
		return err
	})
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, actor.HomeTenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, actor.HomeTenantID, actor.ID, actor.Username, "tenant.internal_targets", name, ip, map[string]any{"allowed": allowed})
	})
}

// DeleteTenant permanently removes a suspended tenant and everything it owns. The name must be
// repeated exactly, so that a slip can't delete the wrong one. Its audit records stay, without a
// tenant, and the deletion is recorded in the administrator's own tenant.
func (s *Service) DeleteTenant(ctx context.Context, actor User, ip, tenantID, confirmName string) error {
	if tenantID == actor.HomeTenantID || tenantID == actor.TenantID {
		return FormError("You can't delete your own tenant.")
	}
	var name string
	var devices int
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		var suspended bool
		err := tx.QueryRow(ctx, `SELECT name, suspended_at IS NOT NULL FROM tenants WHERE id = $1 FOR UPDATE`, tenantID).Scan(&name, &suspended)
		if errors.Is(err, pgx.ErrNoRows) {
			return FormError("That tenant no longer exists.")
		}
		if err != nil {
			return err
		}
		if !suspended {
			return FormError("Suspend the tenant before deleting it.")
		}
		if confirmName != name {
			return FormError("The name doesn't match, so nothing was deleted.")
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM devices WHERE tenant_id = $1`, tenantID).Scan(&devices); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM tenants WHERE id = $1`, tenantID)
		return err
	})
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, actor.HomeTenantID, func(tx pgx.Tx) error {
		return Audit(ctx, tx, actor.HomeTenantID, actor.ID, actor.Username, "tenant.delete", name, ip, map[string]any{"devices": devices})
	})
}

// SetPlatformAdmin grants or removes installation-wide rights. Only the command line calls it.
func SetPlatformAdmin(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, username string, grant bool) error {
	tag, err := q.Exec(ctx, `UPDATE users SET platform_admin = $2 WHERE username = $1`, NormalizeUsername(username), grant)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	return nil
}

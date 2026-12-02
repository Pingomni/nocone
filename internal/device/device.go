// Package device stores monitored devices, their ports and events.
package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

var (
	// ErrNotFound means no such device is visible to the tenant.
	ErrNotFound = errors.New("device not found")
	// ErrDuplicate means the tenant already monitors this address and port.
	ErrDuplicate = errors.New("device already exists")
)

// PortVLAN is a VLAN a port belongs to.
type PortVLAN struct {
	ID     int  `json:"id"`
	Tagged bool `json:"tagged"`
}

// Device is a monitored device as shown to users. Credentials are never part of it.
type Device struct {
	ID           string   `json:"id"`
	Host         string   `json:"host"`
	Port         int      `json:"port"`
	DisplayName  string   `json:"display_name"`
	SNMPVersion  string   `json:"snmp_version"`
	PollInterval int      `json:"poll_interval_s"`
	Status       string   `json:"status"`
	StatusReason string   `json:"status_reason"`
	SysName      string   `json:"sys_name"`
	SysDescr     string   `json:"sys_descr"`
	SysLocation  string   `json:"sys_location"`
	SysContact   string   `json:"sys_contact"`
	UptimeSec    int64    `json:"uptime_s"`
	CPUPercent   *float32 `json:"cpu_percent"`
	LatencyMs    *float32 `json:"latency_ms"`
	ParentID     *string  `json:"parent_id"`
	ProfileID    string   `json:"profile_id"`
	Vendor       string   `json:"vendor"`
	// Hardware and Serial come from what the chassis says; OS and OSVersion from the description.
	Hardware   string `json:"hardware"`
	Serial     string `json:"serial"`
	OS         string `json:"os"`
	OSVersion  string `json:"os_version"`
	DeviceType string `json:"device_type"`
	// CollectorSite names the remote site that polls this device. Empty means the server polls it.
	CollectorSite string         `json:"collector_site"`
	DisabledKinds []string       `json:"disabled_kinds"`
	PollTimings   map[string]int `json:"poll_timings"`
	// Custom holds the values of the tenant's own device fields, by field id.
	Custom map[string]string `json:"custom"`
	// For a device monitored by ping: the latest loss, the running loss, and how much latency varies.
	PingLoss     *float64   `json:"ping_loss"`
	PingLossAvg  *float64   `json:"ping_loss_avg"`
	PingJitterMs *float64   `json:"ping_jitter_ms"`
	LastPolledAt *time.Time `json:"last_polled_at"`
	LastPollMs   int        `json:"last_poll_ms"`
	// MaintenanceUntil is when a maintenance window ends, if one is running.
	MaintenanceUntil *time.Time `json:"maintenance_until"`
	PortsTotal       int        `json:"ports_total"`
	PortsUp          int        `json:"ports_up"`
	PortsDown        int        `json:"ports_down"`
	CreatedAt        time.Time  `json:"created_at"`
}

// Port is one interface on a device.
type Port struct {
	ID               string     `json:"id"`
	DeviceID         string     `json:"device_id"`
	DeviceName       string     `json:"device_name,omitempty"`
	IfIndex          int        `json:"if_index"`
	Name             string     `json:"name"`
	Alias            string     `json:"alias"`
	IfType           int        `json:"if_type"`
	SpeedBps         int64      `json:"speed_bps"`
	AdminUp          bool       `json:"admin_up"`
	OperUp           bool       `json:"oper_up"`
	InBps            float64    `json:"in_bps"`
	OutBps           float64    `json:"out_bps"`
	InErrors         int64      `json:"in_errors"`
	OutErrors        int64      `json:"out_errors"`
	MAC              string     `json:"mac"`
	MTU              int        `json:"mtu"`
	InPps            float64    `json:"in_pps"`
	OutPps           float64    `json:"out_pps"`
	Descr            string     `json:"descr"`
	Duplex           string     `json:"duplex"`
	PVID             int        `json:"pvid"`
	Trunk            bool       `json:"trunk"`
	VLANs            []PortVLAN `json:"vlans"`
	Ignored          bool       `json:"ignored"`
	InDiscards       int64      `json:"in_discards"`
	OutDiscards      int64      `json:"out_discards"`
	InUnknown        int64      `json:"in_unknown"`
	Promiscuous      bool       `json:"promiscuous"`
	ConnectorPresent bool       `json:"connector_present"`
	// Layer is "physical", "sub" or "lag" where the device's own interface types can't say, and
	// empty where they can.
	Layer string `json:"layer,omitempty"`
	// Position is the front-panel port a named interface sits on, such as "Ethernet1/3", where the
	// device gives it only the name an administrator chose and the place can be worked out.
	Position string `json:"position,omitempty"`
	HasIPv6  bool   `json:"has_ipv6"`
	// LastChangeAt is when the port last changed state, if the device says.
	LastChangeAt *time.Time `json:"last_change_at"`
}

// Event is something that happened on a device.
type Event struct {
	ID         int64     `json:"id"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Severity   string    `json:"severity"`
	Message    string    `json:"message"`
	At         time.Time `json:"at"`
}

// NewDevice is the input for adding a device.
type NewDevice struct {
	Host         string           `json:"host"`
	Port         int              `json:"port"`
	DisplayName  string           `json:"display_name"`
	PollInterval int              `json:"poll_interval_s"`
	SNMP         snmp.Credentials `json:"snmp"`
	// CollectorSite makes a remote site poll this device. Empty means the server polls it.
	CollectorSite string `json:"collector_site"`
}

var hostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)

// Normalize applies defaults and returns an error fit for showing on a form.
// CanonicalHost writes an IP address in one spelling, the one a packet's source has, so syslog,
// traps and flows find the device whichever way it was typed. Names are left as they are.
func CanonicalHost(host string) string {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

func (n *NewDevice) Normalize() error {
	n.Host = strings.TrimSpace(n.Host)
	n.DisplayName = strings.TrimSpace(n.DisplayName)
	n.CollectorSite = strings.TrimSpace(n.CollectorSite)
	if len(n.CollectorSite) > 128 {
		return errors.New("site must be at most 128 characters")
	}
	if net.ParseIP(n.Host) == nil && !hostnamePattern.MatchString(n.Host) {
		return errors.New("enter a valid IP address or hostname")
	}
	n.Host = CanonicalHost(n.Host)
	if n.Port == 0 {
		n.Port = 161
	}
	if n.Port < 1 || n.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	// Zero means the tenant's default, which Add fills in.
	if n.PollInterval != 0 && (n.PollInterval < 5 || n.PollInterval > 3600) {
		return errors.New("poll interval must be between 5 and 3600 seconds")
	}
	if len(n.DisplayName) > 128 {
		return errors.New("name must be at most 128 characters")
	}
	return n.SNMP.Validate()
}

// Store is the device data layer.
type Store struct {
	pool *pgxpool.Pool
	box  *secret.Box
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, box *secret.Box) *Store {
	return &Store{pool: pool, box: box}
}

const deviceColumns = `d.id::text, d.host, d.port, d.display_name, d.snmp_version, d.poll_interval_s, d.status, d.status_reason,
	d.sys_name, d.sys_descr, d.sys_location, d.sys_contact, d.uptime_s, d.cpu_percent, d.last_polled_at, d.last_poll_ms,
	(SELECT count(*) FROM ports p WHERE p.device_id = d.id),
	(SELECT count(*) FROM ports p WHERE p.device_id = d.id AND p.oper_up),
	(SELECT count(*) FROM ports p WHERE p.device_id = d.id AND p.admin_up AND NOT p.oper_up),
	d.created_at, CASE WHEN d.maintenance_until > now() THEN d.maintenance_until END, d.latency_ms, d.parent_id::text, d.profile_id, d.vendor, d.device_type, d.collector_site, d.disabled_kinds, d.poll_timings, d.ping_loss, d.ping_loss_avg, d.ping_jitter_ms, d.custom,
	(SELECT jsonb_build_object('name', e.name, 'attrs', e.attrs) FROM entities e
	 WHERE e.device_id = d.id AND e.kind = 'inventory' AND e.attrs->>'class' = 'chassis'
	 ORDER BY (e.attrs->>'parent' = '0') DESC, e.key LIMIT 1),
	-- A tape library says what it is in its own MIB, not in the standard places.
	(SELECT e.attrs FROM entities e WHERE e.device_id = d.id AND e.key = 'sml-library')`

func scanDevice(row pgx.Row) (Device, error) {
	var d Device
	var chassis, library []byte
	err := row.Scan(&d.ID, &d.Host, &d.Port, &d.DisplayName, &d.SNMPVersion, &d.PollInterval, &d.Status, &d.StatusReason,
		&d.SysName, &d.SysDescr, &d.SysLocation, &d.SysContact, &d.UptimeSec, &d.CPUPercent, &d.LastPolledAt, &d.LastPollMs,
		&d.PortsTotal, &d.PortsUp, &d.PortsDown, &d.CreatedAt, &d.MaintenanceUntil, &d.LatencyMs, &d.ParentID, &d.ProfileID, &d.Vendor, &d.DeviceType, &d.CollectorSite, &d.DisabledKinds, &d.PollTimings, &d.PingLoss, &d.PingLossAvg, &d.PingJitterMs, &d.Custom, &chassis, &library)
	if err != nil {
		return d, err
	}
	d.OS, d.OSVersion = Software(d.SysDescr)
	if len(library) > 0 {
		var a map[string]string
		if json.Unmarshal(library, &a) == nil {
			d.Hardware, d.Serial = a["product"], a["serial"]
			if d.Vendor == "" {
				d.Vendor = a["maker"]
			}
			if d.OSVersion == "" {
				d.OS, d.OSVersion = "Firmware", a["firmware"]
			}
		}
	}
	if len(chassis) > 0 {
		var c struct {
			Name  string            `json:"name"`
			Attrs map[string]string `json:"attrs"`
		}
		if json.Unmarshal(chassis, &c) == nil {
			d.Hardware, d.Serial = Hardware(d.Vendor, c.Name, c.Attrs), c.Attrs["serial"]
			if d.OSVersion == "" {
				d.OSVersion = c.Attrs["software_rev"]
			}
			// Some say the version only in the chassis's description, as MikroTik does.
			if d.OSVersion == "" {
				_, d.OSVersion = Software(c.Attrs["description"])
			}
		}
	}
	return d, nil
}

// switchMonitoring clears what no longer applies when a device changes how it's monitored. With ping
// alone, its readings would otherwise stay frozen and keep raising alerts. Ports go to the deleted list
// with their IDs, so that switching back carries on the same graphs.
func switchMonitoring(ctx context.Context, tx pgx.Tx, id string, pingOnly bool) error {
	if !pingOnly {
		_, err := tx.Exec(ctx, `UPDATE devices SET ping_loss = NULL, ping_loss_avg = NULL, ping_jitter_ms = NULL WHERE id = $1`, id)
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		WITH gone AS (DELETE FROM ports WHERE device_id = $1 RETURNING id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu)
		INSERT INTO deleted_ports (id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu)
		SELECT id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu FROM gone
		ON CONFLICT (id) DO UPDATE SET if_index = EXCLUDED.if_index, name = EXCLUDED.name, alias = EXCLUDED.alias, deleted_at = now()`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE devices SET cpu_percent = NULL, uptime_s = 0 WHERE id = $1`, id)
	return err
}

// CollectorSites lists the remote sites that have a collector.
func (s *Store) CollectorSites(ctx context.Context, tenantID string) ([]string, error) {
	sites := []string{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT site FROM collectors WHERE site <> '' ORDER BY site`)
		if err != nil {
			return err
		}
		sites, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return sites, err
}

// Add stores a new device with its credentials encrypted.
func (s *Store) Add(ctx context.Context, user auth.User, ip string, n NewDevice) (Device, error) {
	n.Host = CanonicalHost(n.Host)
	var out Device
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if n.PollInterval == 0 {
			if err := tx.QueryRow(ctx, `SELECT default_poll_interval_s FROM tenants WHERE id = $1`, user.TenantID).Scan(&n.PollInterval); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		plain, err := json.Marshal(n.SNMP)
		if err != nil {
			return err
		}
		sealed, err := s.box.Seal(plain, id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO devices (id, tenant_id, host, port, display_name, snmp_version, snmp_secret, poll_interval_s, collector_site)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, user.TenantID, n.Host, n.Port, n.DisplayName, n.SNMP.Version, sealed, n.PollInterval, n.CollectorSite)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrDuplicate
			}
			return err
		}
		if err := auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.create", n.Host, ip, map[string]any{"port": n.Port, "snmp_version": n.SNMP.Version}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, 'good', $3)`, user.TenantID, id, "Device added to monitoring by "+user.Username); err != nil {
			return err
		}
		out, err = scanDevice(tx.QueryRow(ctx, `SELECT `+deviceColumns+` FROM devices d WHERE d.id = $1`, id))
		return err
	})
	if err != nil {
		return Device{}, err
	}
	return out, nil
}

// DeviceUpdate is the input for editing a device. A nil SNMP keeps the stored credentials.
type DeviceUpdate struct {
	Host         string            `json:"host"`
	Port         int               `json:"port"`
	DisplayName  string            `json:"display_name"`
	PollInterval int               `json:"poll_interval_s"`
	SNMP         *snmp.Credentials `json:"snmp"`
	// ParentID is the device this one depends on: if the parent is down, this one's alerts are held.
	ParentID *string `json:"parent_id"`
	// CollectorSite moves polling to a remote site, or back to the server when empty. Nil keeps it.
	CollectorSite *string `json:"collector_site"`
}

// Normalize validates an edit using the same rules as adding a device.
func (u *DeviceUpdate) Normalize() error {
	check := NewDevice{Host: u.Host, Port: u.Port, DisplayName: u.DisplayName, PollInterval: u.PollInterval, SNMP: snmp.Credentials{Version: "2c", Community: "kept"}}
	if u.SNMP != nil {
		check.SNMP = *u.SNMP
	}
	if err := check.Normalize(); err != nil {
		return err
	}
	u.Host, u.Port, u.DisplayName, u.PollInterval = check.Host, check.Port, check.DisplayName, check.PollInterval
	if u.CollectorSite != nil {
		site := strings.TrimSpace(*u.CollectorSite)
		if len(site) > 128 {
			return errors.New("site must be at most 128 characters")
		}
		u.CollectorSite = &site
	}
	return nil
}

// ErrParentLoop means a dependency would make a device depend on itself.
var ErrParentLoop = errors.New("a device can't depend on itself, directly or through another device")

// setParent records a dependency, refusing loops. The parent must be visible to this tenant,
// which row-level security guarantees for the lookup.
func setParent(ctx context.Context, tx pgx.Tx, id string, parent *string) error {
	if parent != nil && *parent != "" {
		var loop bool
		err := tx.QueryRow(ctx, `
			WITH RECURSIVE chain AS (
				SELECT id, parent_id FROM devices WHERE id = $2
				UNION ALL
				SELECT d.id, d.parent_id FROM devices d JOIN chain c ON d.id = c.parent_id
			)
			SELECT EXISTS (SELECT 1 FROM chain WHERE id = $1)`, id, *parent).Scan(&loop)
		if err != nil {
			return err
		}
		if loop {
			return ErrParentLoop
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, *parent).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `UPDATE devices SET parent_id = $2 WHERE id = $1`, id, *parent)
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE devices SET parent_id = NULL WHERE id = $1`, id)
	return err
}

// Credentials returns a device and its decrypted credentials, for testing a changed address.
func (s *Store) Credentials(ctx context.Context, tenantID, id string) (Device, snmp.Credentials, error) {
	var d Device
	var creds snmp.Credentials
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var sealed []byte
		err := tx.QueryRow(ctx, `SELECT host, port, snmp_secret FROM devices WHERE id = $1`, id).Scan(&d.Host, &d.Port, &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		plain, err := s.box.Open(sealed, id)
		if err != nil {
			return err
		}
		return json.Unmarshal(plain, &creds)
	})
	return d, creds, err
}

// Update applies an edit and polls the device again straight away.
func (s *Store) Update(ctx context.Context, user auth.User, ip, id string, u DeviceUpdate) (Device, error) {
	u.Host = CanonicalHost(u.Host)
	var out Device
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE devices SET host = $2, port = $3, display_name = $4, poll_interval_s = $5, collector_site = COALESCE($6, collector_site), next_poll_at = now() WHERE id = $1`,
			id, u.Host, u.Port, u.DisplayName, u.PollInterval, u.CollectorSite)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrDuplicate
			}
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := setParent(ctx, tx, id, u.ParentID); err != nil {
			return err
		}
		detail := map[string]any{"port": u.Port, "poll_interval_s": u.PollInterval, "credentials_changed": u.SNMP != nil, "parent_id": u.ParentID, "collector_site": u.CollectorSite}
		if u.SNMP != nil {
			plain, err := json.Marshal(u.SNMP)
			if err != nil {
				return err
			}
			sealed, err := s.box.Seal(plain, id)
			if err != nil {
				return err
			}
			// A reset device starts its signed clock again, and this is how an administrator says so.
			if _, err := tx.Exec(ctx, `DELETE FROM trap_engines WHERE device_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE devices SET snmp_version = $2, snmp_secret = $3 WHERE id = $1`, id, u.SNMP.Version, sealed); err != nil {
				return err
			}
			if err := switchMonitoring(ctx, tx, id, u.SNMP.Version == snmp.VersionNone); err != nil {
				return err
			}
		}
		if err := auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.update", u.Host, ip, detail); err != nil {
			return err
		}
		out, err = scanDevice(tx.QueryRow(ctx, `SELECT `+deviceColumns+` FROM devices d WHERE d.id = $1`, id))
		return err
	})
	return out, err
}

// List returns all of a tenant's devices.
func (s *Store) List(ctx context.Context, tenantID string) ([]Device, error) {
	out := []Device{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+deviceColumns+` FROM devices d ORDER BY d.status IN ('down', 'snmp_down') DESC, lower(COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host))`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDevice(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Get returns one device, or ErrNotFound if the tenant can't see it.
func (s *Store) Get(ctx context.Context, tenantID, id string) (Device, error) {
	var d Device
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		d, err = scanDevice(tx.QueryRow(ctx, `SELECT `+deviceColumns+` FROM devices d WHERE d.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return d, err
}

// Delete removes a device and its ports and events.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var host string
		err := tx.QueryRow(ctx, `DELETE FROM devices WHERE id = $1 RETURNING host`, id).Scan(&host)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.delete", host, ip, nil)
	})
}

// SetMaintenance starts a maintenance window, or ends it when until is nil.
func (s *Store) SetMaintenance(ctx context.Context, user auth.User, ip, id string, until *time.Time) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var host string
		err := tx.QueryRow(ctx, `UPDATE devices SET maintenance_until = $2 WHERE id = $1 RETURNING host`, id, until).Scan(&host)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		detail := map[string]any{"ended": until == nil}
		if until != nil {
			detail = map[string]any{"until": until.UTC().Format(time.RFC3339)}
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "device.maintenance", host, ip, detail)
	})
}

// PollNow makes a device due immediately.
func (s *Store) PollNow(ctx context.Context, tenantID, id string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE devices SET next_poll_at = now() WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// Ports lists a device's ports, in interface order.
func (s *Store) Ports(ctx context.Context, tenantID, deviceID string) ([]Port, error) {
	out := []Port{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, device_id::text, if_index, name, alias, COALESCE(if_type, 0), speed_bps, admin_up, oper_up, in_bps, out_bps, in_errors, out_errors, mac, mtu, in_pps, out_pps, last_change_at,
				descr, duplex, pvid, trunk, in_discards, out_discards, in_unknown, promiscuous, connector_present, has_ipv6, vlans, ignored
			FROM ports WHERE device_id = $1 ORDER BY if_index`, deviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p Port
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.IfIndex, &p.Name, &p.Alias, &p.IfType, &p.SpeedBps, &p.AdminUp, &p.OperUp, &p.InBps, &p.OutBps, &p.InErrors, &p.OutErrors, &p.MAC, &p.MTU, &p.InPps, &p.OutPps, &p.LastChangeAt,
				&p.Descr, &p.Duplex, &p.PVID, &p.Trunk, &p.InDiscards, &p.OutDiscards, &p.InUnknown, &p.Promiscuous, &p.ConnectorPresent, &p.HasIPv6, &p.VLANs, &p.Ignored); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	markLayers(out)
	return out, err
}

// Events returns recent events, for one device or (with an empty ID) the whole tenant.
func (s *Store) Events(ctx context.Context, tenantID, deviceID string, limit int) ([]Event, error) {
	out := []Event{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT e.id, e.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), e.severity, e.message, e.at
			FROM device_events e JOIN devices d ON d.id = e.device_id
			WHERE ($1 = '' OR e.device_id = NULLIF($1, '')::uuid)
			ORDER BY e.at DESC, e.id DESC LIMIT $2`, deviceID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Message, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// Overview summarises a tenant's network.
// LiveDevice is one device's line in the overview's live panel.
type LiveDevice struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Host       string   `json:"host"`
	Status     string   `json:"status"`
	InBps      float64  `json:"in_bps"`
	OutBps     float64  `json:"out_bps"`
	PortsUp    int      `json:"ports_up"`
	PortsTotal int      `json:"ports_total"`
	CPUPercent *float64 `json:"cpu_percent"`
}

type Overview struct {
	DevicesTotal int `json:"devices_total"`
	DevicesUp    int `json:"devices_up"`
	DevicesDown  int `json:"devices_down"`
	// DevicesUnreachable is the part of DevicesDown not answering at all, rather than only over SNMP.
	DevicesUnreachable int `json:"devices_unreachable"`
	// CustomerLinksDown counts enabled ports down whose description names a customer.
	CustomerLinksDown int          `json:"customer_links_down"`
	PortsTotal        int          `json:"ports_total"`
	PortsUp           int          `json:"ports_up"`
	PortsDown         int          `json:"ports_down"`
	InBps             float64      `json:"in_bps"`
	OutBps            float64      `json:"out_bps"`
	Down              []Device     `json:"down"`
	BusiestPorts      []Port       `json:"busiest_ports"`
	Events            []Event      `json:"events"`
	Devices           []LiveDevice `json:"devices"`
	// Uplink and Exchange add up the ports described UPLINK: and EX:.
	Uplink   RoleTraffic `json:"uplink"`
	Exchange RoleTraffic `json:"exchange"`
}

// GetOverview builds the numbers for the overview page.
func (s *Store) GetOverview(ctx context.Context, tenantID string) (Overview, error) {
	o := Overview{Down: []Device{}, BusiestPorts: []Port{}, Devices: []LiveDevice{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE status = 'up'), count(*) FILTER (WHERE status IN ('down', 'snmp_down')), count(*) FILTER (WHERE status = 'down') FROM devices`).
			Scan(&o.DevicesTotal, &o.DevicesUp, &o.DevicesDown, &o.DevicesUnreachable)
		if err != nil {
			return err
		}
		// Trouble first, then the busiest. A device that isn't answering has no live traffic to show.
		rows, err := tx.Query(ctx, `
			SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.host, d.status,
			       CASE WHEN d.status = 'up' THEN COALESCE(sum(p.in_bps), 0) ELSE 0 END, CASE WHEN d.status = 'up' THEN COALESCE(sum(p.out_bps), 0) ELSE 0 END,
			       count(p.id) FILTER (WHERE p.oper_up), count(p.id), d.cpu_percent
			FROM devices d LEFT JOIN ports p ON p.device_id = d.id
			GROUP BY d.id ORDER BY d.status = 'up', COALESCE(sum(p.in_bps), 0) + COALESCE(sum(p.out_bps), 0) DESC, d.id LIMIT 8`)
		if err != nil {
			return err
		}
		o.Devices, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (LiveDevice, error) {
			var d LiveDevice
			err := row.Scan(&d.ID, &d.Name, &d.Host, &d.Status, &d.InBps, &d.OutBps, &d.PortsUp, &d.PortsTotal, &d.CPUPercent)
			return d, err
		})
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE oper_up), count(*) FILTER (WHERE admin_up AND NOT oper_up),
			       COALESCE(sum(in_bps), 0), COALESCE(sum(out_bps), 0),
			       count(*) FILTER (WHERE admin_up AND NOT oper_up AND NOT ignored AND alias ~* '^\s*cust(omer)?\s*[:-]')
			FROM ports p WHERE EXISTS (SELECT 1 FROM devices d WHERE d.id = p.device_id AND d.status = 'up')`).
			Scan(&o.PortsTotal, &o.PortsUp, &o.PortsDown, &o.InBps, &o.OutBps, &o.CustomerLinksDown)
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT `+deviceColumns+` FROM devices d WHERE d.status IN ('down', 'snmp_down') ORDER BY d.host LIMIT 20`)
		if err != nil {
			return err
		}
		for rows.Next() {
			d, err := scanDevice(rows)
			if err != nil {
				rows.Close()
				return err
			}
			o.Down = append(o.Down, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT p.id::text, p.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), p.if_index, p.name, p.alias,
			       p.speed_bps, p.admin_up, p.oper_up, p.in_bps, p.out_bps, p.in_errors, p.out_errors
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE p.speed_bps > 0 AND d.status = 'up'
			ORDER BY greatest(p.in_bps, p.out_bps) / p.speed_bps DESC LIMIT 6`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p Port
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.IfIndex, &p.Name, &p.Alias, &p.SpeedBps, &p.AdminUp, &p.OperUp, &p.InBps, &p.OutBps, &p.InErrors, &p.OutErrors); err != nil {
				return err
			}
			o.BusiestPorts = append(o.BusiestPorts, p)
		}
		return rows.Err()
	})
	if err != nil {
		return Overview{}, fmt.Errorf("build overview: %w", err)
	}
	if o.Events, err = s.Events(ctx, tenantID, "", 8); err != nil {
		return o, err
	}
	if _, o.Uplink, err = s.RolePorts(ctx, tenantID, "uplink"); err != nil {
		return o, err
	}
	_, o.Exchange, err = s.RolePorts(ctx, tenantID, "exchange")
	return o, err
}

// AllEvents returns the tenant's event log, newest first. beforeID pages backwards; 0 starts at the newest.
func (s *Store) AllEvents(ctx context.Context, tenantID string, beforeID int64, limit int) ([]Event, error) {
	out := []Event{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT e.id, e.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), e.severity, e.message, e.at
			FROM device_events e JOIN devices d ON d.id = e.device_id
			WHERE ($1 = 0 OR e.id < $1) ORDER BY e.id DESC LIMIT $2`, beforeID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Event
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Message, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

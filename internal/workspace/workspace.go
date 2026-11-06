// Package workspace puts together everything about one customer or project: the devices and ports
// someone gave it, and what NOCOne works out from its IPs and VLANs, with the problems on them.
package workspace

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// ErrNotFound means there's no such customer or project, or no such device or port.
var ErrNotFound = errors.New("not found")

// maxHosts keeps the chain to what a page can show.
const maxHosts = 500

// maxPorts is how many ports one workspace lists.
const maxPorts = 400

// Why a device or port is in the workspace.
const (
	WhyAssigned    = "assigned"    // someone put it here
	WhyDescription = "description" // its description names the customer
	WhyHost        = "host"        // one of the IPs is plugged into it
	WhyVLAN        = "vlan"        // it carries one of the VLANs
	WhyAddress     = "address"     // the device has one of the IPs itself
	WhyPort        = "port"        // someone put one of its ports here
	WhyGroup       = "group"       // it's in a device group the workspace includes
	WhyPattern     = "pattern"     // its description matches one of the workspace's patterns
)

// Host is one IP followed through the network: its MAC address, then the switch port it's plugged into.
type Host struct {
	Address    string     `json:"address"`
	Name       string     `json:"name"`
	MAC        string     `json:"mac"`
	DeviceID   string     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	Port       string     `json:"port"`
	PortID     string     `json:"port_id"`
	PortUp     *bool      `json:"port_up"`
	VLAN       string     `json:"vlan"`
	LastSeen   *time.Time `json:"last_seen"`
}

// Device is a device in the workspace.
type Device struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Status   string   `json:"status"`
	Why      []string `json:"why"`
	Assigned bool     `json:"assigned"`
	Problems int      `json:"problems"`
}

// Port is a port in the workspace.
type Port struct {
	ID         string   `json:"id"`
	DeviceID   string   `json:"device_id"`
	DeviceName string   `json:"device_name"`
	Name       string   `json:"name"`
	Alias      string   `json:"alias"`
	AdminUp    bool     `json:"admin_up"`
	OperUp     bool     `json:"oper_up"`
	Trunk      bool     `json:"trunk"`
	PVID       int      `json:"pvid"`
	VLANs      []int    `json:"vlans"`
	InBps      float64  `json:"in_bps"`
	OutBps     float64  `json:"out_bps"`
	SpeedBps   float64  `json:"speed_bps"`
	Why        []string `json:"why"`
	Assigned   bool     `json:"assigned"`
}

// VLAN is one of the workspace's VLANs and where it runs.
type VLAN struct {
	ID      string `json:"id"`
	Number  int    `json:"number"`
	Name    string `json:"name"`
	Access  int    `json:"access"`
	Trunks  int    `json:"trunks"`
	Devices int    `json:"devices"`
}

// Problem is an open problem on one of the workspace's devices.
type Problem struct {
	ID         string     `json:"id"`
	DeviceID   string     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	Severity   string     `json:"severity"`
	Title      string     `json:"title"`
	OpenedAt   *time.Time `json:"opened_at"`
}

// Workspace is everything about one customer or project.
type Workspace struct {
	Subnets  []string  `json:"subnets"`
	Hosts    []Host    `json:"hosts"`
	More     bool      `json:"more_hosts"`
	Devices  []Device  `json:"devices"`
	Ports    []Port    `json:"ports"`
	VLANs    []VLAN    `json:"vlans"`
	Problems []Problem `json:"problems"`
}

// Store reads and changes workspaces.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a store on the pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

const deviceName = `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`

// Get works out the workspace of one customer or project.
func (s *Store) Get(ctx context.Context, tenantID, clientID string) (Workspace, error) {
	w := Workspace{Subnets: []string{}, Hosts: []Host{}, Devices: []Device{}, Ports: []Port{}, VLANs: []VLAN{}, Problems: []Problem{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM ipam_clients WHERE id = $1`, clientID).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT cidr::text FROM ipam_subnets WHERE client_id = $1 ORDER BY cidr`, clientID)
		if err != nil {
			return err
		}
		if w.Subnets, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}

		devices := map[string]*Device{}
		ports := map[string]*Port{}
		addDevice := func(id, why string) {
			if id == "" {
				return
			}
			d := devices[id]
			if d == nil {
				d = &Device{ID: id, Why: []string{}}
				devices[id] = d
			}
			if !slices.Contains(d.Why, why) {
				d.Why = append(d.Why, why)
			}
		}
		addPort := func(id, why string) {
			if id == "" {
				return
			}
			p := ports[id]
			if p == nil {
				p = &Port{ID: id, Why: []string{}}
				ports[id] = p
			}
			if !slices.Contains(p.Why, why) {
				p.Why = append(p.Why, why)
			}
		}

		// The IPs, and their MAC addresses from the plan or from routers' ARP tables.
		rows, err = tx.Query(ctx, `SELECT host(a.address), COALESCE(NULLIF(a.hostname, ''), NULLIF(a.dns_name, ''), ''), lower(a.mac), COALESCE(a.device_id::text, '')
			FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id
			WHERE COALESCE(a.client_id, n.client_id) = $1 ORDER BY a.address LIMIT $2`, clientID, maxHosts+1)
		if err != nil {
			return err
		}
		var owners []string
		for rows.Next() {
			var h Host
			var owner string
			if err := rows.Scan(&h.Address, &h.Name, &h.MAC, &owner); err != nil {
				rows.Close()
				return err
			}
			w.Hosts = append(w.Hosts, h)
			owners = append(owners, owner)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(w.Hosts) > maxHosts {
			w.Hosts, owners, w.More = w.Hosts[:maxHosts], owners[:maxHosts], true
		}
		for _, owner := range owners {
			addDevice(owner, WhyAddress)
		}
		var missing []string
		for _, h := range w.Hosts {
			if h.MAC == "" {
				missing = append(missing, h.Address)
			}
		}
		if len(missing) > 0 {
			rows, err := tx.Query(ctx, `SELECT DISTINCT ON (e.attrs->>'address') e.attrs->>'address', lower(e.attrs->>'mac') FROM entities e
				WHERE e.kind = 'arp' AND e.attrs->>'address' = ANY($1) AND COALESCE(e.attrs->>'mac', '') <> '' AND COALESCE(e.attrs->>'type', '') <> 'invalid'
				ORDER BY e.attrs->>'address', e.last_seen DESC`, missing)
			if err != nil {
				return err
			}
			found := map[string]string{}
			for rows.Next() {
				var addr, mac string
				if err := rows.Scan(&addr, &mac); err != nil {
					rows.Close()
					return err
				}
				found[addr] = mac
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for i := range w.Hosts {
				if w.Hosts[i].MAC == "" {
					w.Hosts[i].MAC = found[w.Hosts[i].Address]
				}
			}
		}
		var macs []string
		for _, h := range w.Hosts {
			if h.MAC != "" && !slices.Contains(macs, h.MAC) {
				macs = append(macs, h.MAC)
			}
		}
		plugged, err := device.PortsOfMACs(ctx, tx, macs)
		if err != nil {
			return err
		}
		for i := range w.Hosts {
			h := &w.Hosts[i]
			if at, ok := plugged[h.MAC]; ok && h.MAC != "" && at.Edge {
				h.DeviceID, h.DeviceName, h.Port, h.PortID, h.PortUp, h.VLAN = at.DeviceID, at.DeviceName, at.Port, at.PortID, at.PortUp, at.VLAN
				seen := at.LastSeen
				h.LastSeen = &seen
				addDevice(at.DeviceID, WhyHost)
				addPort(at.PortID, WhyHost)
			}
		}

		// Devices and ports someone put here.
		rows, err = tx.Query(ctx, `SELECT device_id::text FROM ipam_client_devices WHERE client_id = $1`, clientID)
		if err != nil {
			return err
		}
		assignedDevices, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range assignedDevices {
			addDevice(id, WhyAssigned)
		}
		rows, err = tx.Query(ctx, `SELECT port_id::text FROM ipam_client_ports WHERE client_id = $1`, clientID)
		if err != nil {
			return err
		}
		assignedPorts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range assignedPorts {
			addPort(id, WhyAssigned)
		}

		// Rules: whole device groups, and ports whose description matches a pattern.
		rows, err = tx.Query(ctx, `SELECT DISTINCT m.device_id::text FROM ipam_client_groups g JOIN device_group_members m ON m.group_id = g.group_id WHERE g.client_id = $1`, clientID)
		if err != nil {
			return err
		}
		grouped, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range grouped {
			addDevice(id, WhyGroup)
		}
		rows, err = tx.Query(ctx, `SELECT DISTINCT p.id::text FROM ipam_clients c CROSS JOIN LATERAL unnest(c.port_patterns) pat
			JOIN ports p ON text_matches(pat, p.alias) WHERE c.id = $1 LIMIT $2`, clientID, maxPorts)
		if err != nil {
			return err
		}
		matched, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range matched {
			addPort(id, WhyPattern)
		}

		// Ports whose description names it.
		if len(name) >= 3 {
			rows, err := tx.Query(ctx, `SELECT p.id::text FROM ports p WHERE p.alias ILIKE '%' || replace(replace(replace($1, '\', '\\'), '%', '\%'), '_', '\_') || '%' LIMIT 100`, name)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, id := range ids {
				addPort(id, WhyDescription)
			}
		}

		// The VLANs: its own, and those of its subnets. Then the ports that carry them.
		rows, err = tx.Query(ctx, `SELECT DISTINCT v.id::text, v.number, v.name FROM ipam_vlans v
			WHERE v.client_id = $1 OR v.id IN (SELECT n.vlan_id FROM ipam_subnets n WHERE n.client_id = $1) ORDER BY v.number`, clientID)
		if err != nil {
			return err
		}
		if w.VLANs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (VLAN, error) {
			var v VLAN
			return v, r.Scan(&v.ID, &v.Number, &v.Name)
		}); err != nil {
			return err
		}
		if w.VLANs == nil {
			w.VLANs = []VLAN{}
		}
		numbers := make([]int, 0, len(w.VLANs))
		for _, v := range w.VLANs {
			numbers = append(numbers, v.Number)
		}
		if len(numbers) > 0 {
			rows, err := tx.Query(ctx, `SELECT p.id::text FROM ports p
				WHERE p.pvid = ANY($1) OR EXISTS (SELECT 1 FROM jsonb_array_elements(p.vlans) x WHERE (x->>'id')::int = ANY($1)) LIMIT $2`, numbers, maxPorts)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, id := range ids {
				addPort(id, WhyVLAN)
			}
		}

		// Fill in the ports, and the devices they're on.
		ids := make([]string, 0, len(ports))
		for id := range ports {
			ids = append(ids, id)
		}
		rows, err = tx.Query(ctx, `SELECT p.id::text, p.device_id::text, `+deviceName+`, p.name, p.alias, p.admin_up, p.oper_up, p.trunk, p.pvid,
			COALESCE((SELECT array_agg((x->>'id')::int ORDER BY (x->>'id')::int) FROM jsonb_array_elements(p.vlans) x), '{}'), p.in_bps, p.out_bps, COALESCE(p.speed_bps, 0)
			FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.id = ANY($1::uuid[])`, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p Port
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Name, &p.Alias, &p.AdminUp, &p.OperUp, &p.Trunk, &p.PVID, &p.VLANs, &p.InBps, &p.OutBps, &p.SpeedBps); err != nil {
				rows.Close()
				return err
			}
			p.Why = ports[p.ID].Why
			p.Assigned = slices.Contains(p.Why, WhyAssigned)
			w.Ports = append(w.Ports, p)
			for _, why := range p.Why {
				if why == WhyAssigned {
					why = WhyPort // the device isn't given, one of its ports is
				}
				addDevice(p.DeviceID, why)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		sort.Slice(w.Ports, func(i, j int) bool {
			a, b := w.Ports[i], w.Ports[j]
			if a.DeviceName != b.DeviceName {
				return strings.ToLower(a.DeviceName) < strings.ToLower(b.DeviceName)
			}
			return portLess(a.Name, b.Name)
		})
		for i := range w.VLANs {
			v := &w.VLANs[i]
			on := map[string]bool{}
			for _, p := range w.Ports {
				carries := p.PVID == v.Number || slices.Contains(p.VLANs, v.Number)
				if !carries {
					continue
				}
				on[p.DeviceID] = true
				if p.Trunk {
					v.Trunks++
				} else {
					v.Access++
				}
			}
			v.Devices = len(on)
		}

		deviceIDs := make([]string, 0, len(devices))
		for id := range devices {
			deviceIDs = append(deviceIDs, id)
		}
		rows, err = tx.Query(ctx, `SELECT d.id::text, `+deviceName+`, d.host, d.status FROM devices d WHERE d.id = ANY($1::uuid[])`, deviceIDs)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d Device
			if err := rows.Scan(&d.ID, &d.Name, &d.Host, &d.Status); err != nil {
				rows.Close()
				return err
			}
			d.Why = devices[d.ID].Why
			d.Assigned = slices.Contains(d.Why, WhyAssigned)
			w.Devices = append(w.Devices, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		rows, err = tx.Query(ctx, `SELECT p.id::text, p.device_id::text, `+deviceName+`, p.severity, p.title, p.opened_at
			FROM problems p JOIN devices d ON d.id = p.device_id
			WHERE p.state = 'open' AND p.device_id = ANY($1::uuid[])
			ORDER BY CASE p.severity WHEN 'critical' THEN 0 WHEN 'serious' THEN 1 ELSE 2 END, p.opened_at DESC LIMIT 100`, deviceIDs)
		if err != nil {
			return err
		}
		if w.Problems, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Problem, error) {
			var p Problem
			return p, r.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.Severity, &p.Title, &p.OpenedAt)
		}); err != nil {
			return err
		}
		if w.Problems == nil {
			w.Problems = []Problem{}
		}
		for i := range w.Devices {
			for _, p := range w.Problems {
				if p.DeviceID == w.Devices[i].ID {
					w.Devices[i].Problems++
				}
			}
		}
		sort.Slice(w.Devices, func(i, j int) bool {
			a, b := w.Devices[i], w.Devices[j]
			if (a.Status == "up") != (b.Status == "up") {
				return a.Status != "up"
			}
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		})
		return nil
	})
	return w, err
}

// portLess sorts port names with their numbers in order, so Gi0/2 comes before Gi0/10.
func portLess(a, b string) bool {
	for a != "" && b != "" {
		da, db := digits(a), digits(b)
		if da > 0 && db > 0 {
			na, nb := strings.TrimLeft(a[:da], "0"), strings.TrimLeft(b[:db], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// Actor is who makes a change, for the audit log.
type Actor struct {
	User auth.User
	IP   string
}

// Assign puts a device or a port in a workspace. Doing it twice changes nothing.
func (s *Store) Assign(ctx context.Context, a Actor, clientID, kind, id string) error {
	return s.change(ctx, a, clientID, kind, id, true)
}

// Unassign takes a device or a port out of a workspace. What's found from its IPs or VLANs stays.
func (s *Store) Unassign(ctx context.Context, a Actor, clientID, kind, id string) error {
	return s.change(ctx, a, clientID, kind, id, false)
}

func (s *Store) change(ctx context.Context, a Actor, clientID, kind, id string, add bool) error {
	// Fixed text chosen here, never taken from the request.
	tables := map[string][3]string{
		"device": {"ipam_client_devices", "device_id", `SELECT ` + deviceName + ` FROM devices d WHERE d.id = $1`},
		"port":   {"ipam_client_ports", "port_id", `SELECT ` + deviceName + ` || ' ' || p.name FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.id = $1`},
	}
	t, known := tables[kind]
	if !known {
		return ErrNotFound
	}
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var client, target string
		if err := tx.QueryRow(ctx, `SELECT name FROM ipam_clients WHERE id = $1`, clientID).Scan(&client); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.QueryRow(ctx, t[2], id).Scan(&target); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		action := "workspace.assign"
		if add {
			if _, err := tx.Exec(ctx, `INSERT INTO `+t[0]+` (tenant_id, client_id, `+t[1]+`) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, a.User.TenantID, clientID, id); err != nil {
				return err
			}
		} else {
			action = "workspace.unassign"
			if _, err := tx.Exec(ctx, `DELETE FROM `+t[0]+` WHERE client_id = $1 AND `+t[1]+` = $2`, clientID, id); err != nil {
				return err
			}
		}
		return auth.Audit(ctx, tx, a.User.TenantID, a.User.ID, a.User.Username, action, client, a.IP, map[string]any{kind: target})
	})
}

// Rules put devices and ports in a workspace without anyone picking them one by one.
type Rules struct {
	GroupIDs     []string `json:"group_ids"`
	PortPatterns []string `json:"port_patterns"`
}

// maxPatterns keeps the list to something a person reads.
const maxPatterns = 50

// GetRules reads a workspace's rules.
func (s *Store) GetRules(ctx context.Context, tenantID, clientID string) (Rules, error) {
	out := Rules{GroupIDs: []string{}, PortPatterns: []string{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT port_patterns FROM ipam_clients WHERE id = $1`, clientID).Scan(&out.PortPatterns); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT group_id::text FROM ipam_client_groups WHERE client_id = $1 ORDER BY group_id`, clientID)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if ids != nil {
			out.GroupIDs = ids
		}
		return err
	})
	return out, err
}

// SaveRules replaces a workspace's rules.
func (s *Store) SaveRules(ctx context.Context, a Actor, clientID string, in Rules) error {
	patterns := []string{}
	for _, p := range in.PortPatterns {
		p = strings.TrimSpace(p)
		if p == "" || slices.Contains(patterns, p) {
			continue
		}
		if len(p) > 120 {
			return auth.FormError("A pattern can be at most 120 characters.")
		}
		if strings.Trim(p, "*?") == "" {
			return auth.FormError("A pattern of only * or ? would take every port. Write some of the description too.")
		}
		patterns = append(patterns, p)
	}
	if len(patterns) > maxPatterns {
		return auth.FormError("At most 50 patterns.")
	}
	groups := []string{}
	for _, g := range in.GroupIDs {
		if !uuidLike(g) {
			return auth.FormError("Choose groups from the list.")
		}
		if !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	return db.InTenant(ctx, s.pool, a.User.TenantID, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, `UPDATE ipam_clients SET port_patterns = $2 WHERE id = $1 RETURNING name`, clientID, patterns).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var known int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM device_groups WHERE id = ANY($1::uuid[])`, groups).Scan(&known); err != nil {
			return err
		}
		if known != len(groups) {
			return auth.FormError("One of those groups no longer exists.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM ipam_client_groups WHERE client_id = $1 AND NOT group_id = ANY($2::uuid[])`, clientID, groups); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ipam_client_groups (tenant_id, client_id, group_id) SELECT $1, $2, g FROM unnest($3::uuid[]) g ON CONFLICT DO NOTHING`, a.User.TenantID, clientID, groups); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, a.User.TenantID, a.User.ID, a.User.Username, "workspace.rules", name, a.IP, map[string]any{"groups": len(groups), "patterns": patterns})
	})
}

func uuidLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if r != '-' {
				return false
			}
		case (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F'):
			return false
		}
	}
	return true
}

// Affected is a customer or project that a device or port belongs to.
type Affected struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Why  []string `json:"why"`
}

// AffectedBy says which customers or projects a device, or one port on it, belongs to.
func (s *Store) AffectedBy(ctx context.Context, tenantID, deviceID, portID string) ([]Affected, error) {
	out := []Affected{}
	var port *string
	if portID != "" {
		port = &portID
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT client_id::text, name, why FROM clients_affected($1::uuid, $2::uuid)`, deviceID, port)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Affected, error) {
			var a Affected
			return a, r.Scan(&a.ID, &a.Name, &a.Why)
		})
		if list != nil {
			out = list
		}
		return err
	})
	return out, err
}

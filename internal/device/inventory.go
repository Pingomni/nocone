package device

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// Entity is one collected item, such as a sensor or a BGP peer.
type Entity struct {
	ID        string            `json:"id"`
	DeviceID  string            `json:"device_id"`
	Kind      string            `json:"kind"`
	Name      string            `json:"name"`
	Value     *float64          `json:"value"`
	Unit      string            `json:"unit"`
	State     string            `json:"state"`
	StateText string            `json:"state_text"`
	Attrs     map[string]string `json:"attrs"`
	LastSeen  time.Time         `json:"last_seen"`
	// LimitLow to LimitWarnHigh are the limits someone set. Limits holds what applies, with
	// calculated limits filling the gaps, and Event says how the reading stands against it.
	LimitLow       *float64     `json:"limit_low"`
	LimitHigh      *float64     `json:"limit_high"`
	LimitWarnLow   *float64     `json:"limit_warn_low"`
	LimitWarnHigh  *float64     `json:"limit_warn_high"`
	LimitsAuto     bool         `json:"limits_auto"`
	Ignored        bool         `json:"ignored"`
	Class          string       `json:"class"`
	Limits         SensorLimits `json:"limits"`
	Event          string       `json:"event"`
	EventChangedAt *time.Time   `json:"event_changed_at"`
}

// Entities lists everything collected for a device. FDB and ARP tables can be large, so a limit applies.
func (s *Store) Entities(ctx context.Context, tenantID, deviceID string) ([]Entity, error) {
	out := []Entity{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, device_id::text, kind, name, value, unit, state, state_text, attrs, last_seen, limit_low, limit_high, ignored, limit_warn_low, limit_warn_high, limits_auto, baseline_value, event_changed_at
			FROM entities WHERE device_id = $1 ORDER BY kind, lower(name) LIMIT 5000`, deviceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entity
			var baseline *float64
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.Kind, &e.Name, &e.Value, &e.Unit, &e.State, &e.StateText, &e.Attrs, &e.LastSeen, &e.LimitLow, &e.LimitHigh, &e.Ignored, &e.LimitWarnLow, &e.LimitWarnHigh, &e.LimitsAuto, &baseline, &e.EventChangedAt); err != nil {
				return err
			}
			e.Class = SensorClass(e.Unit)
			if e.Kind == "sensor" {
				e.Limits = EffectiveLimits(e.Class, baseline, e.LimitsAuto, SensorLimits{Low: e.LimitLow, WarnLow: e.LimitWarnLow, WarnHigh: e.LimitWarnHigh, High: e.LimitHigh})
			} else {
				e.Limits = SensorLimits{Low: e.LimitLow, WarnLow: e.LimitWarnLow, WarnHigh: e.LimitWarnHigh, High: e.LimitHigh}
			}
			e.Event = ReadingEvent(e.Value, e.Limits, e.State, e.Ignored)
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// AgentItem is one measurement from an installed agent.
type AgentItem struct {
	Kind  string   `json:"kind"`
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
	Unit  string   `json:"unit"`
	// State is ok, warning or critical, for what can be healthy or not, such as a service.
	State     string            `json:"state"`
	StateText string            `json:"state_text"`
	Attrs     map[string]string `json:"attrs"`
}

// StoreAgentReport replaces what the agent last reported for a device.
func (s *Store) StoreAgentReport(ctx context.Context, tenantID, deviceID string, items []AgentItem) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, deviceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		keys := make([]string, 0, len(items))
		for _, item := range items {
			if item.Kind == "" || item.Key == "" || len(item.Key) > 200 || len(item.Name) > 200 || len(item.Kind) > 40 || len(item.StateText) > 200 {
				continue
			}
			if item.State != "" && item.State != "ok" && item.State != "warning" && item.State != "critical" {
				continue
			}
			key := "agent:" + item.Key
			keys = append(keys, key)
			attrs, err := json.Marshal(item.Attrs)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, attrs, state, state_text)
				VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8::jsonb, '{}'), $9, $10)
				ON CONFLICT (device_id, kind, key) DO UPDATE SET name = $5, value = $6, unit = $7, attrs = COALESCE($8::jsonb, '{}'), state = $9, state_text = $10, last_seen = now()`,
				tenantID, deviceID, item.Kind, key, item.Name, item.Value, item.Unit, attrs, item.State, item.StateText)
			if err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND key LIKE 'agent:%' AND NOT (key = ANY($2))`, deviceID, keys)
		return err
	})
}

// AllEntities lists collected items across devices, with problems first.
func (s *Store) AllEntities(ctx context.Context, tenantID, kind, state string) ([]FleetEntity, error) {
	out := []FleetEntity{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT e.id::text, e.device_id::text, e.kind, e.name, e.value, e.unit, e.state, e.state_text, e.attrs, e.last_seen,
				COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host),
				e.limit_low, e.limit_high, e.limit_warn_low, e.limit_warn_high, e.limits_auto, e.baseline_value, e.ignored, e.event_changed_at
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE ($1 = '' OR e.kind = $1) AND ($2 = '' OR e.state = $2)
			ORDER BY CASE e.state WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END, e.value DESC NULLS LAST, e.name
			LIMIT 2000`, kind, state)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e FleetEntity
			var baseline *float64
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.Kind, &e.Name, &e.Value, &e.Unit, &e.State, &e.StateText, &e.Attrs, &e.LastSeen, &e.DeviceName, &e.LimitLow, &e.LimitHigh, &e.LimitWarnLow, &e.LimitWarnHigh, &e.LimitsAuto, &baseline, &e.Ignored, &e.EventChangedAt); err != nil {
				return err
			}
			e.Class = SensorClass(e.Unit)
			e.Limits = SensorLimits{Low: e.LimitLow, WarnLow: e.LimitWarnLow, WarnHigh: e.LimitWarnHigh, High: e.LimitHigh}
			if e.Kind == "sensor" {
				e.Limits = EffectiveLimits(e.Class, baseline, e.LimitsAuto, e.Limits)
			}
			e.Event = ReadingEvent(e.Value, e.Limits, e.State, e.Ignored)
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// FleetEntity is an entity with the device it belongs to.
type FleetEntity struct {
	Entity
	DeviceName string `json:"device_name"`
}

// Dashboard returns a user's saved dashboard layout as JSON.
func (s *Store) Dashboard(ctx context.Context, user auth.User) ([]byte, error) {
	var layout []byte
	err := s.pool.QueryRow(ctx, `SELECT dashboard FROM users WHERE id = $1`, user.ID).Scan(&layout)
	return layout, err
}

// SaveDashboard stores a user's dashboard layout.
func (s *Store) SaveDashboard(ctx context.Context, user auth.User, layout any) error {
	data, err := json.Marshal(layout)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE users SET dashboard = $2 WHERE id = $1`, user.ID, data)
	return err
}

// EntityBelongs reports whether an entity is on a device the tenant can see.
func (s *Store) EntityBelongs(ctx context.Context, tenantID, deviceID, entityID string) (bool, error) {
	var ok bool
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entities WHERE id = $1 AND device_id = $2)`, entityID, deviceID).Scan(&ok)
	})
	return ok, err
}

// PortFilter narrows the all-ports list.
type PortFilter struct {
	Query string
	State string // "", "up", "down" or "disabled"
	// Kind is "", "physical" or "virtual". Duplex is "", "full" or "half". SpeedBps of zero means any.
	Kind     string
	Duplex   string
	SpeedBps int64
	// Problems shows only ports with errors or discards.
	Problems bool
	Limit    int
}

// physicalIfTypes are interface types that are real hardware, from the IANA ifType list. The web
// app's list in lib/ports.ts must match.
// vlanInterfacePattern finds routed VLAN interfaces by name: Juniper's irb.100, Cisco's BD10 and BDI10,
// and Vlan10 and the like. Devices often report these as Ethernet, so their type can't say what they are.
// The web pages use the same rule.
const vlanInterfacePattern = `^(irb(\.[0-9]+)?$|(vlan|vlanif|vl|bd|bdi|bvi)[-_ ]?[0-9])`

var physicalIfTypes = []int32{6, 7, 26, 39, 56, 62, 69, 71, 117, 250}

// AllPorts lists a tenant's ports across devices, busiest first.
func (s *Store) AllPorts(ctx context.Context, tenantID string, f PortFilter) ([]Port, error) {
	out := []Port{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id::text, p.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), p.if_index, p.name, p.alias,
				p.speed_bps, p.admin_up, p.oper_up, p.in_bps, p.out_bps, p.in_errors, p.out_errors,
				COALESCE(p.if_type, 0), p.duplex, p.pvid, p.trunk, p.mtu, p.mac, p.in_discards, p.out_discards
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE ($1 = '' OR p.name ILIKE $1 OR p.alias ILIKE $1 OR d.sys_name ILIKE $1 OR d.display_name ILIKE $1 OR d.host ILIKE $1)
			  AND ($2 = '' OR ($2 = 'up' AND p.oper_up) OR ($2 = 'down' AND p.admin_up AND NOT p.oper_up) OR ($2 = 'disabled' AND NOT p.admin_up))
			  AND ($4 = ''
			    OR ($4 = 'vlan' AND p.name ~* '`+vlanInterfacePattern+`')
			    OR ($4 = 'physical' AND COALESCE(p.if_type, 0) = ANY($5::int[]) AND p.name !~* '`+vlanInterfacePattern+`' AND p.name !~ '\.[0-9]+$')
			    OR ($4 = 'virtual' AND (NOT COALESCE(p.if_type, 0) = ANY($5::int[]) OR p.name ~* '`+vlanInterfacePattern+`' OR p.name ~ '\.[0-9]+$')))
			  AND ($6 = '' OR p.duplex = $6) AND ($7::bigint = 0 OR p.speed_bps = $7)
			  AND (NOT $8 OR p.in_errors + p.out_errors + p.in_discards + p.out_discards > 0)
			ORDER BY CASE WHEN p.speed_bps > 0 THEN greatest(p.in_bps, p.out_bps) / p.speed_bps ELSE 0 END DESC, p.name
			LIMIT $3`, likePattern(f.Query), f.State, f.Limit, f.Kind, physicalIfTypes, f.Duplex, f.SpeedBps, f.Problems)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p Port
			if err := rows.Scan(&p.ID, &p.DeviceID, &p.DeviceName, &p.IfIndex, &p.Name, &p.Alias, &p.SpeedBps, &p.AdminUp, &p.OperUp, &p.InBps, &p.OutBps, &p.InErrors, &p.OutErrors, &p.IfType, &p.Duplex, &p.PVID, &p.Trunk, &p.MTU, &p.MAC, &p.InDiscards, &p.OutDiscards); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// likePattern makes a contains pattern, escaping what the user typed so it can't act as a wildcard.
func likePattern(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
}

// SearchResult is one hit from the global search.
type SearchResult struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	DeviceID string `json:"device_id"`
	// Link is where it opens, when that is not a device.
	Link string `json:"link"`
}

// Search looks across devices, ports and collected data such as IP and MAC addresses.
func (s *Store) Search(ctx context.Context, tenantID, query string) ([]SearchResult, error) {
	out := []SearchResult{}
	pattern := likePattern(query)
	if pattern == "" {
		return out, nil
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			(SELECT 'device', COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.host || ' ' || d.sys_descr, d.id::text, ''
			 FROM devices d WHERE d.display_name ILIKE $1 OR d.sys_name ILIKE $1 OR d.host ILIKE $1 OR d.sys_descr ILIKE $1 OR d.sys_location ILIKE $1 LIMIT 20)
			UNION ALL
			(SELECT 'port', p.name, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) || ' ' || p.alias, d.id::text, ''
			 FROM ports p JOIN devices d ON d.id = p.device_id WHERE p.name ILIKE $1 OR p.alias ILIKE $1 LIMIT 20)
			UNION ALL
			(SELECT replace(e.kind, '_', ' '), e.name, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), d.id::text, ''
			 FROM entities e JOIN devices d ON d.id = e.device_id WHERE e.name ILIKE $1 OR e.attrs::text ILIKE $1 LIMIT 30)
			UNION ALL
			(SELECT 'subnet', n.cidr::text, n.description, '', '/ipam/subnets/' || n.id::text
			 FROM ipam_subnets n WHERE n.cidr::text ILIKE $1 OR n.description ILIKE $1 OR n.location ILIKE $1 LIMIT 20)
			UNION ALL
			(SELECT 'address plan', host(a.address), concat_ws(' ', NULLIF(a.hostname, ''), NULLIF(a.description, ''), NULLIF(a.owner, ''), NULLIF(a.mac, '')), '', '/ipam/subnets/' || a.subnet_id::text
			 FROM ipam_addresses a WHERE host(a.address) ILIKE $1 OR a.hostname ILIKE $1 OR a.description ILIKE $1 OR a.owner ILIKE $1 OR a.mac ILIKE $1 OR a.dns_name ILIKE $1 OR a.custom::text ILIKE $1 LIMIT 30)
			UNION ALL
			(SELECT 'client', c.name, concat_ws(' ', NULLIF(c.contact, ''), NULLIF(c.email, ''), NULLIF(c.phone, '')), '', '/ipam/clients/' || c.id::text
			 FROM ipam_clients c WHERE c.name ILIKE $1 OR c.contact ILIKE $1 OR c.email ILIKE $1 OR c.phone ILIKE $1 OR c.notes ILIKE $1 OR c.custom::text ILIKE $1 LIMIT 20)
			UNION ALL
			(SELECT 'vlan', v.number::text, v.name, '', '/ipam/vlans/' || v.id::text
			 FROM ipam_vlans v WHERE v.number::text = $2 OR v.name ILIKE $1 OR v.description ILIKE $1 LIMIT 20)`, pattern, strings.TrimSpace(query))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r SearchResult
			if err := rows.Scan(&r.Type, &r.Title, &r.Detail, &r.DeviceID, &r.Link); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// TopologyNode is a device on the network map, or a neighbour NOCOne doesn't monitor.
type TopologyNode struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Status   string `json:"status"`
	External bool   `json:"external"`
	// Count is set on a node that stands for many unmonitored neighbours seen on one port, such
	// as the customer routers on an access VLAN, which would otherwise bury the network itself.
	Count int `json:"count,omitempty"`
}

// TopologyLink is a connection seen by a discovery protocol.
type TopologyLink struct {
	Source     string  `json:"source"`
	Target     string  `json:"target"`
	SourcePort string  `json:"source_port"`
	TargetPort string  `json:"target_port"`
	UsePercent float64 `json:"use_percent"`
	Bps        float64 `json:"bps"`
}

// Topology is the whole network map.
type Topology struct {
	Nodes []TopologyNode `json:"nodes"`
	Links []TopologyLink `json:"links"`
}

// sharedSegment is how many unmonitored neighbours one port may show before they are drawn as one.
const sharedSegment = 2

// GetTopology builds the map from LLDP and CDP neighbours. Each link's load comes from the
// local port it was seen on, so the map doubles as a live traffic view.
func (s *Store) GetTopology(ctx context.Context, tenantID string) (Topology, error) {
	topo := Topology{Nodes: []TopologyNode{}, Links: []TopologyLink{}}
	byName := map[string]string{}
	type portLoad struct{ percent, bps float64 }
	loads := map[string]portLoad{}
	type neighbour struct{ device, name, localPort, remotePort, address string }
	var neighbours []neighbour
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, COALESCE(NULLIF(display_name, ''), NULLIF(sys_name, ''), host), sys_name, display_name, host, status FROM devices`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var n TopologyNode
			var sysName, display, host string
			if err := rows.Scan(&n.ID, &n.Label, &sysName, &display, &host, &n.Status); err != nil {
				rows.Close()
				return err
			}
			topo.Nodes = append(topo.Nodes, n)
			for _, key := range []string{sysName, display, host, shortName(sysName)} {
				if key != "" {
					byName[strings.ToLower(key)] = n.ID
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT device_id::text, name, CASE WHEN speed_bps > 0 THEN greatest(in_bps, out_bps) / speed_bps * 100 ELSE 0 END, greatest(in_bps, out_bps) FROM ports`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var device, name string
			var load portLoad
			if err := rows.Scan(&device, &name, &load.percent, &load.bps); err != nil {
				rows.Close()
				return err
			}
			loads[device+"|"+name] = load
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT device_id::text, COALESCE(NULLIF(attrs->>'remote_name', ''), name), COALESCE(attrs->>'local_port', ''),
				COALESCE(attrs->>'remote_port', ''), COALESCE(attrs->>'remote_address', '')
			FROM entities WHERE kind = 'neighbour'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n neighbour
			if err := rows.Scan(&n.device, &n.name, &n.localPort, &n.remotePort, &n.address); err != nil {
				return err
			}
			neighbours = append(neighbours, n)
		}
		return rows.Err()
	})
	if err != nil {
		return topo, err
	}
	seen := map[string]bool{}
	external := map[string]bool{}
	resolve := func(n neighbour) string {
		target := byName[strings.ToLower(n.name)]
		if target == "" {
			target = byName[strings.ToLower(shortName(n.name))]
		}
		if target == "" && n.address != "" {
			target = byName[strings.ToLower(n.address)]
		}
		return target
	}
	// A port with one neighbour is a link. A port with several unmonitored ones is a shared
	// segment, and is drawn once.
	shared := map[string]int{}
	for _, n := range neighbours {
		if resolve(n) == "" {
			shared[n.device+"|"+n.localPort]++
		}
	}
	groups := map[string]bool{}
	for _, n := range neighbours {
		target := resolve(n)
		if count := shared[n.device+"|"+n.localPort]; target == "" && count > sharedSegment {
			target = "group:" + n.device + "|" + n.localPort
			if !groups[target] {
				groups[target] = true
				topo.Nodes = append(topo.Nodes, TopologyNode{ID: target, Label: n.localPort, Status: "unknown", External: true, Count: count})
			}
		}
		if target == "" {
			target = "external:" + strings.ToLower(n.name)
			if !external[target] {
				external[target] = true
				topo.Nodes = append(topo.Nodes, TopologyNode{ID: target, Label: n.name, Status: "unknown", External: true})
			}
		}
		if target == n.device {
			continue
		}
		a, b := n.device, target
		if b < a {
			a, b = b, a
		}
		key := a + "|" + b
		// Both ends usually report the same link, so keep it once.
		if seen[key] {
			continue
		}
		seen[key] = true
		load := loads[n.device+"|"+n.localPort]
		topo.Links = append(topo.Links, TopologyLink{Source: n.device, Target: target, SourcePort: n.localPort, TargetPort: n.remotePort, UsePercent: load.percent, Bps: load.bps})
	}
	return topo, nil
}

func shortName(name string) string {
	if i := strings.IndexByte(name, '.'); i > 0 {
		return name[:i]
	}
	return name
}

// NeighbourAddresses lists addresses of neighbours not yet monitored, for neighbour-driven discovery.
func (s *Store) NeighbourAddresses(ctx context.Context, tenantID string) ([]string, error) {
	out := []string{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT DISTINCT attrs->>'remote_address' FROM entities e
			WHERE e.kind = 'neighbour' AND COALESCE(attrs->>'remote_address', '') <> ''
			  AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.host = e.attrs->>'remote_address')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var address string
			if err := rows.Scan(&address); err != nil {
				return err
			}
			out = append(out, address)
		}
		return rows.Err()
	})
	return out, err
}

// IsPhysicalPort says whether a port is real hardware, going by its name as well as its type, because
// devices often report routed VLAN interfaces and sub-interfaces as Ethernet.
func IsPhysicalPort(name string, ifType int) bool {
	if vlanInterfaceName.MatchString(name) || subInterfaceName.MatchString(name) {
		return false
	}
	return IsPhysicalType(ifType)
}

var (
	vlanInterfaceName = regexp.MustCompile(`(?i)` + vlanInterfacePattern)
	subInterfaceName  = regexp.MustCompile(`\.[0-9]+$`)
)

// IsPhysicalType says whether an interface type is real hardware rather than something virtual.
func IsPhysicalType(ifType int) bool {
	for _, t := range physicalIfTypes {
		if int(t) == ifType {
			return true
		}
	}
	return false
}

// PortRoles says what a port is for, from how its description starts, such as "UPLINK: Telia 10G".
// The colon is what makes it deliberate: a description like "Existing VLAN" must not count.
var PortRoles = map[string]string{"uplink": `^\s*uplink\s*:`, "exchange": `^\s*ex\s*:`}

// RoleTraffic is the traffic through every port with one role, now.
type RoleTraffic struct {
	Ports  int     `json:"ports"`
	Down   int     `json:"down"`
	InBps  float64 `json:"in_bps"`
	OutBps float64 `json:"out_bps"`
}

// RolePorts returns the IDs of a role's ports, on devices that are answering. If both a port and its
// sub-interface are described, only the port counts, because the same traffic passes through both.
func (s *Store) RolePorts(ctx context.Context, tenantID, role string) ([]string, RoleTraffic, error) {
	ids := []string{}
	var total RoleTraffic
	pattern, known := PortRoles[role]
	if !known {
		return ids, total, fmt.Errorf("unknown port role %q", role)
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.id::text, p.in_bps, p.out_bps, p.admin_up AND NOT p.oper_up
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND NOT p.ignored AND p.alias ~* $1
			  AND NOT EXISTS (SELECT 1 FROM ports o WHERE o.device_id = p.device_id AND o.id <> p.id AND o.alias ~* $1 AND p.name LIKE replace(replace(o.name, '\', '\\'), '%', '\%') || '.%')`, pattern)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var in, out float64
			var down bool
			if err := rows.Scan(&id, &in, &out, &down); err != nil {
				return err
			}
			ids = append(ids, id)
			total.Ports++
			total.InBps += in
			total.OutBps += out
			if down {
				total.Down++
			}
		}
		return rows.Err()
	})
	return ids, total, err
}

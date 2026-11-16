package device

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"sort"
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
// It returns each kept measure's id by its key, so that the values can be kept as history.
func (s *Store) StoreAgentReport(ctx context.Context, tenantID, deviceID string, items []AgentItem) (map[string]string, error) {
	ids := map[string]string{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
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
			var id string
			err = tx.QueryRow(ctx, `
				INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, attrs, state, state_text)
				VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8::jsonb, '{}'), $9, $10)
				ON CONFLICT (device_id, kind, key) DO UPDATE SET name = $5, value = $6, unit = $7, attrs = COALESCE($8::jsonb, '{}'), state = $9, state_text = $10, last_seen = now()
				RETURNING id::text`,
				tenantID, deviceID, item.Kind, key, item.Name, item.Value, item.Unit, attrs, item.State, item.StateText).Scan(&id)
			if err != nil {
				return err
			}
			if item.Value != nil {
				ids[item.Key] = id
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND key LIKE 'agent:%' AND NOT (key = ANY($2))`, deviceID, keys)
		return err
	})
	return ids, err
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
	// Type is what was found, in words: "device", "port", "seen host" and so on.
	Type     string `json:"type"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	DeviceID string `json:"device_id"`
	// Link is where it opens, when that is not the device's own page.
	Link string `json:"link"`
}

var (
	allDigits = regexp.MustCompile(`^[0-9]+$`)
	macish    = regexp.MustCompile(`^[0-9a-f]{4,12}$`)
)

// searchTerms turns what someone typed into the forms the query compares with.
type searchTerms struct {
	contains string // LIKE pattern for anywhere in the text
	exact    string // the text itself, lower case
	starts   string // LIKE pattern for the beginning
	ends     string // LIKE pattern for the end, as in a sub-interface's ".712"
	// whole matches a number only as a whole number, so 712 doesn't find 17123 or port 7120.
	whole   string
	numeric bool
	raw     string
	// mac is the text as bare hexadecimal when it could be part of a MAC address, however it was
	// punctuated: 00:1a:2b, 001a.2b3c and 00-1A-2B all look for the same thing.
	mac string
}

func newSearchTerms(query string) (searchTerms, bool) {
	query = strings.TrimSpace(query)
	if query == "" {
		return searchTerms{}, false
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	t := searchTerms{contains: "%" + escaped + "%", exact: strings.ToLower(query), starts: escaped + "%", ends: "%" + escaped, raw: query, whole: "^$"}
	if allDigits.MatchString(query) {
		t.numeric = true
		t.whole = `(^|[^0-9])` + query + `([^0-9]|$)`
	}
	bare := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(query))
	if macish.MatchString(bare) && (len(bare) >= 6 || bare != strings.ToLower(query)) {
		t.mac = "%" + bare + "%"
	}
	return t, true
}

// Parameters of the search query: $1 contains, $2 exact, $3 whole number, $4 numeric, $5 starts,
// $6 the text as typed, $7 bare MAC, $8 ends.
//
// hit is the condition for a column matching, and rank orders matches: the text itself first,
// then text that starts or ends with it, then text that only contains it.
func hit(column string) string {
	return "(CASE WHEN $4 THEN " + column + " ~ $3 ELSE " + column + " ILIKE $1 END)"
}

func rank(column string) string {
	return "(CASE WHEN lower(" + column + ") = $2 THEN 0 WHEN " + column + " ILIKE $5 OR " + column + " ILIKE $8 THEN 1 ELSE 2 END)"
}

func macHit(column string) string {
	return "($7 <> '' AND translate(lower(" + column + "), ':-. ', '') LIKE $7)"
}

// Search looks across devices, ports, what devices report about the network, and the address
// plan. It compares with the fields people know things by, such as names, descriptions, addresses
// and serial numbers, and never with a record's internals, which would match by accident.
func (s *Store) Search(ctx context.Context, tenantID, query string) ([]SearchResult, error) {
	out := []SearchResult{}
	t, ok := newSearchTerms(query)
	if !ok {
		return out, nil
	}
	const device = `COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)`
	attr := func(key string) string { return "COALESCE(e.attrs->>'" + key + "', '')" }
	// One part per kind of thing. Each returns: order of its group, type, title, detail, device,
	// link and rank, and keeps only its best few so one kind can't crowd out the rest.
	part := func(group int, kind, title, detail, deviceID, link, from, where, rankBy string, limit int) string {
		return fmt.Sprintf(`(SELECT %d AS grp, '%s' AS type, %s AS title, %s AS detail, %s AS device_id, %s AS link, %s AS rnk FROM %s WHERE %s ORDER BY rnk, title LIMIT %d)`,
			group, kind, title, detail, deviceID, link, rankBy, from, where, limit)
	}
	entity := func(group int, kind, kinds, title, detail, tab, where, rankBy string, limit int) string {
		link := `''`
		if tab != "" {
			link = `'/devices/' || d.id::text || '?tab=` + tab + `'`
		}
		return part(group, kind, title, detail, "d.id::text", link, "entities e JOIN devices d ON d.id = e.device_id", "e.kind IN ("+kinds+") AND ("+where+")", rankBy, limit)
	}
	// A sub-interface p, such as ae10.712, with the VLAN v it is in: the VLAN is carried by p's
	// parent port, and has p's number as its own or in its name ("BD712+780").
	const inVLAN = `ports p JOIN devices d ON d.id = p.device_id
		JOIN ports parent ON parent.device_id = p.device_id AND p.name ~ '\.[0-9]+$' AND parent.name = regexp_replace(p.name, '\.[0-9]+$', '')
		JOIN entities v ON v.device_id = p.device_id AND v.kind = 'vlan' AND v.attrs->>'vlan' ~ '^[0-9]{1,5}$'
			AND parent.vlans @> jsonb_build_array(jsonb_build_object('id', (v.attrs->>'vlan')::int))
			AND (v.attrs->>'vlan' = substring(p.name from '\.([0-9]+)$') OR v.name ~ ('(^|[^0-9])' || substring(p.name from '\.([0-9]+)$') || '([^0-9]|$)'))`
	parts := []string{
		part(0, "device", device, "concat_ws(' · ', d.host, NULLIF(d.sys_location, ''), NULLIF(left(d.sys_descr, 80), ''))", "d.id::text", "''", "devices d",
			hit("d.display_name")+" OR "+hit("d.sys_name")+" OR "+hit("d.host")+" OR "+hit("d.sys_descr")+" OR "+hit("d.sys_location"),
			"LEAST("+rank("d.display_name")+", "+rank("d.sys_name")+", "+rank("d.host")+")", 12),
		part(1, "port", "p.name", "concat_ws(' · ', "+device+", NULLIF(p.alias, ''))", "d.id::text", "'/devices/' || d.id::text || '/ports/' || p.id::text",
			"ports p JOIN devices d ON d.id = p.device_id",
			hit("p.name")+" OR "+hit("p.alias")+" OR "+macHit("p.mac"),
			"LEAST("+rank("p.name")+", "+rank("p.alias")+")", 25),
		entity(2, "vlan", "'vlan'", "e.name", device, "vlans",
			hit("e.name")+" OR "+attr("vlan")+" = $6", "(CASE WHEN "+attr("vlan")+" = $6 THEN 0 ELSE "+rank("e.name")+" END)", 15),
		entity(3, "address", "'ip_address'", attr("address"), "concat_ws(' · ', "+device+", NULLIF("+attr("port")+", ''))", "ports",
			attr("address")+" <> '' AND "+hit(attr("address")), rank(attr("address")), 15),
		// Hosts the network has seen: an address or MAC in a device's ARP or forwarding table.
		// They open in Find a host, which says which switch port it is behind.
		// One line for each address, however many devices have seen it.
		`(SELECT * FROM (SELECT DISTINCT ON (title) 4 AS grp, 'seen host' AS type, COALESCE(NULLIF(` + attr("address") + `, ''), ` + attr("mac") + `) AS title,
			CASE WHEN ` + attr("address") + ` <> '' THEN ` + attr("mac") + ` ELSE '' END AS detail, d.id::text AS device_id,
			'/locate?q=' || COALESCE(NULLIF(` + attr("address") + `, ''), ` + attr("mac") + `) AS link, ` + rank(attr("address")) + ` AS rnk
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE e.kind IN ('arp', 'fdb') AND ((` + attr("address") + ` <> '' AND ` + hit(attr("address")) + `) OR ` + macHit(attr("mac")) + `)
			ORDER BY title, rnk) seen ORDER BY rnk, title LIMIT 15)`,
		entity(5, "neighbour", "'neighbour'", "COALESCE(NULLIF("+attr("remote_name")+", ''), e.name)", "concat_ws(' · ', "+device+", NULLIF("+attr("local_port")+", ''), NULLIF("+attr("remote_port")+", ''))", "network",
			hit("e.name")+" OR "+hit(attr("remote_name"))+" OR "+macHit(attr("remote_chassis")), "LEAST("+rank("e.name")+", "+rank(attr("remote_name"))+")", 10),
		entity(6, "routing peer", "'bgp_peer', 'ospf_neighbour', 'eigrp_peer'", "e.name", "concat_ws(' · ', "+device+", NULLIF('AS ' || "+attr("remote_as")+", 'AS '))", "network",
			hit("e.name")+" OR ("+attr("remote_as")+" <> '' AND "+attr("remote_as")+" = $6)", "(CASE WHEN "+attr("remote_as")+" = $6 THEN 0 ELSE "+rank("e.name")+" END)", 10),
		entity(7, "hardware", "'inventory'", "e.name", "concat_ws(' · ', "+device+", NULLIF("+attr("model")+", ''), NULLIF('serial ' || "+attr("serial")+", 'serial '))", "inventory",
			hit("e.name")+" OR "+hit(attr("serial"))+" OR "+hit(attr("model")), "LEAST("+rank("e.name")+", "+rank(attr("serial"))+", "+rank(attr("model"))+")", 10),
		entity(8, "sensor", "'sensor', 'status', 'power'", "e.name", device, "health", hit("e.name"), rank("e.name"), 10),
		entity(9, "service", "'service'", "e.name", device, "apps", hit("e.name"), rank("e.name"), 10),
		// A VLAN or bridge domain often has no description a device reports, but the interface
		// that carries it does. So a description found on a sub-interface also finds the VLAN it
		// is in, and the other sub-interfaces of that VLAN, which is what someone searching for a
		// customer's name wants to see together.
		part(2, "vlan", "v.name", "concat_ws(' · ', "+device+", 'carried by ' || p.name || ': ' || p.alias)", "d.id::text", `'/devices/' || d.id::text || '?tab=vlans'`,
			inVLAN, hit("p.alias")+" AND NOT ("+hit("v.name")+")", rank("p.alias"), 10),
		part(1, "port", "q.name", "concat_ws(' · ', "+device+", NULLIF(q.alias, ''), 'in ' || v.name || ' with ' || p.name || ' (' || p.alias || ')')", "d.id::text", "'/devices/' || d.id::text || '/ports/' || q.id::text",
			inVLAN+` JOIN ports q ON q.device_id = p.device_id AND q.id <> p.id AND q.name ~ '\.[0-9]+$' AND substring(q.name from '\.([0-9]+)$') = substring(p.name from '\.([0-9]+)$')
				JOIN ports qparent ON qparent.device_id = q.device_id AND qparent.name = regexp_replace(q.name, '\.[0-9]+$', '') AND qparent.vlans @> jsonb_build_array(jsonb_build_object('id', (v.attrs->>'vlan')::int))`,
			hit("p.alias")+" AND NOT ("+hit("q.name")+" OR "+hit("q.alias")+")", "3", 10),
		part(10, "subnet", "n.cidr::text", "n.description", "''", "'/ipam/subnets/' || n.id::text", "ipam_subnets n",
			hit("n.cidr::text")+" OR "+hit("n.description")+" OR "+hit("n.location"), rank("n.cidr::text"), 12),
		part(11, "address plan", "host(a.address)", "concat_ws(' · ', NULLIF(a.hostname, ''), NULLIF(a.description, ''), NULLIF(a.owner, ''), NULLIF(a.mac, ''))", "''", "'/ipam/subnets/' || a.subnet_id::text", "ipam_addresses a",
			hit("host(a.address)")+" OR "+hit("a.hostname")+" OR "+hit("a.description")+" OR "+hit("a.owner")+" OR "+macHit("a.mac")+" OR "+hit("a.dns_name")+" OR "+hit("a.custom::text"),
			"LEAST("+rank("host(a.address)")+", "+rank("a.hostname")+")", 15),
		part(12, "client", "c.name", "concat_ws(' · ', NULLIF(c.contact, ''), NULLIF(c.email, ''), NULLIF(c.phone, ''))", "''", "'/ipam/clients/' || c.id::text", "ipam_clients c",
			hit("c.name")+" OR "+hit("c.contact")+" OR "+hit("c.email")+" OR "+hit("c.phone")+" OR "+hit("c.notes")+" OR "+hit("c.custom::text"), rank("c.name"), 12),
		part(13, "planned vlan", "'VLAN ' || v.number::text", "v.name", "''", "'/ipam/vlans/' || v.id::text", "ipam_vlans v",
			"v.number::text = $6 OR "+hit("v.name")+" OR "+hit("v.description"), "(CASE WHEN v.number::text = $6 THEN 0 ELSE "+rank("v.name")+" END)", 12),
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT type, title, COALESCE(detail, ''), device_id, link FROM (`+strings.Join(parts, " UNION ALL ")+`) found ORDER BY grp, rnk, title`,
			t.contains, t.exact, t.whole, t.numeric, t.starts, t.raw, t.mac, t.ends)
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
	// Found says how the link is known: "neighbour" from LLDP or CDP, "link" from a point-to-point
	// subnet both devices have an address in, "network" from a larger subnet they share.
	Found string `json:"found"`
	// Via is the subnet, for links worked out from addresses.
	Via string `json:"via,omitempty"`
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
	var owned []ownedAddress
	var heard []heardAddress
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
		for rows.Next() {
			var n neighbour
			if err := rows.Scan(&n.device, &n.name, &n.localPort, &n.remotePort, &n.address); err != nil {
				rows.Close()
				return err
			}
			neighbours = append(neighbours, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT device_id::text, kind, COALESCE(attrs->>'address', ''), COALESCE(attrs->>'port', ''), COALESCE(attrs->>'netmask', '')
			FROM entities WHERE kind IN ('ip_address', 'arp') AND attrs ? 'address' ORDER BY device_id, name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var device, kind, address, port, mask string
			if err := rows.Scan(&device, &kind, &address, &port, &mask); err != nil {
				return err
			}
			addr, err := netip.ParseAddr(address)
			if err != nil || !addr.Is4() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
				continue
			}
			if kind == "arp" {
				heard = append(heard, heardAddress{device: device, port: port, addr: addr})
				continue
			}
			bits := maskBits(mask)
			if bits < 16 || bits > 31 {
				// A host address is no link, and a subnet this wide is a vendor's internal one.
				continue
			}
			owned = append(owned, ownedAddress{device: device, port: port, prefix: netip.PrefixFrom(addr, bits).Masked(), addr: addr})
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
		topo.Links = append(topo.Links, TopologyLink{Source: n.device, Target: target, SourcePort: n.localPort, TargetPort: n.remotePort, UsePercent: load.percent, Bps: load.bps, Found: "neighbour"})
	}

	// Many devices don't run LLDP or CDP, but two that answer each other on the same subnet are
	// connected all the same. Their addresses and ARP tables say so.
	linked := map[string]bool{}
	for _, l := range topo.Links {
		linked[l.Source], linked[l.Target] = true, true
	}
	add := func(c addressLink, found string) {
		a, b := c.from, c.to
		if b < a {
			a, b = b, a
		}
		if key := a + "|" + b; !seen[key] {
			seen[key] = true
			load := loads[c.from+"|"+c.fromPort]
			if load.bps == 0 {
				load = loads[c.to+"|"+c.toPort]
			}
			topo.Links = append(topo.Links, TopologyLink{Source: c.from, Target: c.to, SourcePort: c.fromPort, TargetPort: c.toPort, UsePercent: load.percent, Bps: load.bps, Found: found, Via: c.prefix.String()})
			linked[c.from], linked[c.to] = true, true
		}
	}
	direct, sharedNets := addressLinks(owned, heard)
	for _, c := range direct {
		add(c, "link")
	}
	// A device still standing alone is tied to what it reaches on a network it shares, a few at most.
	extra := map[string]int{}
	for _, c := range sharedNets {
		for _, alone := range []string{c.from, c.to} {
			if (!linked[alone] || extra[alone] > 0) && extra[alone] < 3 && !seen[pairKey(c.from, c.to)] {
				add(c, "network")
				extra[alone]++
			}
		}
	}
	return topo, nil
}

type ownedAddress struct {
	device, port string
	prefix       netip.Prefix
	addr         netip.Addr
}

type heardAddress struct {
	device, port string
	addr         netip.Addr
}

type addressLink struct {
	from, fromPort, to, toPort string
	prefix                     netip.Prefix
}

func pairKey(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return a + "|" + b
}

func maskBits(mask string) int {
	addr, err := netip.ParseAddr(mask)
	if err != nil || !addr.Is4() {
		return -1
	}
	raw := addr.As4()
	ones, _ := net.IPMask(raw[:]).Size()
	return ones
}

// logicalPort matches interfaces that carry a link without being the cable itself.
var logicalPort = regexp.MustCompile(`(?i)^(irb|vlan|bd|bdi|bvi|br|bridge|lo|ae|po|port-channel)[-_./ ]?\d`)

// addressLinks pairs devices where one holds an address the other has heard on a subnet of its
// own. Point-to-point subnets are certain links; larger ones are networks the two share.
func addressLinks(owned []ownedAddress, heard []heardAddress) (direct, shared []addressLink) {
	owner := map[netip.Addr]ownedAddress{}
	for _, o := range owned {
		if _, taken := owner[o.addr]; !taken {
			owner[o.addr] = o
		}
	}
	local := map[string][]ownedAddress{}
	for _, o := range owned {
		local[o.device+"|"+o.port] = append(local[o.device+"|"+o.port], o)
	}
	for _, h := range heard {
		far, ok := owner[h.addr]
		if !ok || far.device == h.device {
			continue
		}
		for _, near := range local[h.device+"|"+h.port] {
			if !near.prefix.Contains(h.addr) || near.prefix != far.prefix {
				continue
			}
			link := addressLink{from: h.device, fromPort: h.port, to: far.device, toPort: far.port, prefix: near.prefix}
			if near.prefix.Bits() >= 30 {
				direct = append(direct, link)
			} else {
				shared = append(shared, link)
			}
		}
	}
	// Where two devices share several links, the one on a real port is shown: its load is the cable's.
	rank := func(l addressLink) int {
		if logicalPort.MatchString(l.fromPort) {
			return 1
		}
		return 0
	}
	sort.SliceStable(direct, func(i, j int) bool { return rank(direct[i]) < rank(direct[j]) })
	// Smaller shared networks first: a /28 says more about who talks to whom than a /16.
	sort.SliceStable(shared, func(i, j int) bool { return shared[i].prefix.Bits() > shared[j].prefix.Bits() })
	return direct, shared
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

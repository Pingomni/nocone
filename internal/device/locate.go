package device

import (
	"context"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// Sighting is a MAC address in one switch's MAC address table.
type Sighting struct {
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Port       string    `json:"port"`
	PortID     string    `json:"port_id"`
	PortAlias  string    `json:"port_alias"`
	PortUp     *bool     `json:"port_up"`
	SpeedBps   float64   `json:"speed_bps"`
	VLAN       string    `json:"vlan"`
	MACsOnPort int       `json:"macs_on_port"`
	Neighbour  string    `json:"neighbour"`
	LastSeen   time.Time `json:"last_seen"`
	// Edge is true for a port that leads to the host itself, not to another switch.
	Edge bool `json:"edge"`
}

// ARPSighting is a router or server that resolved an address to a MAC address.
type ARPSighting struct {
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Address    string    `json:"address"`
	Interface  string    `json:"interface"`
	Type       string    `json:"type"`
	LastSeen   time.Time `json:"last_seen"`
}

// Location is where one MAC address is on the network.
type Location struct {
	MAC       string        `json:"mac"`
	Addresses []string      `json:"addresses"`
	Names     []string      `json:"names"`
	Sightings []Sighting    `json:"sightings"`
	ARP       []ARPSighting `json:"arp"`
	// Best is the switch port the host is most likely plugged into, or nil.
	Best *Sighting `json:"best"`
}

// LocateResult answers "where is this plugged in?".
type LocateResult struct {
	Query     string     `json:"query"`
	Kind      string     `json:"kind"` // mac, ip or name
	Locations []Location `json:"locations"`
}

// edgeMACs is how many MAC addresses a port can carry and still be a host's own port: a phone
// with a computer behind it, or a few virtual machines.
const edgeMACs = 8

var macHex = regexp.MustCompile(`^[0-9a-f]{12}$`)

// NormalMAC turns aa-bb-cc-dd-ee-ff, aabb.ccdd.eeff or AABBCCDDEEFF into aa:bb:cc:dd:ee:ff.
func NormalMAC(text string) (string, bool) {
	hex := strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(text)))
	if !macHex.MatchString(hex) {
		return "", false
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = hex[i*2 : i*2+2]
	}
	return strings.Join(parts, ":"), true
}

// Locate finds the switch port a host is plugged into, from a MAC address, an IP address or a name.
// ARP tables give the MAC address for an IP, and MAC address tables give the ports it is seen on.
// The port that leads to the host is the one with no other switch behind it, and the fewest
// addresses learned on it.
func (s *Store) Locate(ctx context.Context, tenantID, query string) (LocateResult, error) {
	query = strings.TrimSpace(query)
	result := LocateResult{Query: query, Locations: []Location{}}
	if query == "" {
		return result, nil
	}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		macs := map[string]*Location{}
		var order []string
		add := func(mac string) *Location {
			if macs[mac] == nil {
				macs[mac] = &Location{MAC: mac, Addresses: []string{}, Names: []string{}, Sightings: []Sighting{}, ARP: []ARPSighting{}}
				order = append(order, mac)
			}
			return macs[mac]
		}
		var addresses []string
		if mac, ok := NormalMAC(query); ok {
			result.Kind = "mac"
			add(mac)
		} else if addr, err := netip.ParseAddr(query); err == nil {
			result.Kind = "ip"
			addresses = []string{addr.Unmap().String()}
		} else {
			result.Kind = "name"
			rows, err := tx.Query(ctx, `SELECT DISTINCT host(address) FROM ipam_addresses WHERE hostname ILIKE $1 OR dns_name ILIKE $1 OR description ILIKE $1 LIMIT 10`, likePattern(query))
			if err != nil {
				return err
			}
			if addresses, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
				return err
			}
		}
		// IP addresses to MAC addresses, from ARP tables and the address plan.
		if len(addresses) > 0 {
			rows, err := tx.Query(ctx, `
				SELECT lower(e.attrs->>'mac') FROM entities e WHERE e.kind = 'arp' AND e.attrs->>'address' = ANY($1) AND COALESCE(e.attrs->>'mac', '') <> '' AND COALESCE(e.attrs->>'type', '') <> 'invalid'
				UNION
				SELECT lower(a.mac) FROM ipam_addresses a WHERE host(a.address) = ANY($1) AND a.mac <> ''`, addresses)
			if err != nil {
				return err
			}
			found, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, raw := range found {
				if mac, ok := NormalMAC(raw); ok {
					add(mac)
				}
			}
		}
		if len(order) > 10 {
			order = order[:10]
		}
		for _, mac := range order {
			loc := macs[mac]
			if err := s.fillLocation(ctx, tx, loc); err != nil {
				return err
			}
			result.Locations = append(result.Locations, *loc)
		}
		return nil
	})
	return result, err
}

func (s *Store) fillLocation(ctx context.Context, tx pgx.Tx, loc *Location) error {
	// MAC address tables. The count of addresses on the port, and whether LLDP hears another device on
	// it, tell a host's own port from a link to another switch.
	rows, err := tx.Query(ctx, `
		SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), e.attrs->>'port', COALESCE(p.id::text, ''), COALESCE(p.alias, ''), p.oper_up, COALESCE(p.speed_bps, 0),
		       COALESCE(e.attrs->>'vlan', ''), e.last_seen,
		       (SELECT count(*) FROM entities o WHERE o.device_id = e.device_id AND o.kind = 'fdb' AND o.attrs->>'port' = e.attrs->>'port')::int,
		       COALESCE((SELECT string_agg(DISTINCT n.name, ', ') FROM entities n WHERE n.device_id = e.device_id AND n.kind = 'neighbour' AND n.attrs->>'local_port' = e.attrs->>'port'), '')
		FROM entities e JOIN devices d ON d.id = e.device_id
		LEFT JOIN ports p ON p.device_id = e.device_id AND p.name = e.attrs->>'port'
		WHERE e.kind = 'fdb' AND lower(e.attrs->>'mac') = $1 AND COALESCE(e.attrs->>'port', '') <> '' AND COALESCE(e.attrs->>'status', 'learned') NOT IN ('self', 'mgmt', 'invalid')
		ORDER BY e.last_seen DESC`, loc.MAC)
	if err != nil {
		return err
	}
	if loc.Sightings, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Sighting, error) {
		var x Sighting
		err := r.Scan(&x.DeviceID, &x.DeviceName, &x.Port, &x.PortID, &x.PortAlias, &x.PortUp, &x.SpeedBps, &x.VLAN, &x.LastSeen, &x.MACsOnPort, &x.Neighbour)
		x.Edge = x.Neighbour == "" && x.MACsOnPort <= edgeMACs
		return x, err
	}); err != nil {
		return err
	}
	if loc.Sightings == nil {
		loc.Sightings = []Sighting{}
	}
	sort.SliceStable(loc.Sightings, func(i, j int) bool { return better(loc.Sightings[i], loc.Sightings[j]) })
	if len(loc.Sightings) > 0 && loc.Sightings[0].Neighbour == "" {
		best := loc.Sightings[0]
		loc.Best = &best
	}

	rows, err = tx.Query(ctx, `
		SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), COALESCE(e.attrs->>'address', ''), COALESCE(e.attrs->>'port', ''), COALESCE(e.attrs->>'type', ''), e.last_seen
		FROM entities e JOIN devices d ON d.id = e.device_id
		WHERE e.kind = 'arp' AND lower(e.attrs->>'mac') = $1 ORDER BY e.last_seen DESC LIMIT 20`, loc.MAC)
	if err != nil {
		return err
	}
	if loc.ARP, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ARPSighting, error) {
		var a ARPSighting
		return a, r.Scan(&a.DeviceID, &a.DeviceName, &a.Address, &a.Interface, &a.Type, &a.LastSeen)
	}); err != nil {
		return err
	}
	if loc.ARP == nil {
		loc.ARP = []ARPSighting{}
	}
	seen := map[string]bool{}
	for _, a := range loc.ARP {
		if a.Address != "" && !seen[a.Address] {
			seen[a.Address] = true
			loc.Addresses = append(loc.Addresses, a.Address)
		}
	}
	rows, err = tx.Query(ctx, `
		SELECT host(address), COALESCE(NULLIF(hostname, ''), NULLIF(dns_name, ''), '') FROM ipam_addresses WHERE lower(mac) = $1 OR host(address) = ANY($2)`, loc.MAC, loc.Addresses)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var addr, name string
		if err := rows.Scan(&addr, &name); err != nil {
			return err
		}
		if !seen[addr] {
			seen[addr] = true
			loc.Addresses = append(loc.Addresses, addr)
		}
		if name != "" && !seen["name:"+name] {
			seen["name:"+name] = true
			loc.Names = append(loc.Names, name)
		}
	}
	return rows.Err()
}

// better orders sightings with the host's own port first: no switch behind it, then the fewest
// addresses, then the most recently seen.
func better(a, b Sighting) bool {
	if (a.Neighbour == "") != (b.Neighbour == "") {
		return a.Neighbour == ""
	}
	if a.MACsOnPort != b.MACsOnPort {
		return a.MACsOnPort < b.MACsOnPort
	}
	return a.LastSeen.After(b.LastSeen)
}

// PortsOfMACs finds the switch port each MAC address is most likely plugged into, for many at once.
// A MAC address seen only behind links to other switches has no answer.
func PortsOfMACs(ctx context.Context, tx pgx.Tx, macs []string) (map[string]Sighting, error) {
	out := map[string]Sighting{}
	if len(macs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `
		WITH hits AS (
			SELECT e.device_id, lower(e.attrs->>'mac') AS mac, e.attrs->>'port' AS port, COALESCE(e.attrs->>'vlan', '') AS vlan, e.last_seen
			FROM entities e WHERE e.kind = 'fdb' AND lower(e.attrs->>'mac') = ANY($1) AND COALESCE(e.attrs->>'port', '') <> ''
			  AND COALESCE(e.attrs->>'status', 'learned') NOT IN ('self', 'mgmt', 'invalid'))
		SELECT h.mac, d.id::text, `+deviceNameSQL+`, h.port, COALESCE(p.id::text, ''), COALESCE(p.alias, ''), p.oper_up, COALESCE(p.speed_bps, 0), h.vlan, h.last_seen,
		       (SELECT count(*) FROM entities o WHERE o.device_id = h.device_id AND o.kind = 'fdb' AND o.attrs->>'port' = h.port)::int,
		       COALESCE((SELECT string_agg(DISTINCT n.name, ', ') FROM entities n WHERE n.device_id = h.device_id AND n.kind = 'neighbour' AND n.attrs->>'local_port' = h.port), '')
		FROM hits h JOIN devices d ON d.id = h.device_id
		LEFT JOIN ports p ON p.device_id = h.device_id AND p.name = h.port`, macs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mac string
		var x Sighting
		if err := rows.Scan(&mac, &x.DeviceID, &x.DeviceName, &x.Port, &x.PortID, &x.PortAlias, &x.PortUp, &x.SpeedBps, &x.VLAN, &x.LastSeen, &x.MACsOnPort, &x.Neighbour); err != nil {
			return nil, err
		}
		x.Edge = x.Neighbour == "" && x.MACsOnPort <= edgeMACs
		if x.Neighbour != "" {
			continue
		}
		if old, ok := out[mac]; !ok || better(x, old) {
			out[mac] = x
		}
	}
	return out, rows.Err()
}

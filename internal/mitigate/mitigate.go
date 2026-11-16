// Package mitigate blackholes addresses under DDoS attack: it announces a route for the address
// over BGP to the tenant's routers, marked with communities that make them drop the traffic
// (remotely triggered blackholing). The address goes offline, which is what the attacker wanted
// for it, but the rest of the network stays up.
//
// It never acts unless every one of these holds:
//
//   - the tenant turned it on (it is off by default);
//   - the target is one address, never a network;
//   - the address is inside the networks the tenant listed as its own;
//   - it isn't on the tenant's protected list, and isn't the address of a monitored device;
//   - fewer blackholes than the tenant's limit are active.
//
// Every blackhole ends by itself after the tenant's time limit. The database holds what should
// be blackholed; the manager makes the routers agree with it, so a restart loses nothing and a
// server that stops takes its routes with it.
package mitigate

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/bgp"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/flow"
)

// ErrNotFound means there is no such peer or blackhole in this tenant.
var ErrNotFound = errors.New("not found")

const maxPeers = 8

// Settings are a tenant's blackholing settings.
type Settings struct {
	Mode        string `json:"mode"`
	Minutes     int    `json:"minutes"`
	MaxActive   int    `json:"max_active"`
	Communities string `json:"communities"`
	NextHop     string `json:"next_hop"`
	NextHop6    string `json:"next_hop6"`
	Protected   string `json:"protected"`
}

// DefaultSettings are used until a tenant changes them: off.
func DefaultSettings() Settings {
	return Settings{Mode: "off", Minutes: 60, MaxActive: 5, Communities: "65535:666", NextHop: "192.0.2.1", NextHop6: "100::1"}
}

// Validate checks settings, with messages fit for a form.
func (s *Settings) Validate() error {
	s.Communities, s.NextHop, s.NextHop6 = strings.TrimSpace(s.Communities), strings.TrimSpace(s.NextHop), strings.TrimSpace(s.NextHop6)
	if s.Mode != "off" && s.Mode != "manual" && s.Mode != "auto" {
		return auth.FormError("Choose whether blackholing is off, decided by a person, or automatic.")
	}
	if s.Minutes < 5 || s.Minutes > 1440 {
		return auth.FormError("A blackhole must last between 5 minutes and 24 hours.")
	}
	if s.MaxActive < 1 || s.MaxActive > 100 {
		return auth.FormError("The most blackholes at once must be between 1 and 100.")
	}
	communities, err := bgp.ParseCommunities(s.Communities)
	if err != nil {
		return auth.FormError("Communities: " + err.Error() + ".")
	}
	if len(communities) == 0 {
		return auth.FormError("Enter at least one community, or routers won't know to drop the traffic.")
	}
	if hop, err := netip.ParseAddr(s.NextHop); err != nil || !hop.Is4() {
		return auth.FormError("The IPv4 next hop must be an IPv4 address, such as 192.0.2.1.")
	}
	if hop, err := netip.ParseAddr(s.NextHop6); err != nil || !hop.Is6() || hop.Is4In6() {
		return auth.FormError("The IPv6 next hop must be an IPv6 address, such as 100::1.")
	}
	if len(s.Protected) > 20000 {
		return auth.FormError("The protected list is too long.")
	}
	if _, err := flow.ParseNetworks(s.Protected); err != nil {
		return auth.FormError("Protected addresses, " + err.Error() + ".")
	}
	return nil
}

// Peer is a router blackhole routes are announced to.
type Peer struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Address     string     `json:"address"`
	Port        int        `json:"port"`
	LocalAS     int64      `json:"local_as"`
	PeerAS      int64      `json:"peer_as"`
	RouterID    string     `json:"router_id"`
	Enabled     bool       `json:"enabled"`
	Established bool       `json:"established"`
	StateDetail string     `json:"state_detail"`
	StateAt     *time.Time `json:"state_at"`
	Announced   int        `json:"announced"`
}

func (p *Peer) validate() error {
	p.Name, p.Address, p.RouterID = strings.TrimSpace(p.Name), strings.TrimSpace(p.Address), strings.TrimSpace(p.RouterID)
	if p.Name == "" || len(p.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	addr, err := netip.ParseAddr(p.Address)
	if err != nil {
		return auth.FormError("Enter the router's IP address.")
	}
	p.Address = addr.Unmap().String()
	if p.Port == 0 {
		p.Port = 179
	}
	if p.Port < 1 || p.Port > 65535 {
		return auth.FormError("The port must be between 1 and 65535.")
	}
	if p.LocalAS < 1 || p.LocalAS > 4294967295 || p.PeerAS < 1 || p.PeerAS > 4294967295 {
		return auth.FormError("AS numbers must be between 1 and 4294967295.")
	}
	if id, err := netip.ParseAddr(p.RouterID); err != nil || !id.Is4() || id.IsUnspecified() {
		return auth.FormError("The router ID must look like an IPv4 address, such as this server's own.")
	}
	return nil
}

// Mitigation is one blackhole, wanted, active or past.
type Mitigation struct {
	ID          string     `json:"id"`
	EventID     string     `json:"event_id"`
	Target      string     `json:"target"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	RequestedAt time.Time  `json:"requested_at"`
	StartedAt   *time.Time `json:"started_at"`
	EndsAt      *time.Time `json:"ends_at"`
	EndedAt     *time.Time `json:"ended_at"`
	StartedBy   string     `json:"started_by"`
	EndedBy     string     `json:"ended_by"`
}

// LoadSettings reads a tenant's settings, or the defaults.
func LoadSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	s := DefaultSettings()
	err := tx.QueryRow(ctx, `SELECT mitigation_mode, mitigation_minutes, mitigation_max_active, mitigation_communities, mitigation_next_hop, mitigation_next_hop6, mitigation_protected FROM ddos_settings`).
		Scan(&s.Mode, &s.Minutes, &s.MaxActive, &s.Communities, &s.NextHop, &s.NextHop6, &s.Protected)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	return s, err
}

// SaveSettings stores a tenant's settings. Turning blackholing off ends every active blackhole.
func SaveSettings(ctx context.Context, tx pgx.Tx, user auth.User, ip string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ddos_settings (tenant_id, mitigation_mode, mitigation_minutes, mitigation_max_active, mitigation_communities, mitigation_next_hop, mitigation_next_hop6, mitigation_protected, updated_at)
		VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5, $6, $7, now())
		ON CONFLICT (tenant_id) DO UPDATE SET mitigation_mode = $1, mitigation_minutes = $2, mitigation_max_active = $3, mitigation_communities = $4,
			mitigation_next_hop = $5, mitigation_next_hop6 = $6, mitigation_protected = $7, updated_at = now()`,
		s.Mode, s.Minutes, s.MaxActive, s.Communities, s.NextHop, s.NextHop6, s.Protected); err != nil {
		return err
	}
	if s.Mode == "off" {
		if _, err := tx.Exec(ctx, `UPDATE ddos_mitigations SET state = 'ended', ended_at = now(), ended_by = $1, reason = 'Blackholing was turned off' WHERE state IN ('active', 'proposed')`, user.Username); err != nil {
			return err
		}
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "ddos.mitigation_settings", "DDoS blackholing", ip,
		map[string]any{"mode": s.Mode, "minutes": s.Minutes, "max_active": s.MaxActive, "communities": s.Communities, "next_hop": s.NextHop, "next_hop6": s.NextHop6, "protected": s.Protected})
}

// Peers lists a tenant's routers.
func Peers(ctx context.Context, tx pgx.Tx) ([]Peer, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, name, address, port, local_as, peer_as, router_id, enabled, established, state_detail, state_at, announced FROM bgp_peers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Peer{}
	for rows.Next() {
		var p Peer
		if err := rows.Scan(&p.ID, &p.Name, &p.Address, &p.Port, &p.LocalAS, &p.PeerAS, &p.RouterID, &p.Enabled, &p.Established, &p.StateDetail, &p.StateAt, &p.Announced); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SavePeer adds a router, or changes the one with id.
func SavePeer(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string, p Peer) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	verb := "bgp_peer.update"
	var err error
	if id == "" {
		verb = "bgp_peer.create"
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM bgp_peers`).Scan(&count); err != nil {
			return "", err
		}
		if count >= maxPeers {
			return "", auth.FormError(fmt.Sprintf("You can have at most %d routers.", maxPeers))
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO bgp_peers (tenant_id, name, address, port, local_as, peer_as, router_id, enabled, state_detail)
			VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5, $6, $7, 'Not connected yet') RETURNING id::text`,
			p.Name, p.Address, p.Port, p.LocalAS, p.PeerAS, p.RouterID, p.Enabled).Scan(&id)
	} else {
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, `UPDATE bgp_peers SET name = $2, address = $3, port = $4, local_as = $5, peer_as = $6, router_id = $7, enabled = $8 WHERE id = $1`,
			id, p.Name, p.Address, p.Port, p.LocalAS, p.PeerAS, p.RouterID, p.Enabled)
		if err == nil && tag.RowsAffected() == 0 {
			return "", ErrNotFound
		}
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", auth.FormError("Another router already has that name.")
	}
	if err != nil {
		return "", err
	}
	return id, auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, p.Name, ip,
		map[string]any{"address": p.Address, "port": p.Port, "local_as": p.LocalAS, "peer_as": p.PeerAS, "router_id": p.RouterID, "enabled": p.Enabled})
}

// DeletePeer removes a router. Its session closes, and it drops what was announced to it.
func DeletePeer(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string) error {
	var name string
	err := tx.QueryRow(ctx, `DELETE FROM bgp_peers WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "bgp_peer.delete", name, ip, nil)
}

// Mitigations lists blackholes: wanted and active first, then the latest.
func Mitigations(ctx context.Context, tx pgx.Tx, limit int) ([]Mitigation, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, COALESCE(event_id::text, ''), target, state, reason, requested_at, started_at, ends_at, ended_at, started_by, ended_by
		FROM ddos_mitigations ORDER BY (state IN ('active', 'proposed')) DESC, requested_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mitigation{}
	for rows.Next() {
		var m Mitigation
		if err := rows.Scan(&m.ID, &m.EventID, &m.Target, &m.State, &m.Reason, &m.RequestedAt, &m.StartedAt, &m.EndsAt, &m.EndedAt, &m.StartedBy, &m.EndedBy); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// rules are what a tenant's blackholes are checked against.
type rules struct {
	settings  Settings
	own       []netip.Prefix
	protected []netip.Prefix
	devices   map[netip.Addr]bool
	peers     int
	active    int
}

func loadRules(ctx context.Context, tx pgx.Tx) (rules, error) {
	var r rules
	var err error
	if r.settings, err = LoadSettings(ctx, tx); err != nil {
		return r, err
	}
	detection, err := flow.LoadSettings(ctx, tx)
	if err != nil {
		return r, err
	}
	r.own, _ = flow.ParseNetworks(detection.Networks)
	r.protected, _ = flow.ParseNetworks(r.settings.Protected)
	r.devices = map[netip.Addr]bool{}
	rows, err := tx.Query(ctx, `SELECT host FROM devices`)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			rows.Close()
			return r, err
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			r.devices[addr.Unmap()] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM bgp_peers WHERE enabled), (SELECT count(*) FROM ddos_mitigations WHERE state = 'active')`).Scan(&r.peers, &r.active); err != nil {
		return r, err
	}
	return r, nil
}

// allow says whether an address may be blackholed, and if not, why, in words for the person asking.
func (r rules) allow(target string) (netip.Addr, string) {
	addr, err := netip.ParseAddr(strings.TrimSpace(target))
	if err != nil {
		return addr, "Only a single address can be blackholed, not a network"
	}
	addr = addr.Unmap()
	switch {
	case r.settings.Mode == "off":
		return addr, "Blackholing is turned off"
	case r.peers == 0:
		return addr, "No router is set up to announce to"
	case len(r.own) == 0:
		return addr, "Your networks aren't listed in the detection settings, so nothing can be told to be yours"
	}
	inside := false
	for _, p := range r.own {
		inside = inside || p.Contains(addr)
	}
	if !inside {
		return addr, "The address isn't in the networks listed as yours"
	}
	for _, p := range r.protected {
		if p.Contains(addr) {
			return addr, "The address is on the protected list"
		}
	}
	if r.devices[addr] {
		return addr, "The address is a monitored device's own, and blackholing it would cut the device off"
	}
	if hop, err := netip.ParseAddr(r.settings.NextHop); err == nil && hop == addr {
		return addr, "The address is the blackhole next hop itself"
	}
	if r.active >= r.settings.MaxActive {
		return addr, fmt.Sprintf("%d blackholes are active already, the most allowed at once", r.active)
	}
	return addr, ""
}

// Start blackholes an address on someone's say-so: one typed in, or one offered for an attack.
func Start(ctx context.Context, tx pgx.Tx, user auth.User, ip, target string, minutes int) (string, error) {
	r, err := loadRules(ctx, tx)
	if err != nil {
		return "", err
	}
	addr, refusal := r.allow(target)
	if refusal != "" {
		return "", auth.FormError(refusal + ".")
	}
	if minutes == 0 {
		minutes = r.settings.Minutes
	}
	if minutes < 5 || minutes > r.settings.Minutes {
		return "", auth.FormError(fmt.Sprintf("A blackhole can last between 5 and %d minutes, the limit in the settings.", r.settings.Minutes))
	}
	var id string
	// An offer waiting for this address becomes the blackhole; otherwise a new one is made.
	err = tx.QueryRow(ctx, `
		INSERT INTO ddos_mitigations (tenant_id, target, state, started_at, ends_at, started_by)
		VALUES (current_setting('app.tenant_id')::uuid, $1, 'active', now(), now() + make_interval(mins => $2), $3)
		ON CONFLICT (tenant_id, target) WHERE state IN ('proposed', 'active')
		DO UPDATE SET state = 'active', started_at = now(), ends_at = now() + make_interval(mins => $2), started_by = $3
		WHERE ddos_mitigations.state = 'proposed'
		RETURNING id::text`, addr.String(), minutes, user.Username).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", auth.FormError("That address is blackholed already.")
	}
	if err != nil {
		return "", err
	}
	return id, auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "ddos.blackhole", addr.String(), ip, map[string]any{"minutes": minutes})
}

// Stop ends a blackhole, or turns down one that was offered.
func Stop(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string) error {
	var target, was string
	err := tx.QueryRow(ctx, `
		WITH old AS (SELECT id, state FROM ddos_mitigations WHERE id = $1 AND state IN ('active', 'proposed') FOR UPDATE)
		UPDATE ddos_mitigations m SET state = 'ended', ended_at = now(), ended_by = $2 FROM old WHERE m.id = old.id RETURNING m.target, old.state`,
		id, user.Username).Scan(&target, &was)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	verb := "ddos.blackhole_end"
	if was == "proposed" {
		verb = "ddos.blackhole_decline"
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, target, ip, nil)
}

// propose handles the attacks found since last time, tenant by tenant: each is blackholed,
// offered or refused, according to the tenant's mode and the safety rules.
func propose(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	type attack struct{ tenantID, eventID, target string }
	var found []attack
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT e.tenant_id::text, e.id::text, e.target
			FROM ddos_events e JOIN ddos_settings s ON s.tenant_id = e.tenant_id
			WHERE e.ended_at IS NULL AND e.source = 'flow' AND s.mitigation_mode <> 'off' AND e.target !~ '/'
			  AND NOT EXISTS (SELECT 1 FROM ddos_mitigations m WHERE m.event_id = e.id)
			ORDER BY e.started_at LIMIT 200`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a attack
			if err := rows.Scan(&a.tenantID, &a.eventID, &a.target); err != nil {
				return err
			}
			found = append(found, a)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	var firstErr error
	for _, a := range found {
		err := db.InTenant(ctx, pool, a.tenantID, func(tx pgx.Tx) error {
			r, err := loadRules(ctx, tx)
			if err != nil {
				return err
			}
			addr, refusal := r.allow(a.target)
			state, by := "proposed", ""
			var started, ends *time.Time
			switch {
			case refusal != "":
				state = "refused"
			case r.settings.Mode == "auto":
				until := now.Add(time.Duration(r.settings.Minutes) * time.Minute)
				state, by, started, ends = "active", "Automatic", &now, &until
			}
			target := a.target
			if addr.IsValid() {
				target = addr.String()
			}
			// An address already blackholed or on offer keeps that; this attack is only noted.
			_, err = tx.Exec(ctx, `
				INSERT INTO ddos_mitigations (tenant_id, event_id, target, state, reason, started_at, ends_at, started_by)
				VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (tenant_id, target) WHERE state IN ('proposed', 'active') DO NOTHING`,
				a.eventID, target, state, refusal, started, ends, by)
			if err != nil || state != "active" {
				return err
			}
			return auth.Audit(ctx, tx, a.tenantID, "", "Automatic", "ddos.blackhole", target, "", map[string]any{"minutes": r.settings.Minutes, "automatic": true})
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// expire ends blackholes whose time is up, and offers nobody took while the attack lasted.
func expire(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE ddos_mitigations SET state = 'ended', ended_at = $1, ended_by = 'Time limit' WHERE state = 'active' AND ends_at <= $1`, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE ddos_mitigations m SET state = 'ended', ended_at = $1, reason = 'The attack ended before anyone decided'
			WHERE m.state = 'proposed' AND (m.requested_at < $1::timestamptz - interval '24 hours'
				OR EXISTS (SELECT 1 FROM ddos_events e WHERE e.id = m.event_id AND e.ended_at IS NOT NULL))`, now)
		return err
	})
}

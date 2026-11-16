package mitigate

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/bgp"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
)

// Manager keeps a BGP session to every tenant's routers and makes each hold exactly the tenant's
// active blackholes. Run it on one server only: two would open the same session twice.
type Manager struct {
	pool *pgxpool.Pool
	// Dial opens the connection to a tenant's router. It is the tenant's address, so it goes
	// through the same guard as the tenant's devices.
	Dial func(tenantID string) bgp.Dialer

	mu       sync.Mutex
	sessions map[string]*running
	wg       sync.WaitGroup
}

type running struct {
	fingerprint string
	session     *bgp.Session
	cancel      context.CancelFunc
	reported    bgp.State
}

// NewManager creates a manager.
func NewManager(pool *pgxpool.Pool) *Manager {
	return &Manager{pool: pool, sessions: map[string]*running{}, Dial: func(tenantID string) bgp.Dialer {
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			return netguard.TargetDialer(netguard.ForTenant(ctx, tenantID), network, address)
		}
	}}
}

// Run reconciles every few seconds until ctx ends, then closes every session, which makes the
// routers drop the blackholes: a server that isn't there to end them must not leave them behind.
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := m.Reconcile(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("ddos mitigation", "error", err)
		}
		select {
		case <-ctx.Done():
			m.Close()
			return
		case <-ticker.C:
		}
	}
}

// Close ends every session and waits for them to say so to their routers.
func (m *Manager) Close() {
	m.mu.Lock()
	for id, r := range m.sessions {
		r.cancel()
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	m.wg.Wait()
}

type wantedPeer struct {
	id, tenantID string
	peer         bgp.Peer
	routes       []netip.Prefix
}

// Reconcile ends what has run out, decides about new attacks, and brings the sessions and their
// routes into line with the database.
func (m *Manager) Reconcile(ctx context.Context, now time.Time) error {
	if err := expire(ctx, m.pool, now); err != nil {
		return err
	}
	if err := propose(ctx, m.pool, now); err != nil {
		return err
	}
	wanted := map[string]wantedPeer{}
	err := db.AsSystem(ctx, m.pool, func(tx pgx.Tx) error {
		active := map[string][]netip.Prefix{}
		rows, err := tx.Query(ctx, `SELECT tenant_id::text, target FROM ddos_mitigations WHERE state = 'active'`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tenantID, target string
			if err := rows.Scan(&tenantID, &target); err != nil {
				rows.Close()
				return err
			}
			if addr, err := netip.ParseAddr(target); err == nil {
				active[tenantID] = append(active[tenantID], netip.PrefixFrom(addr, addr.BitLen()))
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `
			SELECT p.id::text, p.tenant_id::text, p.address, p.port, p.local_as, p.peer_as, p.router_id,
				COALESCE(s.mitigation_communities, '65535:666'), COALESCE(s.mitigation_next_hop, '192.0.2.1'), COALESCE(s.mitigation_next_hop6, '100::1'), COALESCE(s.mitigation_mode, 'off')
			FROM bgp_peers p JOIN tenants t ON t.id = p.tenant_id LEFT JOIN ddos_settings s ON s.tenant_id = p.tenant_id
			WHERE p.enabled AND t.suspended_at IS NULL`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w wantedPeer
			var address, routerID, communities, hop, hop6, mode string
			var port int
			var localAS, peerAS int64
			if err := rows.Scan(&w.id, &w.tenantID, &address, &port, &localAS, &peerAS, &routerID, &communities, &hop, &hop6, &mode); err != nil {
				return err
			}
			// With blackholing off there is nothing to say to the router, so no session is kept.
			if mode == "off" {
				continue
			}
			w.peer = bgp.Peer{Address: net.JoinHostPort(address, strconv.Itoa(port)), LocalAS: uint32(localAS), PeerAS: uint32(peerAS)}
			w.peer.RouterID, _ = netip.ParseAddr(routerID)
			w.peer.NextHop, _ = netip.ParseAddr(hop)
			w.peer.NextHop6, _ = netip.ParseAddr(hop6)
			w.peer.Communities, _ = bgp.ParseCommunities(communities)
			if !w.peer.RouterID.Is4() || len(w.peer.Communities) == 0 {
				continue
			}
			w.routes = active[w.tenantID]
			wanted[w.id] = w
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}

	m.mu.Lock()
	for id, r := range m.sessions {
		w, keep := wanted[id]
		if !keep || fingerprint(w.peer) != r.fingerprint {
			r.cancel()
			delete(m.sessions, id)
		}
	}
	for id, w := range wanted {
		r, ok := m.sessions[id]
		if !ok {
			sessionCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			r = &running{fingerprint: fingerprint(w.peer), session: bgp.NewSession(w.peer, m.Dial(w.tenantID)), cancel: cancel}
			m.sessions[id] = r
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				r.session.Run(sessionCtx)
			}()
		}
		r.session.SetRoutes(w.routes)
	}
	type report struct {
		id    string
		state bgp.State
	}
	var reports []report
	for id, r := range m.sessions {
		if state := r.session.State(); state != r.reported {
			r.reported = state
			reports = append(reports, report{id, state})
		}
	}
	m.mu.Unlock()

	return db.AsSystem(ctx, m.pool, func(tx pgx.Tx) error {
		for _, r := range reports {
			if _, err := tx.Exec(ctx, `UPDATE bgp_peers SET established = $2, state_detail = $3, state_at = $4, announced = $5 WHERE id = $1`,
				r.id, r.state.Established, r.state.Detail, r.state.Since, r.state.Announced); err != nil {
				return err
			}
		}
		// A router with no session here, because it or blackholing is off, says so.
		_, err := tx.Exec(ctx, `UPDATE bgp_peers SET established = false, announced = 0, state_detail = 'Off', state_at = now()
			WHERE (established OR state_detail <> 'Off') AND NOT (id::text = ANY($1::text[]))`, keys(wanted))
		return err
	})
}

func keys(m map[string]wantedPeer) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	return out
}

func fingerprint(p bgp.Peer) string {
	return fmt.Sprint(p.Address, p.LocalAS, p.PeerAS, p.RouterID, p.NextHop, p.NextHop6, p.Communities)
}

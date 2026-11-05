package ipam

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// Conflict is one address that devices see on different hardware.
type Conflict struct {
	Address string   `json:"address"`
	Seen    []string `json:"seen"`
	// The plan's record of it, if any.
	AddressID  *string `json:"address_id"`
	SubnetID   *string `json:"subnet_id"`
	ClientName string  `json:"client_name"`
}

// QuietAddress is a recorded address nothing has seen for a while.
type QuietAddress struct {
	ID          string     `json:"id"`
	Address     string     `json:"address"`
	SubnetID    string     `json:"subnet_id"`
	SubnetCIDR  string     `json:"subnet_cidr"`
	State       string     `json:"state"`
	Source      string     `json:"source"`
	Hostname    string     `json:"hostname"`
	Description string     `json:"description"`
	ClientName  string     `json:"client_name"`
	LastSeen    *time.Time `json:"last_seen"`
	CreatedAt   time.Time  `json:"created_at"`
}

// FullSubnet is a subnet past its warning level.
type FullSubnet struct {
	ID          string  `json:"id"`
	CIDR        string  `json:"cidr"`
	Description string  `json:"description"`
	ClientName  string  `json:"client_name"`
	Used        int     `json:"used"`
	Capacity    int     `json:"capacity"`
	Percent     float64 `json:"percent"`
	Warn        int     `json:"warn"`
}

// Check is what in the address plan needs looking at.
type Check struct {
	QuietDays int            `json:"quiet_days"`
	Conflicts []Conflict     `json:"conflicts"`
	Quiet     []QuietAddress `json:"quiet"`
	Full      []FullSubnet   `json:"full"`
}

const maxCheckRows = 500

// Check finds what in the plan needs a person: addresses on two pieces of hardware, addresses
// nothing has seen for quietDays, and subnets running out of room. Reserved addresses are held
// for later on purpose, so they never count as quiet.
func (s *Store) Check(ctx context.Context, tenantID string, quietDays int) (Check, error) {
	out := Check{QuietDays: quietDays, Conflicts: []Conflict{}, Quiet: []QuietAddress{}, Full: []FullSubnet{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH seen AS (
				SELECT e.attrs->>'address' AS address, array_agg(DISTINCT (e.attrs->>'mac') || ' on ' || COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)) AS seen
				FROM entities e JOIN devices d ON d.id = e.device_id
				WHERE e.kind = 'arp' AND d.status = 'up' AND COALESCE(e.attrs->>'mac', '') <> '' AND COALESCE(e.attrs->>'type', '') <> 'invalid' AND NOT e.ignored
				GROUP BY 1
				HAVING count(DISTINCT e.attrs->>'mac') > 1 AND count(DISTINCT e.device_id) > 1 AND bool_or(e.attrs->>'type' = 'dynamic')
			)
			SELECT s.address, s.seen, a.id::text, a.subnet_id::text, COALESCE(c.name, '')
			FROM seen s
			LEFT JOIN LATERAL (SELECT * FROM ipam_addresses x WHERE host(x.address) = s.address LIMIT 1) a ON true
			LEFT JOIN ipam_clients c ON c.id = a.client_id
			ORDER BY s.address LIMIT $1`, maxCheckRows)
		if err != nil {
			return err
		}
		out.Conflicts, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Conflict, error) {
			var c Conflict
			return c, r.Scan(&c.Address, &c.Seen, &c.AddressID, &c.SubnetID, &c.ClientName)
		})
		if err != nil {
			return err
		}

		rows, err = tx.Query(ctx, `
			SELECT a.id::text, host(a.address), a.subnet_id::text, n.cidr::text, a.state, a.source, a.hostname, a.description, COALESCE(c.name, ''), a.last_seen, a.created_at
			FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id LEFT JOIN ipam_clients c ON c.id = a.client_id
			WHERE a.state <> 'reserved' AND COALESCE(a.last_seen, a.created_at) < now() - make_interval(days => $1)
			ORDER BY COALESCE(a.last_seen, a.created_at), a.address LIMIT $2`, quietDays, maxCheckRows)
		if err != nil {
			return err
		}
		out.Quiet, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (QuietAddress, error) {
			var q QuietAddress
			return q, r.Scan(&q.ID, &q.Address, &q.SubnetID, &q.SubnetCIDR, &q.State, &q.Source, &q.Hostname, &q.Description, &q.ClientName, &q.LastSeen, &q.CreatedAt)
		})
		if err != nil {
			return err
		}

		// Point-to-point links are full by design, so only real networks count, as for the problem.
		rows, err = tx.Query(ctx, `
			SELECT n.id::text, n.cidr::text, n.description, COALESCE(c.name, ''), used.n, (2 ^ (32 - masklen(n.cidr)))::int - 2, n.threshold
			FROM ipam_subnets n LEFT JOIN ipam_clients c ON c.id = n.client_id,
			LATERAL (SELECT count(DISTINCT a.address)::int AS n FROM ipam_addresses a JOIN ipam_subnets o ON o.id = a.subnet_id WHERE a.address <<= n.cidr AND o.vrf_id IS NOT DISTINCT FROM n.vrf_id) used
			WHERE family(n.cidr) = 4 AND masklen(n.cidr) BETWEEN 16 AND 28 AND n.threshold > 0 AND used.n * 100 >= n.threshold * ((2 ^ (32 - masklen(n.cidr)))::int - 2)
			ORDER BY used.n::float / ((2 ^ (32 - masklen(n.cidr))) - 2) DESC LIMIT $1`, maxCheckRows)
		if err != nil {
			return err
		}
		out.Full, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (FullSubnet, error) {
			var f FullSubnet
			err := r.Scan(&f.ID, &f.CIDR, &f.Description, &f.ClientName, &f.Used, &f.Capacity, &f.Warn)
			if f.Capacity > 0 {
				f.Percent = float64(f.Used) / float64(f.Capacity) * 100
			}
			return f, err
		})
		return err
	})
	return out, err
}

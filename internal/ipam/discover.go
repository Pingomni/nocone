package ipam

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

const (
	workerLock = 7240004
	// minScanBits keeps a scan to a size that finishes: at most 1,024 addresses.
	minScanBits  = 22
	scanWorkers  = 32
	scanEvery    = 30 * time.Minute
	scanDeadline = 10 * time.Minute
	// minDiscoverBits leaves out interfaces with masks too wide to be a real plan.
	minDiscoverBits = 8
)

// DiscoverResult says what a discovery pass did.
type DiscoverResult struct {
	Subnets, Addresses int
}

type seenAddress struct {
	addr           netip.Addr
	mac, seenOn    string
	deviceID, port string
	name           string
	at             time.Time
}

// Discover updates the plan from what devices report: subnets and addresses from their interfaces,
// other hosts from their ARP tables, and VLANs and VRFs. It fills in what's missing and never
// changes anything a person wrote.
func (s *Store) Discover(ctx context.Context, tenantID string) (DiscoverResult, error) {
	var result DiscoverResult
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ipam' || $1))`, tenantID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ipam_vlans (tenant_id, number, name, source)
			SELECT DISTINCT ON ((e.attrs->>'vlan')::int) $1::uuid, (e.attrs->>'vlan')::int, COALESCE(e.attrs->>'name', ''), 'discovered'
			FROM entities e WHERE e.kind = 'vlan' AND e.attrs->>'vlan' ~ '^[0-9]{1,4}$' AND (e.attrs->>'vlan')::int BETWEEN 1 AND 4094
			ORDER BY (e.attrs->>'vlan')::int ON CONFLICT (tenant_id, number) DO NOTHING`, tenantID); err != nil {
			return fmt.Errorf("vlans: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ipam_vrfs (tenant_id, name, source)
			SELECT DISTINCT $1::uuid, e.name, 'discovered' FROM entities e WHERE e.kind = 'vrf' AND e.name <> ''
			ON CONFLICT (tenant_id, name) DO NOTHING`, tenantID); err != nil {
			return fmt.Errorf("vrfs: %w", err)
		}
		rows, err := tx.Query(ctx, `
			SELECT e.kind, e.key, e.name, e.attrs, e.last_seen, d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host)
			FROM entities e JOIN devices d ON d.id = e.device_id WHERE e.kind IN ('ip_address', 'arp')`)
		if err != nil {
			return err
		}
		type row struct {
			kind, key, name, device, deviceName string
			attrs                               []byte
			at                                  time.Time
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			err := r.Scan(&x.kind, &x.key, &x.name, &x.attrs, &x.at, &x.device, &x.deviceName)
			return x, err
		})
		if err != nil {
			return err
		}
		prefixes := map[netip.Prefix]bool{}
		var own, arp []seenAddress
		for _, x := range list {
			var attrs map[string]string
			if err := json.Unmarshal(x.attrs, &attrs); err != nil {
				continue
			}
			if x.kind == "arp" {
				addr, err := netip.ParseAddr(attrs["address"])
				if err != nil || attrs["type"] == "invalid" || attrs["mac"] == "" || !worthKeeping(addr) {
					continue
				}
				arp = append(arp, seenAddress{addr: addr.Unmap(), mac: attrs["mac"], seenOn: strings.TrimSpace(x.deviceName + " " + attrs["port"]), at: x.at})
				continue
			}
			if addr, prefix, ok := prefixFromMask(attrs["address"], attrs["netmask"]); ok {
				if !worthKeeping(addr) {
					continue
				}
				if prefix.Bits() >= minDiscoverBits && prefix.Bits() < 32 {
					prefixes[prefix.Masked()] = true
				}
				own = append(own, seenAddress{addr: addr, deviceID: x.device, port: attrs["port"], name: x.deviceName, at: x.at})
				continue
			}
			// IP-MIB's newer table has no mask, so it can only fill in subnets known another way.
			if attrs["type"] != "" && attrs["type"] != "unicast" {
				continue
			}
			if addr, ok := addressFromKey(x.name); ok && worthKeeping(addr) {
				own = append(own, seenAddress{addr: addr, deviceID: x.device, port: attrs["port"], name: x.deviceName, at: x.at})
			}
		}
		if len(prefixes) > 0 {
			var section string
			if section, err = sectionNamed(ctx, tx, tenantID, DefaultSection); err != nil {
				return err
			}
			for prefix := range prefixes {
				tag, err := tx.Exec(ctx, `INSERT INTO ipam_subnets (tenant_id, section_id, cidr, source) VALUES ($1, $2, $3::cidr, 'discovered') ON CONFLICT DO NOTHING`, tenantID, section, prefix.String())
				if err != nil {
					return err
				}
				if tag.RowsAffected() > 0 {
					result.Subnets++
					// A new subnet takes over addresses filed in anything larger.
					if _, err := tx.Exec(ctx, `UPDATE ipam_addresses a SET subnet_id = n.id FROM ipam_subnets n, ipam_subnets old
						WHERE n.tenant_id = $1 AND n.cidr = $2::cidr AND n.vrf_id IS NULL AND a.subnet_id = old.id AND old.vrf_id IS NULL AND a.address <<= n.cidr AND masklen(old.cidr) < masklen(n.cidr)`, tenantID, prefix.String()); err != nil {
						return err
					}
				}
			}
		}
		type known struct {
			id     string
			prefix netip.Prefix
		}
		rows, err = tx.Query(ctx, `SELECT id::text, cidr::text FROM ipam_subnets WHERE vrf_id IS NULL`)
		if err != nil {
			return err
		}
		subnets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (known, error) {
			var k known
			var text string
			if err := r.Scan(&k.id, &text); err != nil {
				return k, err
			}
			k.prefix, err = netip.ParsePrefix(text)
			return k, err
		})
		if err != nil {
			return err
		}
		sort.Slice(subnets, func(i, j int) bool { return subnets[i].prefix.Bits() > subnets[j].prefix.Bits() })
		place := func(a seenAddress) (string, bool) {
			match, ok := longestMatch(a.addr, subnets, func(k known) netip.Prefix { return k.prefix })
			if !ok || !Usable(match.prefix, a.addr) {
				return "", false
			}
			return match.id, true
		}
		batch := &pgx.Batch{}
		for _, a := range own {
			subnet, ok := place(a)
			if !ok {
				continue
			}
			result.Addresses++
			batch.Queue(`INSERT INTO ipam_addresses AS x (tenant_id, subnet_id, address, hostname, device_id, port, source, last_seen) VALUES ($1, $2, $3::inet, $4, $5, $6, 'discovered', $7)
				ON CONFLICT (subnet_id, address) DO UPDATE SET device_id = EXCLUDED.device_id, port = EXCLUDED.port, last_seen = GREATEST(x.last_seen, EXCLUDED.last_seen),
					hostname = CASE WHEN x.hostname = '' THEN EXCLUDED.hostname ELSE x.hostname END`, tenantID, subnet, a.addr.String(), a.name, a.deviceID, a.port, a.at)
		}
		for _, a := range arp {
			subnet, ok := place(a)
			if !ok {
				continue
			}
			result.Addresses++
			batch.Queue(`INSERT INTO ipam_addresses AS x (tenant_id, subnet_id, address, mac, seen_on, source, last_seen) VALUES ($1, $2, $3::inet, $4, $5, 'discovered', $6)
				ON CONFLICT (subnet_id, address) DO UPDATE SET seen_on = EXCLUDED.seen_on, last_seen = GREATEST(x.last_seen, EXCLUDED.last_seen),
					mac = CASE WHEN x.mac = '' OR x.source <> 'manual' THEN EXCLUDED.mac ELSE x.mac END`, tenantID, subnet, a.addr.String(), a.mac, a.seenOn, a.at)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return s.linkFromPorts(ctx, tx, tenantID)
	})
	return result, err
}

// linkFromPorts fills in clients, VLANs and descriptions from the interfaces addresses sit on. It only
// touches records nobody has edited, and only what's empty, so a person's changes always stand.
func (s *Store) linkFromPorts(ctx context.Context, tx pgx.Tx, tenantID string) error {
	rows, err := tx.Query(ctx, `
		SELECT a.id::text, a.subnet_id::text, n.source = 'discovered', a.port, COALESCE(p.alias, '')
		FROM ipam_addresses a JOIN ipam_subnets n ON n.id = a.subnet_id
		LEFT JOIN ports p ON p.device_id = a.device_id AND p.name = a.port
		WHERE a.device_id IS NOT NULL AND a.port <> ''`)
	if err != nil {
		return err
	}
	type row struct {
		id, subnet, port, alias string
		open                    bool
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.id, &x.subnet, &x.open, &x.port, &x.alias)
		return x, err
	})
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT number, id::text FROM ipam_vlans`)
	if err != nil {
		return err
	}
	vlans := map[int]string{}
	if err := func() error {
		defer rows.Close()
		for rows.Next() {
			var number int
			var id string
			if err := rows.Scan(&number, &id); err != nil {
				return err
			}
			vlans[number] = id
		}
		return rows.Err()
	}(); err != nil {
		return err
	}
	clients := map[string]string{}
	batch := &pgx.Batch{}
	for _, x := range list {
		var vlan, client *string
		if id, ok := vlans[VLANFromPort(x.port)]; ok {
			vlan = &id
		}
		if name := ClientFromDescription(x.alias); name != "" {
			id, known := clients[name]
			if !known {
				if err := tx.QueryRow(ctx, `INSERT INTO ipam_clients (tenant_id, name, source) VALUES ($1, $2, 'discovered') ON CONFLICT (tenant_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id::text`, tenantID, name).Scan(&id); err != nil {
					return err
				}
				clients[name] = id
			}
			client = &id
		}
		batch.Queue(`UPDATE ipam_addresses SET vlan_id = COALESCE(vlan_id, $2::uuid), client_id = COALESCE(client_id, $3::uuid),
			description = CASE WHEN description = '' THEN $4 ELSE description END WHERE id = $1 AND source <> 'manual'`, x.id, vlan, client, x.alias)
		if x.open {
			batch.Queue(`UPDATE ipam_subnets SET vlan_id = COALESCE(vlan_id, $2::uuid), client_id = COALESCE(client_id, $3::uuid),
				description = CASE WHEN description = '' THEN $4 ELSE description END WHERE id = $1 AND source = 'discovered'`, x.subnet, vlan, client, x.alias)
		}
	}
	return tx.SendBatch(ctx, batch).Close()
}

// Prober says whether a host answers.
type Prober func(ctx context.Context, host string) (bool, time.Duration)

// ErrScanRunning means this subnet was scanned or is being scanned just now.
var ErrScanRunning = fmt.Errorf("scan already running")

// StartScan claims a subnet for scanning, so two scans of it can't overlap, and returns its range.
func (s *Store) StartScan(ctx context.Context, tenantID, id string) (netip.Prefix, error) {
	var prefix netip.Prefix
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var cidr string
		err := tx.QueryRow(ctx, `SELECT cidr::text FROM ipam_subnets WHERE id = $1`, id).Scan(&cidr)
		if err == pgx.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if prefix, err = netip.ParsePrefix(cidr); err != nil {
			return err
		}
		if err := scannable(prefix); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE ipam_subnets SET scan_started_at = now() WHERE id = $1 AND (scan_started_at IS NULL OR scan_started_at < now() - interval '15 minutes')`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrScanRunning
		}
		return nil
	})
	return prefix, err
}

// RunScan probes each address in a claimed subnet, and records those that answer. An address that
// doesn't answer is left as it is, because plenty of hosts simply ignore pings.
func (s *Store) RunScan(ctx context.Context, tenantID, id string, prefix netip.Prefix, probe Prober) error {
	ctx, cancel := context.WithTimeout(ctx, scanDeadline)
	defer cancel()
	first, last := usableRange(prefix)
	jobs := make(chan netip.Addr)
	var mu sync.Mutex
	alive := map[netip.Addr]string{}
	var workers sync.WaitGroup
	for range scanWorkers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for addr := range jobs {
				if up, _ := probe(ctx, addr.String()); !up {
					continue
				}
				name := ""
				lookup, done := context.WithTimeout(ctx, 2*time.Second)
				if names, err := net.DefaultResolver.LookupAddr(lookup, addr.String()); err == nil && len(names) > 0 {
					name = strings.TrimSuffix(names[0], ".")
				}
				done()
				mu.Lock()
				alive[addr] = name
				mu.Unlock()
			}
		}()
	}
send:
	for addr := first; addr.Compare(last) <= 0 && addr.IsValid(); addr = addr.Next() {
		select {
		case jobs <- addr:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	workers.Wait()
	// The result must be saved even if the scan ran out of time.
	save, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	return db.InTenant(save, s.pool, tenantID, func(tx pgx.Tx) error {
		now := time.Now()
		// Each host belongs in the smallest subnet holding it, which may be inside this one.
		rows, err := tx.Query(save, `SELECT n.id::text, n.cidr::text FROM ipam_subnets n JOIN ipam_subnets me ON me.id = $1
			WHERE n.cidr <<= me.cidr AND n.vrf_id IS NOT DISTINCT FROM me.vrf_id ORDER BY masklen(n.cidr) DESC`, id)
		if err != nil {
			return err
		}
		type target struct {
			id     string
			prefix netip.Prefix
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (target, error) {
			var t target
			var text string
			if err := r.Scan(&t.id, &text); err != nil {
				return t, err
			}
			t.prefix, err = netip.ParsePrefix(text)
			return t, err
		})
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for addr, name := range alive {
			place, ok := longestMatch(addr, targets, func(t target) netip.Prefix { return t.prefix })
			// A smaller subnet's network or broadcast address answering isn't a host.
			if !ok || !Usable(place.prefix, addr) {
				continue
			}
			batch.Queue(`INSERT INTO ipam_addresses AS x (tenant_id, subnet_id, address, hostname, source, last_seen) VALUES ($1, $2, $3::inet, $4, 'scan', $5)
				ON CONFLICT (subnet_id, address) DO UPDATE SET last_seen = EXCLUDED.last_seen, hostname = CASE WHEN x.hostname = '' THEN EXCLUDED.hostname ELSE x.hostname END`, tenantID, place.id, addr.String(), name, now)
		}
		if err := tx.SendBatch(save, batch).Close(); err != nil {
			return err
		}
		_, err = tx.Exec(save, `UPDATE ipam_subnets SET scan_started_at = NULL, last_scan_at = $2, last_scan_alive = $3 WHERE id = $1`, id, now, len(alive))
		return err
	})
}

// Run keeps the plan up to date until ctx is cancelled.
func Run(ctx context.Context, pool *pgxpool.Pool, probe Prober) {
	store := NewStore(pool)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		if err := store.once(ctx, probe); err != nil && ctx.Err() == nil {
			slog.Error("update address plan", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Store) once(ctx context.Context, probe Prober) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var leader bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, workerLock).Scan(&leader); err != nil {
		return err
	}
	if !leader {
		return nil
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlock, `SELECT pg_advisory_unlock($1)`, workerLock); err != nil {
			conn.Conn().Close(unlock)
		}
	}()
	var tenants []string
	type due struct{ tenant, id string }
	var scans []due
	err = db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id::text FROM tenants t WHERE t.suspended_at IS NULL`)
		if err != nil {
			return err
		}
		if tenants, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT n.tenant_id::text, n.id::text FROM ipam_subnets n JOIN tenants t ON t.id = n.tenant_id
			WHERE n.scan AND t.suspended_at IS NULL AND (n.last_scan_at IS NULL OR n.last_scan_at < $1)`, time.Now().Add(-scanEvery))
		if err != nil {
			return err
		}
		scans, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
			var d due
			err := r.Scan(&d.tenant, &d.id)
			return d, err
		})
		return err
	})
	if err != nil {
		return err
	}
	for _, tenant := range tenants {
		if _, err := s.Discover(ctx, tenant); err != nil {
			slog.Error("discover addresses", "tenant", tenant, "error", err)
		}
	}
	for _, tenant := range tenants {
		if _, err := s.CheckDNS(ctx, tenant, "", "", net.DefaultResolver, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("check DNS names", "tenant", tenant, "error", err)
		}
	}
	for _, d := range scans {
		prefix, err := s.StartScan(ctx, d.tenant, d.id)
		if err != nil {
			continue // Running elsewhere, or no longer scannable.
		}
		if err := s.RunScan(ctx, d.tenant, d.id, prefix, probe); err != nil {
			slog.Error("scan subnet", "subnet", d.id, "error", err)
		}
	}
	return nil
}

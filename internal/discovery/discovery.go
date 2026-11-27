// Package discovery finds SNMP devices on a network range or behind known neighbours.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

const (
	maxHosts = 1024
	workers  = 32
)

// Job is a discovery run as shown to users.
type Job struct {
	ID         string     `json:"id"`
	Target     string     `json:"target"`
	Status     string     `json:"status"`
	Total      int        `json:"total"`
	Scanned    int        `json:"scanned"`
	Found      int        `json:"found"`
	Added      int        `json:"added"`
	Error      string     `json:"error"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Scheduled  bool       `json:"scheduled"`
}

// Request describes what to scan and which credentials to try.
type Request struct {
	Target       string             `json:"target"`
	Port         int                `json:"port"`
	Credentials  []snmp.Credentials `json:"credentials"`
	PollInterval int                `json:"poll_interval_s"`
}

// Tester checks whether a host answers SNMP with some credentials, and returns the addresses the
// device reports as its own.
type Tester func(ctx context.Context, host string, port int, creds snmp.Credentials) ([]string, error)

// Service runs discovery in the background.
type Service struct {
	pool    *pgxpool.Pool
	devices *device.Store
	test    Tester
	box     *secret.Box
	base    context.Context
	wg      sync.WaitGroup
	// mu makes checking for a device and adding it one step, so two workers can't add the same
	// device at once through two of its addresses.
	mu sync.Mutex
}

// New creates a Service. Jobs stop when base is cancelled.
func New(base context.Context, pool *pgxpool.Pool, devices *device.Store, test Tester) *Service {
	return &Service{base: base, pool: pool, devices: devices, test: test}
}

// Wait blocks until running jobs have stopped.
func (s *Service) Wait() { s.wg.Wait() }

// ParseTarget expands an address or CIDR range. Network and broadcast addresses are skipped.
func ParseTarget(target string) ([]string, error) {
	target = strings.TrimSpace(target)
	if addr, err := netip.ParseAddr(target); err == nil {
		return []string{addr.String()}, nil
	}
	prefix, err := netip.ParsePrefix(target)
	if err != nil {
		return nil, auth.FormError("Enter an IP address or a range such as 10.0.0.0/24.")
	}
	prefix = prefix.Masked()
	bits := prefix.Addr().BitLen() - prefix.Bits()
	if bits > 10 {
		return nil, auth.FormError(fmt.Sprintf("That range is too large. Scan at most %d addresses at a time.", maxHosts))
	}
	var out []string
	count := 1 << bits
	addr := prefix.Addr()
	for i := 0; i < count; i++ {
		// A /31 or /32 has no network or broadcast address to skip.
		if bits < 2 || (i != 0 && i != count-1) {
			out = append(out, addr.String())
		}
		addr = addr.Next()
	}
	return out, nil
}

// Start begins a scan and returns its job ID straight away.
func (s *Service) Start(ctx context.Context, user auth.User, ip string, req Request) (string, error) {
	hosts, err := ParseTarget(req.Target)
	if err != nil {
		return "", err
	}
	return s.begin(ctx, user, ip, strings.TrimSpace(req.Target), hosts, req, "")
}

// StartNeighbours scans the addresses of neighbours that aren't monitored yet.
func (s *Service) StartNeighbours(ctx context.Context, user auth.User, ip string, req Request) (string, error) {
	hosts, err := s.neighbours(ctx, user.TenantID)
	if err != nil {
		return "", err
	}
	return s.begin(ctx, user, ip, "Neighbours", hosts, req, "")
}

func (s *Service) neighbours(ctx context.Context, tenantID string) ([]string, error) {
	hosts, err := s.devices.NeighbourAddresses(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, auth.FormError("No unmonitored neighbours with a known address were found.")
	}
	return hosts[:min(len(hosts), maxHosts)], nil
}

// checkRequest validates the credentials and port, filling in the default port.
func checkRequest(req *Request) error {
	if len(req.Credentials) == 0 {
		return auth.FormError("Enter at least one set of SNMP credentials.")
	}
	for _, c := range req.Credentials {
		if err := c.Validate(); err != nil {
			return auth.FormError(err.Error() + ".")
		}
	}
	if req.Port == 0 {
		req.Port = 161
	}
	if req.Port < 1 || req.Port > 65535 {
		return auth.FormError("Port must be between 1 and 65535.")
	}
	return nil
}

func (s *Service) begin(ctx context.Context, user auth.User, ip, target string, hosts []string, req Request, scheduleID string) (string, error) {
	if err := checkRequest(&req); err != nil {
		return "", err
	}
	var id string
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO discovery_jobs (tenant_id, target, status, total, schedule_id) VALUES ($1, $2, 'running', $3, NULLIF($4, '')::uuid) RETURNING id::text`,
			user.TenantID, target, len(hosts), scheduleID).Scan(&id)
		if err != nil || scheduleID != "" { // a repeating scan was audited when it was saved
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "discovery.start", target, ip, map[string]any{"hosts": len(hosts), "port": req.Port})
	})
	if err != nil {
		return "", err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.run(user, ip, id, hosts, req)
	}()
	return id, nil
}

func (s *Service) run(user auth.User, ip, id string, hosts []string, req Request) {
	var scanned, found, added atomic.Int64
	seen := newSeen()
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(workers, len(hosts)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range jobs {
				if s.probeAndAdd(user, ip, host, req, seen, &found, &added) {
					slog.Debug("discovered device", "host", host)
				}
				if n := scanned.Add(1); n%16 == 0 {
					s.progress(user.TenantID, id, int(n), int(found.Load()), int(added.Load()))
				}
			}
		}()
	}
loop:
	for _, host := range hosts {
		select {
		case jobs <- host:
		case <-s.base.Done():
			break loop
		}
	}
	close(jobs)
	wg.Wait()
	status, message := "done", ""
	if s.base.Err() != nil {
		status, message = "failed", "Stopped because the server shut down."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE discovery_jobs SET status = $2, scanned = $3, found = $4, added = $5, error = $6, finished_at = now() WHERE id = $1`,
			id, status, scanned.Load(), found.Load(), added.Load(), message)
		return err
	})
	if err != nil {
		slog.Error("finish discovery", "error", err)
	}
}

func (s *Service) progress(tenantID, id string, scanned, found, added int) {
	err := db.InTenant(s.base, s.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(s.base, `UPDATE discovery_jobs SET scanned = $2, found = $3, added = $4 WHERE id = $1`, id, scanned, found, added)
		return err
	})
	if err != nil && s.base.Err() == nil {
		slog.Warn("update discovery progress", "error", err)
	}
}

func (s *Service) probeAndAdd(user auth.User, ip, host string, req Request, seen *seenDevices, found, added *atomic.Int64) bool {
	for _, creds := range req.Credentials {
		if s.base.Err() != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(netguard.ForTenant(s.base, user.TenantID), 10*time.Second)
		addrs, err := s.test(ctx, host, req.Port, creds)
		cancel()
		addrs = addressSet(addrs)
		if err != nil {
			continue
		}
		found.Add(1)
		n := device.NewDevice{Host: host, Port: req.Port, PollInterval: req.PollInterval, SNMP: creds}
		if err := n.Normalize(); err != nil {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if seen.has(host, addrs) {
			return true
		}
		if known, err := s.monitored(user.TenantID, host, addrs); err != nil || known {
			if err != nil {
				slog.Error("check discovered device", "host", host, "error", err)
			}
			seen.add(host, addrs)
			return true
		}
		_, err = s.devices.Add(s.base, user, ip, n)
		switch {
		case err == nil:
			added.Add(1)
		case errors.Is(err, device.ErrDuplicate):
			// Already monitored, which is the normal case when rescanning.
		default:
			slog.Error("add discovered device", "host", host, "error", err)
		}
		seen.add(host, addrs)
		return true
	}
	return false
}

// monitored reports whether the device at host is already monitored: at this address, or at
// another address of a device that reports exactly the same set of addresses. One shared address
// isn't enough, since a gateway address can move between two devices.
func (s *Service) monitored(tenantID, host string, addrs []string) (bool, error) {
	var known bool
	err := db.InTenant(s.base, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(s.base, `
			SELECT EXISTS (SELECT 1 FROM devices WHERE host = $1)
			    OR (cardinality($2::text[]) > 0 AND EXISTS (
			        SELECT 1 FROM entities e
			        WHERE e.kind = 'ip_address' AND e.name ~ '^[0-9]+(\.[0-9]+){3}$' AND e.name !~ '^127\.' AND e.name <> '0.0.0.0'
			          AND e.device_id IN (SELECT device_id FROM entities WHERE kind = 'ip_address' AND name = ANY($2))
			        GROUP BY e.device_id
			        HAVING array_agg(DISTINCT e.name COLLATE "C" ORDER BY e.name COLLATE "C") = $2::text[]))`,
			host, addrs).Scan(&known)
	})
	return known, err
}

// seenDevices remembers the devices found so far in one scan: the addresses they were found at,
// and the set of addresses each reports as its own.
type seenDevices struct {
	hosts map[string]bool
	sets  map[string]bool
}

func newSeen() *seenDevices {
	return &seenDevices{hosts: map[string]bool{}, sets: map[string]bool{}}
}

// addressSet is a device's own addresses, sorted and without repeats, so that the same device
// gives the same set whichever of its addresses answered.
func addressSet(addrs []string) []string {
	out := slices.Clone(addrs)
	slices.Sort(out)
	return slices.Compact(out)
}

// has reports whether the device at host was already found in this scan under another address.
func (d *seenDevices) has(host string, addrs []string) bool {
	return d.hosts[host] || (len(addrs) > 0 && d.sets[strings.Join(addrs, ",")])
}

func (d *seenDevices) add(host string, addrs []string) {
	d.hosts[host] = true
	if len(addrs) > 0 {
		d.sets[strings.Join(addrs, ",")] = true
	}
}

// Jobs lists recent discovery runs.
func (s *Service) Jobs(ctx context.Context, tenantID string) ([]Job, error) {
	out := []Job{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, target, status, total, scanned, found, added, error, started_at, finished_at, schedule_id IS NOT NULL
			FROM discovery_jobs ORDER BY started_at DESC LIMIT 20`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := pgx.RowToStructByPos[Job](rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, err
}

package trace

import (
	"context"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
)

const (
	maxTargets    = 100
	maxConcurrent = 16
	ringRounds    = 60
	nameFor       = 6 * time.Hour
	stableRounds  = 3
	// reachRounds is how many rounds in a row must miss the destination before it counts as unreachable.
	reachRounds = 10
)

// ErrNotFound means the path doesn't exist, or belongs to someone else.
var ErrNotFound = errors.New("not found")

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?)*\.?$`)

// Target is a monitored path.
type Target struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Host        string     `json:"host"`
	Method      string     `json:"method"`
	Port        int        `json:"port"`
	Interval    int        `json:"interval_s"`
	MaxHops     int        `json:"max_hops"`
	LossWarn    float64    `json:"loss_warn"`
	LatencyWarn float64    `json:"latency_warn"`
	Enabled     bool       `json:"enabled"`
	LastRun     *time.Time `json:"last_run_at"`
	LastError   string     `json:"last_error"`
	Address     string     `json:"address"`
	Reached     bool       `json:"reached"`
	Samples     int        `json:"samples"`
	FinalMs     *float64   `json:"final_ms"`
	FinalAvg    *float64   `json:"final_avg_ms"`
	FinalLoss   float64    `json:"final_loss"`
	State       string     `json:"state"`
	Diagnosis   string     `json:"diagnosis"`
	Hops        int        `json:"hops"`
	// Exit is the last of the organization's own devices the path goes through: where it leaves
	// the network.
	ExitID   string `json:"exit_device_id"`
	ExitName string `json:"exit_device"`
}

// RouteChange is the path settling on a different route.
type RouteChange struct {
	At  time.Time `json:"at"`
	Was []string  `json:"was"`
	Now []string  `json:"now"`
}

// Store reads and changes monitored paths.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

const targetColumns = `t.id::text, t.name, t.host, t.method, t.port, t.interval_s, t.max_hops, t.loss_warn::float8, t.latency_warn::float8, t.enabled, t.last_run_at, t.last_error, t.address,
	t.reached, t.samples, t.final_ms, t.final_avg_ms, t.final_loss, t.state, t.diagnosis, (SELECT count(*) FROM trace_hops h WHERE h.target_id = t.id),
	COALESCE((SELECT d.id::text FROM trace_hops h JOIN devices d ON d.id = device_with_address(h.ip) WHERE h.target_id = t.id ORDER BY h.hop DESC LIMIT 1), ''),
	COALESCE((SELECT COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) FROM trace_hops h JOIN devices d ON d.id = device_with_address(h.ip) WHERE h.target_id = t.id ORDER BY h.hop DESC LIMIT 1), '')`

func scanTarget(r pgx.CollectableRow) (Target, error) {
	var t Target
	err := r.Scan(&t.ID, &t.Name, &t.Host, &t.Method, &t.Port, &t.Interval, &t.MaxHops, &t.LossWarn, &t.LatencyWarn, &t.Enabled, &t.LastRun, &t.LastError, &t.Address, &t.Reached, &t.Samples, &t.FinalMs, &t.FinalAvg, &t.FinalLoss, &t.State, &t.Diagnosis, &t.Hops, &t.ExitID, &t.ExitName)
	return t, err
}

// List returns every path, in name order.
func (s *Store) List(ctx context.Context, tenantID string) ([]Target, error) {
	out := []Target{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+targetColumns+` FROM trace_targets t ORDER BY lower(t.name)`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanTarget)
		return err
	})
	return out, err
}

// Get returns one path.
func (s *Store) Get(ctx context.Context, tenantID, id string) (Target, []HopStat, []RouteChange, error) {
	var target Target
	hops := []HopStat{}
	changes := []RouteChange{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+targetColumns+` FROM trace_targets t WHERE t.id = $1`, id)
		if err != nil {
			return err
		}
		target, err = pgx.CollectExactlyOneRow(rows, scanTarget)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT hop, ip, name, sent, lost, last_ms, avg_ms, min_ms, max_ms FROM trace_hops WHERE target_id = $1 ORDER BY hop`, id)
		if err != nil {
			return err
		}
		hops, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (HopStat, error) {
			var h HopStat
			err := r.Scan(&h.Hop, &h.IP, &h.Name, &h.Sent, &h.Lost, &h.Last, &h.Avg, &h.Min, &h.Max)
			if h.Sent > 0 {
				h.Loss = float64(h.Lost) / float64(h.Sent) * 100
			}
			return h, err
		})
		if err != nil {
			return err
		}
		if len(hops) > 0 && target.Reached {
			hops[len(hops)-1].Final = true
		}
		rows, err = tx.Query(ctx, `SELECT at, was, now_is FROM trace_route_changes WHERE target_id = $1 ORDER BY at DESC LIMIT 50`, id)
		if err != nil {
			return err
		}
		changes, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (RouteChange, error) {
			var c RouteChange
			err := r.Scan(&c.At, &c.Was, &c.Now)
			return c, err
		})
		return err
	})
	return target, hops, changes, err
}

func validate(in *Target) error {
	in.Name, in.Host = strings.TrimSpace(in.Name), strings.TrimSpace(in.Host)
	if in.Host == "" {
		return auth.FormError("Enter the address or name to trace to.")
	}
	if addr, err := netip.ParseAddr(in.Host); err == nil {
		if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
			return auth.FormError("That address can't be traced to.")
		}
	} else if len(in.Host) > 253 || !hostPattern.MatchString(in.Host) {
		return auth.FormError("Enter an IP address or a name, such as 192.0.2.1 or example.com.")
	}
	if in.Name == "" {
		in.Name = in.Host
	}
	if len(in.Name) > 128 {
		return auth.FormError("The name is too long.")
	}
	if in.Method == "" {
		in.Method = "icmp"
	}
	if !slices.Contains([]string{"icmp", "udp", "tcp"}, in.Method) {
		return auth.FormError("Choose ICMP, UDP or TCP.")
	}
	if in.Port == 0 {
		in.Port = 443
	}
	if in.Port < 1 || in.Port > 65535 {
		return auth.FormError("A port is from 1 to 65535.")
	}
	if in.Interval == 0 {
		in.Interval = 10
	}
	if !slices.Contains([]int{5, 10, 30, 60, 300}, in.Interval) {
		return auth.FormError("Choose how often from the list.")
	}
	if in.MaxHops == 0 {
		in.MaxHops = 30
	}
	if in.MaxHops < 1 || in.MaxHops > 64 {
		return auth.FormError("Maximum hops is from 1 to 64.")
	}
	if in.LossWarn < 0 || in.LossWarn > 100 {
		return auth.FormError("The loss limit is a percentage from 0 to 100.")
	}
	if in.LatencyWarn < 0 {
		in.LatencyWarn = 0
	}
	return nil
}

func friendly(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return auth.FormError("There's already a path with that name.")
	}
	return err
}

// Save adds a path, or changes it when id is given. Saving forgets nothing but runs it again soon.
func (s *Store) Save(ctx context.Context, user auth.User, ip, id string, in Target) (string, error) {
	if err := validate(&in); err != nil {
		return "", err
	}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if id == "" {
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM trace_targets`).Scan(&count); err != nil {
				return err
			}
			if count >= maxTargets {
				return auth.FormError(fmt.Sprintf("You can monitor up to %d paths.", maxTargets))
			}
			if err := tx.QueryRow(ctx, `INSERT INTO trace_targets (tenant_id, name, host, method, port, interval_s, max_hops, loss_warn, latency_warn, enabled) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id::text`,
				user.TenantID, in.Name, in.Host, in.Method, in.Port, in.Interval, in.MaxHops, in.LossWarn, in.LatencyWarn, in.Enabled).Scan(&id); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE trace_targets SET name = $2, host = $3, method = $4, port = $5, interval_s = $6, max_hops = $7, loss_warn = $8, latency_warn = $9, enabled = $10, next_run_at = now() WHERE id = $1`,
				id, in.Name, in.Host, in.Method, in.Port, in.Interval, in.MaxHops, in.LossWarn, in.LatencyWarn, in.Enabled)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return ErrNotFound
			}
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "trace.save", in.Host, ip, map[string]any{"id": id, "method": in.Method})
	})
	return id, friendly(err)
}

// Delete removes a path.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var host string
		err := tx.QueryRow(ctx, `DELETE FROM trace_targets WHERE id = $1 RETURNING host`, id).Scan(&host)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "trace.delete", host, ip, map[string]any{"id": id})
	})
}

// RunNow makes a path due straight away.
func (s *Store) RunNow(ctx context.Context, tenantID, id string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE trace_targets SET next_run_at = now() WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// Writer saves samples to the metric store.
type Writer interface {
	Write(ctx context.Context, samples []metrics.Sample) error
}

// Names finds hops' names.
type Names interface {
	LookupAddr(ctx context.Context, addr string) ([]string, error)
}

type due struct {
	id, tenant, host, method string
	port, maxHops            int
	lossWarn, latencyWarn    float64
}

// memory is what a path remembers between rounds. It starts afresh after a restart.
type memory struct {
	rounds    []Round
	stable    []string
	candidate []string
	repeats   int
	// depth is how many hops the path had when it last reached the destination.
	depth int
}

// fill lists every hop the path is known to have. A round that lost its last few hops comes back
// shorter, but those packets were sent and lost, so they have to count.
func (m *memory) fill(round Round) Round {
	if round.Reached {
		m.depth = len(round.Probes)
		return round
	}
	probes := slices.Clone(round.Probes)
	for hop := len(probes) + 1; hop <= m.depth; hop++ {
		probes = append(probes, Probe{Hop: hop})
	}
	return Round{Probes: probes}
}

// reachedLately says whether the destination has answered recently. Losing one probe isn't unreachable.
func reachedLately(rounds []Round) bool {
	for _, r := range rounds[max(len(rounds)-reachRounds, 0):] {
		if r.Reached {
			return true
		}
	}
	return false
}

// Worker traces each path when it's due.
type Worker struct {
	pool   *pgxpool.Pool
	writer Writer
	tracer Tracer
	names  Names
	mu     sync.Mutex
	memory map[string]*memory
	cached map[string]cachedName
	free   chan struct{}
}

type cachedName struct {
	name string
	at   time.Time
}

// NewWorker creates a Worker.
func NewWorker(pool *pgxpool.Pool, writer Writer, tracer Tracer, names Names) *Worker {
	return &Worker{pool: pool, writer: writer, tracer: tracer, names: names, memory: map[string]*memory{}, cached: map[string]cachedName{}, free: make(chan struct{}, maxConcurrent)}
}

// Run traces paths until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var running sync.WaitGroup
	defer running.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			room := maxConcurrent - len(w.free)
			if room <= 0 {
				continue
			}
			list, err := w.claim(ctx, room, time.Now())
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("claim paths to trace", "error", err)
				}
				continue
			}
			for _, d := range list {
				w.free <- struct{}{}
				running.Add(1)
				go func() {
					defer running.Done()
					defer func() { <-w.free }()
					if err := w.RunOne(ctx, d, time.Now()); err != nil && ctx.Err() == nil {
						slog.Error("trace path", "path", d.id, "error", err)
					}
				}()
			}
		}
	}
}

// Tick runs what's due now and waits for it. Tests use it to go through rounds in order.
func (w *Worker) Tick(ctx context.Context, now time.Time) error {
	list, err := w.claim(ctx, maxConcurrent, now)
	if err != nil {
		return err
	}
	for _, d := range list {
		if err := w.RunOne(ctx, d, now); err != nil {
			return err
		}
	}
	return nil
}

// claim takes what's due. Several servers can run this, and each path goes to one of them.
func (w *Worker) claim(ctx context.Context, limit int, now time.Time) ([]due, error) {
	var out []due
	err := db.AsSystem(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE trace_targets t SET next_run_at = $1 + make_interval(secs => t.interval_s)
			WHERE t.id IN (SELECT c.id FROM trace_targets c JOIN tenants n ON n.id = c.tenant_id
				WHERE c.enabled AND c.next_run_at <= $1 AND n.suspended_at IS NULL ORDER BY c.next_run_at LIMIT $2 FOR UPDATE OF c SKIP LOCKED)
			RETURNING t.id::text, t.tenant_id::text, t.host, t.method, t.port, t.max_hops, t.loss_warn::float8, t.latency_warn::float8`, now, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
			var d due
			err := r.Scan(&d.id, &d.tenant, &d.host, &d.method, &d.port, &d.maxHops, &d.lossWarn, &d.latencyWarn)
			return d, err
		})
		return err
	})
	return out, err
}

// resolve finds the address to trace, held to the tenant's address policy when ctx has a tenant.
func resolve(ctx context.Context, host string) (netip.Addr, error) {
	addr, err := lookupTarget(ctx, host)
	if err != nil {
		return addr, err
	}
	if _, err := netguard.Target(ctx, addr.String()); err != nil {
		return netip.Addr{}, err
	}
	return addr, nil
}

func lookupTarget(ctx context.Context, host string) (netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap(), nil
	}
	lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(lookup, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("no address")
	}
	// IPv4 first, because that's what most networks can actually carry.
	for _, a := range addrs {
		if a.Unmap().Is4() {
			return a.Unmap(), nil
		}
	}
	return addrs[0], nil
}

// RunOne does one round for a path and saves it.
func (w *Worker) RunOne(ctx context.Context, d due, now time.Time) error {
	target, err := resolve(netguard.ForTenant(ctx, d.tenant), d.host)
	if err != nil {
		return w.saveFailure(ctx, d, "The name "+d.host+" doesn't resolve.", now)
	}
	round, err := w.tracer.Round(ctx, target, d.method, d.port, d.maxHops)
	if err != nil {
		if errors.Is(err, ErrNotPermitted) {
			return w.saveFailure(ctx, d, "This server isn't allowed to send trace packets.", now)
		}
		slog.Warn("trace round failed", "path", d.id, "error", err)
		return w.saveFailure(ctx, d, "The trace couldn't be sent. This server may have no route to that address.", now)
	}
	return w.saveRound(ctx, d, target, round, now)
}

func (w *Worker) saveFailure(ctx context.Context, d due, message string, now time.Time) error {
	return db.InTenant(ctx, w.pool, d.tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE trace_targets SET last_run_at = $2, last_error = $3, state = 'error', diagnosis = $3 WHERE id = $1`, d.id, now, message)
		return err
	})
}

// Stats works out each hop's numbers over some rounds.
func Stats(rounds []Round, names map[string]string) []HopStat {
	// Only as far as the path goes now, not where an old route once went.
	deepest := 0
	if len(rounds) > 0 {
		deepest = len(rounds[len(rounds)-1].Probes)
	}
	out := make([]HopStat, 0, deepest)
	for hop := 1; hop <= deepest; hop++ {
		h := HopStat{Hop: hop}
		total := 0.0
		answered := 0
		for _, r := range rounds {
			if hop > len(r.Probes) {
				continue
			}
			p := r.Probes[hop-1]
			h.Sent++
			if !p.Answered {
				h.Lost++
				h.Last = nil
				continue
			}
			ms := float64(p.RTT.Microseconds()) / 1000
			last := ms
			h.Last = &last
			h.IP = p.Address.String()
			total += ms
			answered++
			if h.Min == nil || ms < *h.Min {
				v := ms
				h.Min = &v
			}
			if h.Max == nil || ms > *h.Max {
				v := ms
				h.Max = &v
			}
		}
		if answered > 0 {
			avg := total / float64(answered)
			h.Avg = &avg
		}
		if h.Sent > 0 {
			h.Loss = float64(h.Lost) / float64(h.Sent) * 100
		}
		h.Name = names[h.IP]
		out = append(out, h)
	}
	return out
}

func pathOf(r Round) []string {
	out := make([]string, 0, len(r.Probes))
	for _, p := range r.Probes {
		if p.Answered {
			out = append(out, p.Address.String())
		} else {
			out = append(out, "*")
		}
	}
	return out
}

// samePath treats a silent hop as agreeing with anything: a lost probe isn't a new route.
func samePath(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && a[i] != "*" && b[i] != "*" {
			return false
		}
	}
	return true
}

// noteRoute reports a route change once a different path has held for a few rounds, so that a network
// that balances traffic across several routes doesn't report a change every time.
func (m *memory) noteRoute(path []string) (was []string, changed bool) {
	if m.stable == nil {
		m.candidate = path
		m.repeats++
		if m.repeats >= stableRounds {
			m.stable = path
			m.repeats = 0
		}
		return nil, false
	}
	if samePath(m.stable, path) {
		m.repeats = 0
		m.candidate = nil
		return nil, false
	}
	if m.candidate != nil && samePath(m.candidate, path) {
		m.repeats++
	} else {
		m.candidate = path
		m.repeats = 1
	}
	if m.repeats >= stableRounds {
		was = m.stable
		m.stable = path
		m.candidate = nil
		m.repeats = 0
		return was, true
	}
	return nil, false
}

func (w *Worker) nameOf(ctx context.Context, ip string, now time.Time) string {
	w.mu.Lock()
	entry, known := w.cached[ip]
	w.mu.Unlock()
	if known && now.Sub(entry.at) < nameFor {
		return entry.name
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	name := ""
	if found, err := w.names.LookupAddr(lookup, ip); err == nil && len(found) > 0 {
		name = strings.TrimSuffix(found[0], ".")
		if strings.EqualFold(name, "_gateway") {
			name = ""
		}
	}
	w.mu.Lock()
	w.cached[ip] = cachedName{name, now}
	w.mu.Unlock()
	return name
}

func (w *Worker) saveRound(ctx context.Context, d due, address netip.Addr, round Round, now time.Time) error {
	w.mu.Lock()
	m := w.memory[d.id]
	if m == nil {
		m = &memory{}
		w.memory[d.id] = m
	}
	round = m.fill(round)
	m.rounds = append(m.rounds, round)
	if len(m.rounds) > ringRounds {
		m.rounds = m.rounds[len(m.rounds)-ringRounds:]
	}
	rounds := slices.Clone(m.rounds)
	path := pathOf(round)
	was, changed := m.noteRoute(path)
	w.mu.Unlock()

	names := map[string]string{}
	for _, p := range round.Probes {
		if p.Answered {
			names[p.Address.String()] = w.nameOf(ctx, p.Address.String(), now)
		}
	}
	stats := Stats(rounds, names)
	reached := reachedLately(rounds)
	diagnosis := Diagnose(stats, reached, d.lossWarn, d.latencyWarn)
	var finalMs, finalAvg *float64
	finalLoss := 0.0
	samples := 0
	if len(stats) > 0 {
		end := stats[len(stats)-1]
		finalMs, finalAvg, finalLoss, samples = end.Last, end.Avg, end.Loss, end.Sent
	}
	err := db.InTenant(ctx, w.pool, d.tenant, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE trace_targets SET last_run_at = $2, last_error = '', address = $3, reached = $4, samples = $5, final_ms = $6, final_avg_ms = $7, final_loss = $8, state = $9, diagnosis = $10 WHERE id = $1`,
			d.id, now, address.String(), reached, samples, finalMs, finalAvg, finalLoss, diagnosis.State, diagnosis.Summary)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // Deleted while it was running.
		}
		batch := &pgx.Batch{}
		for _, h := range stats {
			batch.Queue(`INSERT INTO trace_hops (target_id, tenant_id, hop, ip, name, sent, lost, last_ms, avg_ms, min_ms, max_ms) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				ON CONFLICT (target_id, hop) DO UPDATE SET ip = CASE WHEN EXCLUDED.ip = '' THEN trace_hops.ip ELSE EXCLUDED.ip END, name = CASE WHEN EXCLUDED.ip = '' THEN trace_hops.name ELSE EXCLUDED.name END,
					sent = EXCLUDED.sent, lost = EXCLUDED.lost, last_ms = EXCLUDED.last_ms, avg_ms = EXCLUDED.avg_ms, min_ms = EXCLUDED.min_ms, max_ms = EXCLUDED.max_ms`,
				d.id, d.tenant, h.Hop, h.IP, h.Name, h.Sent, h.Lost, h.Last, h.Avg, h.Min, h.Max)
		}
		batch.Queue(`DELETE FROM trace_hops WHERE target_id = $1 AND hop > $2`, d.id, len(stats))
		if changed {
			batch.Queue(`INSERT INTO trace_route_changes (target_id, tenant_id, at, was, now_is) VALUES ($1, $2, $3, $4, $5)`, d.id, d.tenant, now, was, path)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
	if err != nil {
		return err
	}
	return w.writeSamples(ctx, d, round, now)
}

func (w *Worker) writeSamples(ctx context.Context, d due, round Round, now time.Time) error {
	samples := make([]metrics.Sample, 0, len(round.Probes)*2+2)
	lost := func(p Probe) float64 {
		if p.Answered {
			return 0
		}
		return 1
	}
	for _, p := range round.Probes {
		labels := map[string]string{"tenant": d.tenant, "target": d.id, "hop": strconv.Itoa(p.Hop)}
		samples = append(samples, metrics.Sample{Name: "nocone_trace_lost", Labels: labels, Value: lost(p), At: now})
		if p.Answered {
			samples = append(samples, metrics.Sample{Name: "nocone_trace_rtt_ms", Labels: labels, Value: float64(p.RTT.Microseconds()) / 1000, At: now})
		}
	}
	if len(round.Probes) > 0 {
		end := round.Probes[len(round.Probes)-1]
		labels := map[string]string{"tenant": d.tenant, "target": d.id}
		if round.Reached {
			samples = append(samples, metrics.Sample{Name: "nocone_trace_final_lost", Labels: labels, Value: 0, At: now}, metrics.Sample{Name: "nocone_trace_final_ms", Labels: labels, Value: float64(end.RTT.Microseconds()) / 1000, At: now})
		} else {
			samples = append(samples, metrics.Sample{Name: "nocone_trace_final_lost", Labels: labels, Value: 1, At: now})
		}
	}
	return w.writer.Write(ctx, samples)
}

// Once traces a host a few times, without saving anything, for looking at a path right now.
func Once(ctx context.Context, tracer Tracer, names Names, in Target, rounds int) ([]HopStat, Diagnosis, string, error) {
	if err := validate(&in); err != nil {
		return nil, Diagnosis{}, "", err
	}
	target, err := resolve(ctx, in.Host)
	if err != nil {
		return nil, Diagnosis{}, "", auth.FormError("The name " + in.Host + " doesn't resolve.")
	}
	collected := make([]Round, 0, rounds)
	for range rounds {
		round, err := tracer.Round(ctx, target, in.Method, in.Port, in.MaxHops)
		if err != nil {
			if errors.Is(err, ErrNotPermitted) {
				return nil, Diagnosis{}, "", auth.FormError("This server isn't allowed to send trace packets.")
			}
			return nil, Diagnosis{}, "", auth.FormError("The trace couldn't be sent. This server may have no route to that address.")
		}
		collected = append(collected, round)
	}
	found := map[string]string{}
	for _, r := range collected {
		for _, p := range r.Probes {
			ip := p.Address.String()
			if _, seen := found[ip]; !seen && p.Answered {
				lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
				if list, err := names.LookupAddr(lookup, ip); err == nil && len(list) > 0 && !strings.EqualFold(strings.TrimSuffix(list[0], "."), "_gateway") {
					found[ip] = strings.TrimSuffix(list[0], ".")
				} else {
					found[ip] = ""
				}
				cancel()
			}
		}
	}
	stats := Stats(collected, found)
	reached := reachedLately(collected)
	if len(stats) > 0 && reached {
		stats[len(stats)-1].Final = true
	}
	diagnosis := Diagnose(stats, reached, in.LossWarn, in.LatencyWarn)
	if diagnosis.State == "waiting" {
		diagnosis = Diagnosis{State: "ok", Summary: fmt.Sprintf("Traced %d times. Add it as a monitored path to see how it behaves over time.", rounds), Ignored: []int{}}
	}
	return stats, diagnosis, target.String(), nil
}

package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

const (
	settingsCheck  = 10 * time.Second
	keepKnownCheck = 30 * time.Second
	// DefaultSyslogDays is how long syslog is kept when a tenant hasn't chosen.
	DefaultSyslogDays = 30
	maxIgnoredSources = 20
)

// ListenerSettings says which syslog listeners should run, on this installation.
type ListenerSettings struct {
	UDPEnabled bool `json:"udp_enabled"`
	UDPPort    int  `json:"udp_port"`
	TCPEnabled bool `json:"tcp_enabled"`
	TCPPort    int  `json:"tcp_port"`
}

// Validate reports the first problem, in words fit for a form.
func (l ListenerSettings) Validate() error {
	if l.UDPPort < 1 || l.UDPPort > 65535 || l.TCPPort < 1 || l.TCPPort > 65535 {
		return errors.New("ports must be between 1 and 65535")
	}
	return nil
}

// GetListenerSettings reads what's been chosen.
func GetListenerSettings(ctx context.Context, pool *pgxpool.Pool) (ListenerSettings, error) {
	var s ListenerSettings
	err := pool.QueryRow(ctx, `SELECT syslog_udp_enabled, syslog_udp_port, syslog_tcp_enabled, syslog_tcp_port FROM installation_settings`).
		Scan(&s.UDPEnabled, &s.UDPPort, &s.TCPEnabled, &s.TCPPort)
	return s, err
}

// SaveListenerSettings records a choice. Running servers pick it up within seconds.
func SaveListenerSettings(ctx context.Context, pool *pgxpool.Pool, s ListenerSettings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `UPDATE installation_settings SET syslog_udp_enabled = $1, syslog_udp_port = $2, syslog_tcp_enabled = $3, syslog_tcp_port = $4, updated_at = now()`,
		s.UDPEnabled, s.UDPPort, s.TCPEnabled, s.TCPPort)
	return err
}

// ListenerState is what one listener is actually doing on this server.
type ListenerState struct {
	Listening bool   `json:"listening"`
	Port      int    `json:"port"`
	Error     string `json:"error"`
	// Fixed means the server's configuration sets this listener, which overrides the settings page.
	Fixed bool `json:"fixed"`
}

// IgnoredSource is an address that sent syslog without being a known device.
type IgnoredSource struct {
	Address  string    `json:"address"`
	Messages int64     `json:"messages"`
	LastSeen time.Time `json:"last_seen"`
}

// ListenerStatus reports on this server's listeners.
type ListenerStatus struct {
	UDP      ListenerState   `json:"udp"`
	TCP      ListenerState   `json:"tcp"`
	Received int64           `json:"received"`
	Unknown  int64           `json:"unknown"`
	Filtered int64           `json:"filtered"`
	Dropped  int64           `json:"dropped"`
	Ignored  []IgnoredSource `json:"ignored"`
}

type running struct {
	port   int
	cancel context.CancelFunc
	err    string
	alive  bool
}

// Manager keeps the syslog listeners matching the settings, without a restart. A listener set in
// the server's configuration stays as it is.
type Manager struct {
	pool     *pgxpool.Pool
	syslog   *Syslog
	fixedUDP string
	fixedTCP string

	mu  sync.Mutex
	udp *running
	tcp *running
}

// NewManager creates a Manager. fixedUDP and fixedTCP are addresses from the configuration, if any.
func NewManager(pool *pgxpool.Pool, syslog *Syslog, fixedUDP, fixedTCP string) *Manager {
	return &Manager{pool: pool, syslog: syslog, fixedUDP: fixedUDP, fixedTCP: fixedTCP}
}

// Run applies the settings until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	m.apply(ctx)
	settings := time.NewTicker(settingsCheck)
	defer settings.Stop()
	known := time.NewTicker(keepKnownCheck)
	defer known.Stop()
	m.refreshKeep(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-settings.C:
			m.apply(ctx)
		case <-known.C:
			m.refreshKeep(ctx)
		}
	}
}

func (m *Manager) refreshKeep(ctx context.Context) {
	rows, err := m.pool.Query(ctx, `SELECT id::text, syslog_keep_severity FROM tenants`)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("read syslog settings", "error", err)
		}
		return
	}
	defer rows.Close()
	keep := map[string]int{}
	for rows.Next() {
		var id string
		var severity int
		if err := rows.Scan(&id, &severity); err != nil {
			return
		}
		keep[id] = severity
	}
	if rows.Err() == nil {
		m.syslog.setKeep(keep)
	}
}

func (m *Manager) apply(ctx context.Context) {
	wanted, err := GetListenerSettings(ctx, m.pool)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("read syslog settings", "error", err)
		}
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fixedUDP == "" {
		m.udp = m.reconcile(ctx, m.udp, wanted.UDPEnabled, wanted.UDPPort, func(c context.Context, addr string) error { return m.syslog.ServeUDP(c, addr) })
	}
	if m.fixedTCP == "" {
		m.tcp = m.reconcile(ctx, m.tcp, wanted.TCPEnabled, wanted.TCPPort, func(c context.Context, addr string) error { return m.syslog.ServeTCP(c, addr, nil) })
	}
}

// reconcile starts, stops or moves one listener. One that failed is tried again at the next check,
// because a port someone else held may have come free.
func (m *Manager) reconcile(ctx context.Context, cur *running, enabled bool, port int, serve func(context.Context, string) error) *running {
	if cur != nil && cur.alive && enabled && cur.port == port {
		return cur
	}
	if cur != nil && cur.cancel != nil {
		cur.cancel()
	}
	if !enabled {
		return nil
	}
	child, cancel := context.WithCancel(ctx)
	next := &running{port: port, cancel: cancel, alive: true}
	go func() {
		err := serve(child, ":"+strconv.Itoa(port))
		m.mu.Lock()
		defer m.mu.Unlock()
		next.alive = false
		if err != nil && child.Err() == nil {
			next.err = err.Error()
			slog.Error("syslog listener stopped", "port", port, "error", err)
		}
	}()
	return next
}

// Status reports what this server is doing right now.
func (m *Manager) Status() ListenerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := func(r *running, fixed string) ListenerState {
		if fixed != "" {
			port := 0
			for i := len(fixed) - 1; i >= 0; i-- {
				if fixed[i] == ':' {
					port, _ = strconv.Atoi(fixed[i+1:])
					break
				}
			}
			return ListenerState{Listening: true, Port: port, Fixed: true}
		}
		if r == nil {
			return ListenerState{}
		}
		return ListenerState{Listening: r.alive, Port: r.port, Error: r.err}
	}
	return ListenerStatus{
		UDP:      state(m.udp, m.fixedUDP),
		TCP:      state(m.tcp, m.fixedTCP),
		Received: m.syslog.Received.Load(),
		Unknown:  m.syslog.Unknown.Load(),
		Filtered: m.syslog.Filtered.Load(),
		Dropped:  m.syslog.Dropped.Load(),
		Ignored:  m.syslog.ignoredSources(),
	}
}

// setKeep gives the receiver each tenant's choice of what to keep.
func (s *Syslog) setKeep(keep map[string]int) {
	s.keepMu.Lock()
	s.keep = keep
	s.keepMu.Unlock()
}

func (s *Syslog) keeps(tenantID string, severity int) bool {
	s.keepMu.RLock()
	defer s.keepMu.RUnlock()
	limit, chosen := s.keep[tenantID]
	return !chosen || severity <= limit
}

// noteIgnored remembers addresses that aren't devices, so that someone setting up can see why their
// messages don't appear. The list has a limit, because anyone can send from any address.
func (s *Syslog) noteIgnored(address string, now time.Time) {
	s.ignoredMu.Lock()
	defer s.ignoredMu.Unlock()
	if s.ignored == nil {
		s.ignored = map[string]*IgnoredSource{}
	}
	entry := s.ignored[address]
	if entry == nil {
		if len(s.ignored) >= maxIgnoredSources {
			var oldest string
			for key, e := range s.ignored {
				if oldest == "" || e.LastSeen.Before(s.ignored[oldest].LastSeen) {
					oldest = key
				}
			}
			delete(s.ignored, oldest)
		}
		entry = &IgnoredSource{Address: address}
		s.ignored[address] = entry
	}
	entry.Messages++
	entry.LastSeen = now
}

func (s *Syslog) ignoredSources() []IgnoredSource {
	s.ignoredMu.Lock()
	defer s.ignoredMu.Unlock()
	out := make([]IgnoredSource, 0, len(s.ignored))
	for _, e := range s.ignored {
		out = append(out, *e)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].LastSeen.After(out[b].LastSeen) })
	return out
}

// PruneSyslog applies each tenant's retention, and drops whole days nobody needs any more.
func PruneSyslog(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	var longest int
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(COALESCE(syslog_retention_days, $1)), $1) FROM tenants`, DefaultSyslogDays).Scan(&longest); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			DELETE FROM syslog_messages m USING tenants t
			WHERE t.id = m.tenant_id AND m.at < $1::timestamptz - make_interval(days => COALESCE(t.syslog_retention_days, $2))`, now, DefaultSyslogDays)
		return err
	})
	if err != nil {
		return fmt.Errorf("prune syslog: %w", err)
	}
	return DropOldPartitions(ctx, pool, time.Duration(longest)*24*time.Hour, now)
}

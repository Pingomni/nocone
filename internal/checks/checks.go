// Package checks tests network services from NOCOne: web, TCP, DNS, ping and certificate expiry.
package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/poller"
)

const (
	defaultTimeout = 10
	// defaultCertDays is how soon before expiry a certificate check starts failing, unless set.
	defaultCertDays = 21
	// keepResults is how long each run is kept, for uptime, the graph and the list of outages.
	keepResults = 30 * 24 * time.Hour
	// maxBody is how much of a page is read to look for text in it.
	maxBody = 1 << 20
)

// Check is a configured service check.
type Check struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Target      string     `json:"target"`
	IntervalS   int        `json:"interval_s"`
	Expect      string     `json:"expect"`
	Status      string     `json:"status"`
	Detail      string     `json:"detail"`
	LatencyMs   *float32   `json:"latency_ms"`
	CertExpires *time.Time `json:"cert_expires"`
	LastRunAt   *time.Time `json:"last_run_at"`
	// Enabled is false for a check that's paused: it doesn't run or alert.
	Enabled bool `json:"enabled"`
	// FailAfter is how many runs in a row must fail before the check counts as failing.
	FailAfter int `json:"fail_after"`
	TimeoutS  int `json:"timeout_s"`
	// Contains is text a web page must hold.
	Contains string `json:"contains"`
	// Insecure accepts a certificate no public authority signed, as internal services often have.
	Insecure bool `json:"insecure"`
	// CertDays is how many days before a certificate ends the check starts failing.
	CertDays int `json:"cert_days"`
	// Fails is how many runs in a row have failed.
	Fails       int        `json:"fails"`
	StatusSince *time.Time `json:"status_since"`
	// Uptime is the share of the last day's runs that passed, as a percentage.
	Uptime *float64 `json:"uptime_24h"`
	// FollowRedirects makes a website check go where the site sends it, and judge that page.
	FollowRedirects bool `json:"follow_redirects"`
	// SlowMs fails a website check that takes longer than this. Zero sets no limit.
	SlowMs int `json:"slow_ms"`
	// NotContains is text a web page must not hold, such as an error message.
	NotContains string `json:"not_contains"`
	// CertWarnDays is how early the page starts saying a certificate ends soon, before it alerts.
	CertWarnDays int `json:"cert_warn_days"`
	// Info is what the last run found: a WebInfo for a website or certificate check.
	Info          json.RawMessage `json:"info"`
	CertChangedAt *time.Time      `json:"cert_changed_at"`
}

// Validate checks the settings, with messages fit for a form.
func (c *Check) Validate() error {
	c.Name, c.Target = strings.TrimSpace(c.Name), strings.TrimSpace(c.Target)
	if c.Name == "" || len(c.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if c.IntervalS == 0 {
		c.IntervalS = 60
	}
	if c.IntervalS < 10 || c.IntervalS > 86400 {
		return auth.FormError("The interval must be between 10 and 86400 seconds.")
	}
	if c.FailAfter == 0 {
		c.FailAfter = 1
	}
	if c.TimeoutS == 0 {
		c.TimeoutS = defaultTimeout
	}
	if c.CertDays == 0 {
		c.CertDays = defaultCertDays
	}
	if c.CertWarnDays == 0 {
		c.CertWarnDays = max(30, c.CertDays)
	}
	c.Contains, c.NotContains, c.Expect = strings.TrimSpace(c.Contains), strings.TrimSpace(c.NotContains), strings.TrimSpace(c.Expect)
	switch {
	case c.SlowMs < 0 || c.SlowMs > 60000:
		return auth.FormError("The slowest answer allowed must be between 1 and 60000 ms, or empty for no limit.")
	case c.SlowMs > 0 && c.SlowMs >= c.TimeoutS*1000:
		return auth.FormError("The slowest answer allowed must be shorter than the time to give up after.")
	case c.CertWarnDays < c.CertDays || c.CertWarnDays > 365:
		return auth.FormError("The early warning must come before the alert, and within 365 days.")
	case len(c.NotContains) > 200:
		return auth.FormError("The text to look for is too long.")
	case c.Kind == "http" && !validStatuses(c.Expect):
		return auth.FormError("Enter the statuses to accept as numbers, such as 200, 301 or 2xx.")
	case c.FailAfter < 1 || c.FailAfter > 10:
		return auth.FormError("Alert after between 1 and 10 failures in a row.")
	case c.TimeoutS < 1 || c.TimeoutS > 60:
		return auth.FormError("The time limit must be between 1 and 60 seconds.")
	case c.TimeoutS >= c.IntervalS:
		return auth.FormError("The time limit must be shorter than the interval.")
	case c.CertDays < 1 || c.CertDays > 365:
		return auth.FormError("Warn between 1 and 365 days before a certificate ends.")
	case len(c.Contains) > 200:
		return auth.FormError("The text to look for is too long.")
	}
	if c.Kind != "http" {
		c.Contains, c.NotContains, c.SlowMs, c.FollowRedirects = "", "", 0, false
	}
	if c.Kind != "http" && c.Kind != "tls" {
		c.Insecure = false
	}
	switch c.Kind {
	case "http":
		u, err := url.Parse(c.Target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return auth.FormError("Enter a full address starting with https://.")
		}
		if netguard.CheckHost(u.Hostname()) != nil {
			return auth.FormError("That address belongs to this server's own network and can't be checked.")
		}
	case "tcp", "tls":
		host, _, err := net.SplitHostPort(c.Target)
		if err != nil {
			return auth.FormError("Enter a host and port, such as example.com:443.")
		}
		if netguard.CheckHost(host) != nil {
			return auth.FormError("That address belongs to this server's own network and can't be checked.")
		}
	case "ping":
		if c.Target == "" || strings.ContainsAny(c.Target, " /:") && net.ParseIP(c.Target) == nil {
			return auth.FormError("Enter an address or name to ping, such as 192.0.2.10.")
		}
		if netguard.CheckHost(c.Target) != nil {
			return auth.FormError("That address belongs to this server's own network and can't be checked.")
		}
	case "dns":
		if c.Target == "" || strings.ContainsAny(c.Target, " /") {
			return auth.FormError("Enter a name to look up, such as example.com.")
		}
		if netguard.CheckHost(c.Target) != nil {
			return auth.FormError("That name belongs to this server's own network and can't be checked.")
		}
	default:
		return auth.FormError("Choose a check type.")
	}
	return nil
}

// Result is the outcome of running a check once.
type Result struct {
	OK          bool
	Detail      string
	Latency     time.Duration
	CertExpires *time.Time
	// Web is what a website or certificate check found, whether it passed or not.
	Web *WebInfo
}

// Run performs a check. The client doesn't follow redirects, because a redirect to somewhere
// broken would otherwise read as this service being broken.
func Run(ctx context.Context, c Check) Result {
	timeout := time.Duration(c.TimeoutS) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeout * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var r Result
	switch c.Kind {
	case "ping":
		ping := poller.Ping(ctx, c.Target)
		switch {
		case !ping.Up:
			r = Result{Detail: "No answer to ping"}
		case ping.Measured && ping.Loss > 0:
			r = Result{OK: true, Detail: fmt.Sprintf("Answers, with %.0f%% of pings lost", ping.Loss)}
		default:
			r = Result{OK: true, Detail: "Answers ping"}
		}
		r.Latency = ping.Avg
		if r.Latency == 0 {
			r.Latency = time.Since(start)
		}
		return r
	case "http":
		r = runWeb(ctx, c, time.Now())
	case "tcp":
		conn, err := netguard.Dialer(timeout).DialContext(ctx, "tcp", c.Target)
		if err != nil {
			r = Result{Detail: shortError(err)}
			break
		}
		conn.Close()
		r = Result{OK: true, Detail: "Port is open"}
	case "tls":
		r = runCert(ctx, c, time.Now())
	case "dns":
		addrs, err := net.DefaultResolver.LookupHost(ctx, c.Target)
		switch {
		case err == nil && internalAnswer(addrs):
			// The answer comes from this server's resolver, so an internal one isn't shown.
			r = Result{Detail: "Resolves to an address on this server's own network"}
		case err != nil:
			r = Result{Detail: shortError(err)}
		case c.Expect != "" && !containsString(addrs, c.Expect):
			r = Result{Detail: "Resolves to " + strings.Join(addrs, ", ") + ", expected " + c.Expect}
		default:
			r = Result{OK: true, Detail: strings.Join(addrs, ", ")}
		}
	default:
		r = Result{Detail: "Unknown check type"}
	}
	r.Latency = time.Since(start)
	return r
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func shortError(err error) string {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Timed out"
	case errors.As(err, &dnsErr):
		return "Name doesn't resolve"
	case errors.As(err, &opErr):
		return "Connection failed: " + opErr.Err.Error()
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return shortError(urlErr.Err)
	}
	return err.Error()
}

// Service schedules checks and stores them.
type Service struct {
	pool *pgxpool.Pool
}

// NewService creates a Service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Run executes due checks every 5 seconds until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var pruned time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Since(pruned) > time.Hour {
				pruned = time.Now()
				if err := s.prune(ctx); err != nil && ctx.Err() == nil {
					slog.Error("drop old check results", "error", err)
				}
			}
			if err := s.RunDue(ctx); err != nil && ctx.Err() == nil {
				slog.Error("run service checks", "error", err)
			}
		}
	}
}

// RunDue claims and runs what's due.
func (s *Service) RunDue(ctx context.Context) error {
	type job struct {
		Check
		tenantID string
	}
	var jobs []job
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (SELECT id FROM service_checks WHERE enabled AND next_run_at <= now() AND `+db.TenantActive+` ORDER BY next_run_at LIMIT 200 FOR UPDATE SKIP LOCKED)
			UPDATE service_checks c SET next_run_at = now() + make_interval(secs => c.interval_s)
			FROM due WHERE c.id = due.id RETURNING c.id::text, c.tenant_id::text, c.kind, c.target, c.expect, c.timeout_s, c.contains, c.insecure, c.cert_days, c.follow_redirects, c.slow_ms, c.not_contains`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(&j.ID, &j.tenantID, &j.Kind, &j.Target, &j.Expect, &j.TimeoutS, &j.Contains, &j.Insecure, &j.CertDays, &j.FollowRedirects, &j.SlowMs, &j.NotContains); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 32)
	for _, j := range jobs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			r := Run(netguard.ForTenant(ctx, j.tenantID), j.Check)
			err := s.store(ctx, j.tenantID, j.ID, r)
			if err != nil && ctx.Err() == nil {
				slog.Error("store check result", "check", j.ID, "error", err)
			}
		}()
	}
	wg.Wait()
	return nil
}

// store keeps one run's result. A check only counts as failing once enough runs in a row have
// failed, so that one lost packet doesn't raise an alert.
func (s *Service) store(ctx context.Context, tenantID, id string, r Result) error {
	ms := float32(r.Latency.Microseconds()) / 1000
	info, fingerprint := []byte("{}"), ""
	if r.Web != nil {
		if raw, err := json.Marshal(r.Web); err == nil {
			info = raw
		}
		if r.Web.Cert != nil {
			fingerprint = r.Web.Cert.Fingerprint
		}
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			WITH now_is AS (
				SELECT id, status AS was, CASE WHEN $2 THEN 'ok' WHEN fails + 1 >= fail_after THEN 'failed' WHEN status = 'unknown' THEN 'ok' ELSE status END AS becomes
				FROM service_checks WHERE id = $1)
			UPDATE service_checks c SET status = n.becomes, detail = $3, latency_ms = $4, cert_expires = COALESCE($5, cert_expires), last_run_at = now(),
				fails = CASE WHEN $2 THEN 0 ELSE c.fails + 1 END,
				status_since = CASE WHEN n.becomes <> n.was OR c.status_since IS NULL THEN now() ELSE c.status_since END,
				info = $6,
				-- A different certificate than last time means it was renewed or replaced.
				cert_changed_at = CASE WHEN $7 <> '' AND c.cert_fingerprint <> '' AND c.cert_fingerprint <> $7 THEN now() ELSE c.cert_changed_at END,
				cert_fingerprint = CASE WHEN $7 <> '' THEN $7 ELSE c.cert_fingerprint END
			FROM now_is n WHERE c.id = n.id`, id, r.OK, r.Detail, ms, r.CertExpires, info, fingerprint)
		if err != nil || tag.RowsAffected() == 0 {
			return err // deleted while it ran
		}
		_, err = tx.Exec(ctx, `INSERT INTO service_check_results (tenant_id, check_id, ok, latency_ms, detail) VALUES ($1, $2, $3, $4, $5)`, tenantID, id, r.OK, ms, r.Detail)
		return err
	})
}

func (s *Service) prune(ctx context.Context) error {
	return db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM service_check_results WHERE at < $1`, time.Now().Add(-keepResults))
		return err
	})
}

const checkColumns = `c.id::text, c.name, c.kind, c.target, c.interval_s, c.expect, c.status, c.detail, c.latency_ms, c.cert_expires, c.last_run_at,
	c.enabled, c.fail_after, c.timeout_s, c.contains, c.insecure, c.cert_days, c.fails, c.status_since,
	c.follow_redirects, c.slow_ms, c.not_contains, c.cert_warn_days, c.info, c.cert_changed_at,
	(SELECT 100.0 * count(*) FILTER (WHERE r.ok) / NULLIF(count(*), 0) FROM service_check_results r WHERE r.check_id = c.id AND r.at > now() - interval '1 day')::float8`

func scanCheck(row pgx.Row) (Check, error) {
	var c Check
	err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.Target, &c.IntervalS, &c.Expect, &c.Status, &c.Detail, &c.LatencyMs, &c.CertExpires, &c.LastRunAt,
		&c.Enabled, &c.FailAfter, &c.TimeoutS, &c.Contains, &c.Insecure, &c.CertDays, &c.Fails, &c.StatusSince,
		&c.FollowRedirects, &c.SlowMs, &c.NotContains, &c.CertWarnDays, &c.Info, &c.CertChangedAt, &c.Uptime)
	return c, err
}

// List returns a tenant's checks, with failures first.
func (s *Service) List(ctx context.Context, tenantID string) ([]Check, error) {
	out := []Check{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+checkColumns+` FROM service_checks c ORDER BY c.enabled DESC, c.status = 'failed' DESC, lower(c.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCheck(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// Create adds a check.
func (s *Service) Create(ctx context.Context, user auth.User, ip string, c Check) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := alreadyChecked(ctx, tx, c, ""); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO service_checks (tenant_id, name, kind, target, interval_s, expect, fail_after, timeout_s, contains, insecure, cert_days, follow_redirects, slow_ms, not_contains, cert_warn_days)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
			user.TenantID, c.Name, c.Kind, c.Target, c.IntervalS, c.Expect, c.FailAfter, c.TimeoutS, c.Contains, c.Insecure, c.CertDays, c.FollowRedirects, c.SlowMs, c.NotContains, c.CertWarnDays)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return auth.FormError("Couldn't save that check.")
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "check.create", c.Name, ip, map[string]any{"kind": c.Kind, "target": c.Target})
	})
}

// ErrNotFound means the tenant has no such check.
var ErrNotFound = errors.New("check not found")

// alreadyChecked refuses a check that would watch what another already does: the same address, or
// the certificate of a site a website check covers. One entry for each thing keeps the list honest.
func alreadyChecked(ctx context.Context, tx pgx.Tx, c Check, selfID string) error {
	rows, err := tx.Query(ctx, `SELECT id::text, name, kind, target FROM service_checks WHERE kind IN ('http', 'tls') OR kind = $1`, c.Kind)
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Check, error) {
		var o Check
		return o, r.Scan(&o.ID, &o.Name, &o.Kind, &o.Target)
	})
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == selfID {
			continue
		}
		if o.Kind == c.Kind && sameTarget(o) == sameTarget(c) {
			return auth.FormError("The check \"" + o.Name + "\" already watches this address.")
		}
		if hp := hostPort(c); hp != "" && hp == hostPort(o) {
			switch {
			case c.Kind == "tls" && o.Kind == "http":
				return auth.FormError("The website check \"" + o.Name + "\" already watches this certificate, so a second check isn't needed.")
			case c.Kind == "http" && o.Kind == "tls":
				return auth.FormError("This website check will watch the certificate too. Delete the certificate check \"" + o.Name + "\" first, so it isn't watched twice.")
			}
		}
	}
	return nil
}

// Update changes a check's settings. It runs again straight away, so the change shows.
func (s *Service) Update(ctx context.Context, user auth.User, ip, id string, c Check) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE service_checks SET name = $2, kind = $3, target = $4, interval_s = $5, expect = $6, fail_after = $7, timeout_s = $8, contains = $9, insecure = $10, cert_days = $11,
				follow_redirects = $12, slow_ms = $13, not_contains = $14, cert_warn_days = $15,
				next_run_at = now(), fails = 0, cert_expires = CASE WHEN kind = $3 AND target = $4 THEN cert_expires END,
				cert_fingerprint = CASE WHEN kind = $3 AND target = $4 THEN cert_fingerprint ELSE '' END WHERE id = $1`,
			id, c.Name, c.Kind, c.Target, c.IntervalS, c.Expect, c.FailAfter, c.TimeoutS, c.Contains, c.Insecure, c.CertDays, c.FollowRedirects, c.SlowMs, c.NotContains, c.CertWarnDays)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		// Refusing here undoes the change, as it's all one transaction.
		if err := alreadyChecked(ctx, tx, c, id); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "check.update", c.Name, ip, map[string]any{"kind": c.Kind, "target": c.Target})
	})
}

// SetEnabled pauses a check or starts it again. A paused check doesn't run, and doesn't alert.
func (s *Service) SetEnabled(ctx context.Context, user auth.User, ip, id string, enabled bool) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE service_checks SET enabled = $2, next_run_at = now(), fails = 0, status = CASE WHEN $2 THEN status ELSE 'unknown' END, status_since = now() WHERE id = $1 RETURNING name`, id, enabled).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "check.update", name, ip, map[string]any{"enabled": enabled})
	})
}

// RunNow makes a check due, so the scheduler runs it within a few seconds.
func (s *Service) RunNow(ctx context.Context, tenantID, id string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE service_checks SET next_run_at = now() WHERE id = $1 AND enabled`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// Test runs a check once without saving it, so that it can be tried before it's added.
func (s *Service) Test(ctx context.Context, user auth.User, c Check) (Result, error) {
	if c.Name == "" {
		c.Name = "test"
	}
	if err := c.Validate(); err != nil {
		return Result{}, err
	}
	return Run(netguard.ForTenant(ctx, user.TenantID), c), nil
}

// Outage is a stretch of runs that failed.
type Outage struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Runs   int       `json:"runs"`
	Detail string    `json:"detail"`
	// Ongoing is set when the latest run is part of it.
	Ongoing bool `json:"ongoing"`
}

// History is how a check has done over the month its runs are kept.
type History struct {
	Check Check `json:"check"`
	// Uptime is the share of runs that passed, as a percentage, or nil with no runs in that time.
	Uptime    map[string]*float64 `json:"uptime"`
	AverageMs *float64            `json:"average_ms"`
	Times     []int64             `json:"times"`
	LatencyMs []*float64          `json:"latency_ms"`
	Outages   []Outage            `json:"outages"`
}

// History returns a check with its uptime, a day of response times and its latest outages.
func (s *Service) History(ctx context.Context, tenantID, id string) (History, error) {
	h := History{Uptime: map[string]*float64{}, Times: []int64{}, LatencyMs: []*float64{}, Outages: []Outage{}}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		if h.Check, err = scanCheck(tx.QueryRow(ctx, `SELECT `+checkColumns+` FROM service_checks c WHERE c.id = $1`, id)); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		var day, week, month *float64
		share := func(span string) string {
			return `100.0 * count(*) FILTER (WHERE ok AND at > now() - interval '` + span + `') / NULLIF(count(*) FILTER (WHERE at > now() - interval '` + span + `'), 0)`
		}
		if err := tx.QueryRow(ctx, `SELECT (`+share("1 day")+`)::float8, (`+share("7 days")+`)::float8, (`+share("30 days")+`)::float8,
				(avg(latency_ms) FILTER (WHERE ok AND at > now() - interval '1 day'))::float8
			FROM service_check_results WHERE check_id = $1 AND at > now() - interval '30 days'`, id).Scan(&day, &week, &month, &h.AverageMs); err != nil {
			return err
		}
		h.Uptime["day"], h.Uptime["week"], h.Uptime["month"] = day, week, month
		rows, err := tx.Query(ctx, `SELECT extract(epoch FROM date_bin('5 minutes', at, 'epoch'))::bigint, (avg(latency_ms) FILTER (WHERE ok))::float8
			FROM service_check_results WHERE check_id = $1 AND at > now() - interval '1 day' GROUP BY 1 ORDER BY 1`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var at int64
			var ms *float64
			if err := rows.Scan(&at, &ms); err != nil {
				rows.Close()
				return err
			}
			h.Times, h.LatencyMs = append(h.Times, at), append(h.LatencyMs, ms)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Runs that failed one after another are one outage: each run that passes starts a new group.
		rows, err = tx.Query(ctx, `
			SELECT min(at), max(at), count(*)::int, (array_agg(detail ORDER BY at DESC))[1], max(at) = (SELECT max(at) FROM service_check_results WHERE check_id = $1)
			FROM (SELECT at, ok, detail, count(*) FILTER (WHERE ok) OVER (ORDER BY at) AS passed FROM service_check_results WHERE check_id = $1 AND at > now() - interval '30 days') runs
			WHERE NOT ok GROUP BY passed ORDER BY 1 DESC LIMIT 20`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o Outage
			if err := rows.Scan(&o.From, &o.To, &o.Runs, &o.Detail, &o.Ongoing); err != nil {
				return err
			}
			h.Outages = append(h.Outages, o)
		}
		return rows.Err()
	})
	return h, err
}

// Delete removes a check.
func (s *Service) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM service_checks WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "check.delete", name, ip, nil)
	})
}

// internalAnswer says whether any address in a DNS answer is one tenants may not reach.
func internalAnswer(addrs []string) bool {
	for _, a := range addrs {
		if addr, err := netip.ParseAddr(a); err == nil && netguard.Check(addr) != nil {
			return true
		}
	}
	return false
}

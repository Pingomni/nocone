// Package checks tests network services from NOCOne: web, TCP, DNS and certificate expiry.
package checks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

const timeout = 10 * time.Second

// certWarnDays is how soon before expiry a TLS check starts failing.
const certWarnDays = 21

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
}

// Run performs a check. The client doesn't follow redirects, because a redirect to somewhere
// broken would otherwise read as this service being broken.
func Run(ctx context.Context, c Check) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var r Result
	switch c.Kind {
	case "http":
		r = runHTTP(ctx, c)
	case "tcp":
		conn, err := netguard.Dialer(timeout).DialContext(ctx, "tcp", c.Target)
		if err != nil {
			r = Result{Detail: shortError(err)}
			break
		}
		conn.Close()
		r = Result{OK: true, Detail: "Port is open"}
	case "tls":
		r = runTLS(ctx, c, time.Now())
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

func runHTTP(ctx context.Context, c Check) Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Target, nil)
	if err != nil {
		return Result{Detail: "Invalid address"}
	}
	req.Header.Set("User-Agent", "NOCOne service check")
	client := netguard.HTTPClient(0, false)
	res, err := client.Do(req)
	if err != nil {
		return Result{Detail: shortError(err)}
	}
	defer res.Body.Close()
	want := c.Expect
	got := strconv.Itoa(res.StatusCode)
	if want != "" {
		if got != want {
			return Result{Detail: "Status " + got + ", expected " + want}
		}
	} else if res.StatusCode >= 400 {
		return Result{Detail: "Status " + got}
	}
	out := Result{OK: true, Detail: "Status " + got}
	if res.TLS != nil && len(res.TLS.PeerCertificates) > 0 {
		expires := res.TLS.PeerCertificates[0].NotAfter
		out.CertExpires = &expires
	}
	return out
}

func runTLS(ctx context.Context, c Check, now time.Time) Result {
	host, _, err := net.SplitHostPort(c.Target)
	if err != nil {
		return Result{Detail: "Invalid address"}
	}
	dialer := netguard.TLSDialer(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	conn, err := dialer.DialContext(ctx, "tcp", c.Target)
	if err != nil {
		var unknown x509.UnknownAuthorityError
		var expired x509.CertificateInvalidError
		switch {
		case errors.As(err, &unknown):
			return Result{Detail: "Certificate isn't from a trusted authority"}
		case errors.As(err, &expired):
			return Result{Detail: "Certificate is invalid: " + expired.Error()}
		}
		return Result{Detail: shortError(err)}
	}
	defer conn.Close()
	state := conn.(*tls.Conn).ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return Result{Detail: "No certificate presented"}
	}
	expires := state.PeerCertificates[0].NotAfter
	return certResult(expires, now)
}

func certResult(expires, now time.Time) Result {
	days := int(expires.Sub(now).Hours() / 24)
	if days < certWarnDays {
		return Result{Detail: fmt.Sprintf("Certificate expires in %d days", days), CertExpires: &expires}
	}
	return Result{OK: true, Detail: fmt.Sprintf("Certificate valid for %d days", days), CertExpires: &expires}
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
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
			WITH due AS (SELECT id FROM service_checks WHERE next_run_at <= now() AND `+db.TenantActive+` ORDER BY next_run_at LIMIT 200 FOR UPDATE SKIP LOCKED)
			UPDATE service_checks c SET next_run_at = now() + make_interval(secs => c.interval_s)
			FROM due WHERE c.id = due.id RETURNING c.id::text, c.tenant_id::text, c.kind, c.target, c.expect`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(&j.ID, &j.tenantID, &j.Kind, &j.Target, &j.Expect); err != nil {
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
			r := Run(ctx, j.Check)
			status := "failed"
			if r.OK {
				status = "ok"
			}
			ms := float32(r.Latency.Microseconds()) / 1000
			err := db.InTenant(ctx, s.pool, j.tenantID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE service_checks SET status = $2, detail = $3, latency_ms = $4, cert_expires = COALESCE($5, cert_expires), last_run_at = now() WHERE id = $1`,
					j.ID, status, r.Detail, ms, r.CertExpires)
				return err
			})
			if err != nil && ctx.Err() == nil {
				slog.Error("store check result", "check", j.ID, "error", err)
			}
		}()
	}
	wg.Wait()
	return nil
}

// List returns a tenant's checks, with failures first.
func (s *Service) List(ctx context.Context, tenantID string) ([]Check, error) {
	out := []Check{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id::text, name, kind, target, interval_s, expect, status, detail, latency_ms, cert_expires, last_run_at
			FROM service_checks ORDER BY status = 'failed' DESC, lower(name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Check
			if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Target, &c.IntervalS, &c.Expect, &c.Status, &c.Detail, &c.LatencyMs, &c.CertExpires, &c.LastRunAt); err != nil {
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
		_, err := tx.Exec(ctx, `INSERT INTO service_checks (tenant_id, name, kind, target, interval_s, expect) VALUES ($1, $2, $3, $4, $5, $6)`,
			user.TenantID, c.Name, c.Kind, c.Target, c.IntervalS, c.Expect)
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

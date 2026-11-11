// Package forward sends the audit log on as it is written: every sign-in, change to a device, rule,
// user or setting, and everything the system did by itself, to a SIEM or any other system. It can
// go as syslog (RFC 5424), to Splunk's HTTP Event Collector, or as JSON to a web address.
//
// Each destination keeps its place in the log. Records go in order, and one that can't be
// delivered is tried again, so nothing is skipped while the destination is down; when it comes
// back it gets what it missed. That makes delivery at least once: after a failure halfway through
// a batch, a destination can see a record twice, each carrying its id to tell.
package forward

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/secret"
)

// ErrNotFound means there is no such destination in this tenant.
var ErrNotFound = errors.New("not found")

const (
	maxForwarders = 10
	batchSize     = 200
	// settle is how old a record must be before it is sent, so that one written by a slower
	// transaction with a lower id isn't passed over.
	settle = 10 * time.Second
)

// Config is where a destination is and how to reach it. It is stored sealed.
type Config struct {
	// URL is for webhook and splunk.
	URL string `json:"url,omitempty"`
	// Secret signs a webhook's body; Token is Splunk's collector token.
	Secret string `json:"secret,omitempty"`
	Token  string `json:"token,omitempty"`
	// Host, Port and Protocol (udp, tcp or tls) are for syslog.
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
}

// Forwarder is a destination as shown to people. Config never carries its secret or token back.
type Forwarder struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	Enabled      bool       `json:"enabled"`
	Target       string     `json:"target"`
	Sent         int64      `json:"sent"`
	Behind       int64      `json:"behind"`
	LastSentAt   *time.Time `json:"last_sent_at"`
	LastError    string     `json:"last_error"`
	FailingSince *time.Time `json:"failing_since"`
	Config       *Config    `json:"config,omitempty"`
}

// Record is one audit record as it is sent on.
type Record struct {
	ID     int64          `json:"id"`
	At     time.Time      `json:"at"`
	Actor  string         `json:"actor"`
	Action string         `json:"action"`
	Target string         `json:"target"`
	IP     string         `json:"ip"`
	Detail map[string]any `json:"detail"`
}

func (c *Config) validate(kind string) (string, error) {
	switch kind {
	case "webhook", "splunk":
		c.URL = strings.TrimSpace(c.URL)
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(c.URL) > 1000 {
			return "", errors.New("enter a full URL starting with https://")
		}
		if err := netguard.CheckHost(u.Hostname()); err != nil {
			return "", err
		}
		if kind == "splunk" && c.Token == "" {
			return "", errors.New("enter the HTTP Event Collector token")
		}
		c.Host, c.Port, c.Protocol = "", 0, ""
		return u.Host, nil
	case "syslog":
		c.Host = strings.TrimSpace(c.Host)
		if c.Host == "" || len(c.Host) > 253 || strings.ContainsAny(c.Host, " /:@") && net.ParseIP(c.Host) == nil {
			return "", errors.New("enter the syslog server's name or address")
		}
		if c.Port == 0 {
			c.Port = map[string]int{"udp": 514, "tcp": 514, "tls": 6514}[c.Protocol]
		}
		if c.Port < 1 || c.Port > 65535 {
			return "", errors.New("the port must be between 1 and 65535")
		}
		if c.Protocol != "udp" && c.Protocol != "tcp" && c.Protocol != "tls" {
			return "", errors.New("choose UDP, TCP or TLS")
		}
		if err := netguard.CheckHost(c.Host); err != nil {
			return "", err
		}
		c.URL, c.Secret, c.Token = "", "", ""
		return fmt.Sprintf("%s:%d over %s", c.Host, c.Port, strings.ToUpper(c.Protocol)), nil
	}
	return "", errors.New("choose syslog, Splunk or a web address")
}

func seal(box *secret.Box, id string, c Config) ([]byte, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return box.Seal(plain, "forwarder:"+id)
}

func open(box *secret.Box, id string, sealed []byte) (Config, error) {
	var c Config
	plain, err := box.Open(sealed, "forwarder:"+id)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(plain, &c)
}

// Store keeps destinations.
type Store struct {
	pool *pgxpool.Pool
	box  *secret.Box
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, box *secret.Box) *Store { return &Store{pool, box} }

// List returns a tenant's destinations, with how far behind the log each is.
func (s *Store) List(ctx context.Context, tenantID string) ([]Forwarder, error) {
	out := []Forwarder{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT f.id::text, f.name, f.kind, f.enabled, f.target, f.sent, f.last_sent_at, f.last_error, f.failing_since, f.config,
				(SELECT count(*) FROM audit_log a WHERE a.id > f.cursor)
			FROM audit_forwarders f ORDER BY f.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Forwarder
			var sealed []byte
			if err := rows.Scan(&f.ID, &f.Name, &f.Kind, &f.Enabled, &f.Target, &f.Sent, &f.LastSentAt, &f.LastError, &f.FailingSince, &sealed, &f.Behind); err != nil {
				return err
			}
			if c, err := open(s.box, f.ID, sealed); err == nil {
				c.Secret, c.Token = "", ""
				f.Config = &c
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

// Save adds a destination, or changes the one with id. A new one starts from now: what is already
// in the log isn't sent. A change without a secret or token keeps the stored one.
func (s *Store) Save(ctx context.Context, user auth.User, ip, id string, f Forwarder) (string, error) {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" || len(f.Name) > 128 {
		return "", auth.FormError("Enter a name of up to 128 characters.")
	}
	if f.Config == nil {
		return "", auth.FormError("Enter where the records go.")
	}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		verb := "audit_forwarder.update"
		if id == "" {
			verb = "audit_forwarder.create"
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM audit_forwarders`).Scan(&count); err != nil {
				return err
			}
			if count >= maxForwarders {
				return auth.FormError(fmt.Sprintf("You can have at most %d destinations.", maxForwarders))
			}
			if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
				return err
			}
		} else {
			var sealed []byte
			var kind string
			err := tx.QueryRow(ctx, `SELECT config, kind FROM audit_forwarders WHERE id = $1 FOR UPDATE`, id).Scan(&sealed, &kind)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if old, err := open(s.box, id, sealed); err == nil && kind == f.Kind {
				if f.Config.Secret == "" {
					f.Config.Secret = old.Secret
				}
				if f.Config.Token == "" {
					f.Config.Token = old.Token
				}
			}
		}
		target, err := f.Config.validate(f.Kind)
		if err != nil {
			text := err.Error()
			return auth.FormError(strings.ToUpper(text[:1]) + text[1:] + ".")
		}
		sealed, err := seal(s.box, id, *f.Config)
		if err != nil {
			return err
		}
		if verb == "audit_forwarder.create" {
			_, err = tx.Exec(ctx, `
				INSERT INTO audit_forwarders (id, tenant_id, name, kind, enabled, target, config, cursor)
				VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE((SELECT max(id) FROM audit_log), 0))`,
				id, user.TenantID, f.Name, f.Kind, f.Enabled, target, sealed)
		} else {
			_, err = tx.Exec(ctx, `UPDATE audit_forwarders SET name = $2, kind = $3, enabled = $4, target = $5, config = $6, last_error = '', failing_since = NULL WHERE id = $1`,
				id, f.Name, f.Kind, f.Enabled, target, sealed)
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, f.Name, ip, map[string]any{"kind": f.Kind, "target": target, "enabled": f.Enabled})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", auth.FormError("Another destination already has that name.")
	}
	return id, err
}

// Delete removes a destination.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM audit_forwarders WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "audit_forwarder.delete", name, ip, nil)
	})
}

// Test sends one made-up record to a destination as it would be saved, to see that it arrives.
func (s *Store) Test(ctx context.Context, user auth.User, id string, f Forwarder) error {
	if f.Config == nil {
		return auth.FormError("Enter where the records go.")
	}
	cfg := *f.Config
	if id != "" && (cfg.Secret == "" || cfg.Token == "") {
		var sealed []byte
		err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT config FROM audit_forwarders WHERE id = $1`, id).Scan(&sealed)
		})
		if err == nil {
			if old, err := open(s.box, id, sealed); err == nil {
				if cfg.Secret == "" {
					cfg.Secret = old.Secret
				}
				if cfg.Token == "" {
					cfg.Token = old.Token
				}
			}
		}
	}
	if _, err := cfg.validate(f.Kind); err != nil {
		text := err.Error()
		return auth.FormError(strings.ToUpper(text[:1]) + text[1:] + ".")
	}
	sample := Record{ID: 0, At: time.Now(), Actor: user.Username, Action: "audit_forwarder.test", Target: f.Name, IP: "", Detail: map[string]any{"test": true}}
	if err := send(ctx, netguard.HTTPClient(15*time.Second, false), f.Kind, cfg, []Record{sample}); err != nil {
		text := err.Error()
		return auth.FormError(strings.ToUpper(text[:1]) + text[1:] + ".")
	}
	return nil
}

// Worker sends new records to every destination.
type Worker struct {
	pool *pgxpool.Pool
	box  *secret.Box
	http *http.Client
}

// NewWorker creates a Worker.
func NewWorker(pool *pgxpool.Pool, box *secret.Box) *Worker {
	return &Worker{pool, box, netguard.HTTPClient(15*time.Second, false)}
}

// Run forwards until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := w.Work(ctx, now); err != nil && ctx.Err() == nil {
				slog.Error("forward audit log", "error", err)
			}
		}
	}
}

type job struct {
	id, tenantID, kind string
	sealed             []byte
	cursor             int64
	failingSince       *time.Time
}

// Work sends each destination its next batch. A destination that has been failing is tried less
// often, up to once every five minutes.
func (w *Worker) Work(ctx context.Context, now time.Time) error {
	var jobs []job
	err := db.AsSystem(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT f.id::text, f.tenant_id::text, f.kind, f.config, f.cursor, f.failing_since
			FROM audit_forwarders f JOIN tenants t ON t.id = f.tenant_id
			WHERE f.enabled AND t.suspended_at IS NULL
			  AND (f.failing_since IS NULL OR f.last_sent_at IS NULL OR f.last_sent_at < $1::timestamptz - LEAST(interval '5 minutes', ($1::timestamptz - f.failing_since) / 4))`, now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(&j.id, &j.tenantID, &j.kind, &j.sealed, &j.cursor, &j.failingSince); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := w.forward(ctx, j, now); err != nil {
			slog.Error("forward audit log", "destination", j.id, "error", err)
		}
	}
	return nil
}

func (w *Worker) forward(ctx context.Context, j job, now time.Time) error {
	var records []Record
	err := db.InTenant(ctx, w.pool, j.tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, at, actor_name, action, target, ip, detail FROM audit_log WHERE id > $1 AND at < $2 ORDER BY id LIMIT $3`,
			j.cursor, now.Add(-settle), batchSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Record
			if err := rows.Scan(&r.ID, &r.At, &r.Actor, &r.Action, &r.Target, &r.IP, &r.Detail); err != nil {
				return err
			}
			records = append(records, r)
		}
		return rows.Err()
	})
	if err != nil || len(records) == 0 {
		return err
	}
	var sendErr error
	cfg, err := open(w.box, j.id, j.sealed)
	if err != nil {
		sendErr = errors.New("its stored settings can't be read")
	} else {
		sendErr = send(ctx, w.http, j.kind, cfg, records)
	}
	return db.InTenant(ctx, w.pool, j.tenantID, func(tx pgx.Tx) error {
		if sendErr != nil {
			text := sendErr.Error()
			if len(text) > 300 {
				text = text[:300]
			}
			// last_sent_at doubles as the time of the last attempt while it is failing.
			_, err := tx.Exec(ctx, `UPDATE audit_forwarders SET last_error = $2, failing_since = COALESCE(failing_since, $3), last_sent_at = $3 WHERE id = $1`, j.id, text, now)
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE audit_forwarders SET cursor = $2, sent = sent + $3, last_sent_at = $4, last_error = '', failing_since = NULL WHERE id = $1`,
			j.id, records[len(records)-1].ID, len(records), now)
		return err
	})
}

func send(ctx context.Context, client *http.Client, kind string, cfg Config, records []Record) error {
	switch kind {
	case "webhook":
		body, err := json.Marshal(map[string]any{"source": branding.Name(), "records": records})
		if err != nil {
			return err
		}
		headers := map[string]string{}
		if cfg.Secret != "" {
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			mac.Write(body)
			headers["X-NOCOne-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return post(ctx, client, cfg.URL, body, headers)
	case "splunk":
		// One event after another, as the HTTP Event Collector takes them.
		var body bytes.Buffer
		for _, r := range records {
			event, err := json.Marshal(map[string]any{"time": float64(r.At.UnixMilli()) / 1000, "source": "nocone", "sourcetype": "nocone:audit", "event": r})
			if err != nil {
				return err
			}
			body.Write(event)
		}
		return post(ctx, client, cfg.URL, body.Bytes(), map[string]string{"Authorization": "Splunk " + cfg.Token})
	case "syslog":
		return sendSyslog(ctx, cfg, records)
	}
	return fmt.Errorf("unknown kind %q", kind)
}

func post(ctx context.Context, client *http.Client, target string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("the URL isn't valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "NOCOne")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // drop the URL, which can hold a token
		}
		return fmt.Errorf("the request failed: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("the server answered with status %d", res.StatusCode)
	}
	return nil
}

// sdValue escapes a value for RFC 5424 structured data.
var sdValue = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `]`, `\]`, "\n", " ", "\r", " ").Replace

// Line writes a record as one RFC 5424 message: facility local0, severity notice, the details as
// structured data under a private enterprise number reserved for examples, and as JSON after it.
func Line(r Record, host string) string {
	detail, _ := json.Marshal(r.Detail)
	actor := r.Actor
	if actor == "" {
		actor = "-"
	}
	text := strings.NewReplacer("\n", " ", "\r", " ").Replace(string(detail))
	return fmt.Sprintf(`<133>1 %s %s nocone - audit [nocone@32473 id="%d" actor="%s" action="%s" target="%s" ip="%s"] %s`,
		r.At.UTC().Format("2006-01-02T15:04:05.000Z"), host, r.ID, sdValue(actor), sdValue(r.Action), sdValue(r.Target), sdValue(r.IP), text)
}

func sendSyslog(ctx context.Context, cfg Config, records []Record) error {
	host := "nocone"
	if name, err := hostname(); err == nil && name != "" {
		host = name
	}
	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	network := "tcp"
	if cfg.Protocol == "udp" {
		network = "udp"
	}
	conn, err := netguard.DialContext(ctx, network, address)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Err != nil {
			err = op.Err
		}
		return fmt.Errorf("can't connect to the syslog server: %w", err)
	}
	defer conn.Close()
	if cfg.Protocol == "tls" {
		secure := tls.Client(conn, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
		if err := secure.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("the syslog server's certificate wasn't accepted: %w", err)
		}
		conn = secure
	}
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	for _, r := range records {
		line := Line(r, host)
		var out string
		if cfg.Protocol == "udp" {
			// One message a packet, cut to what a packet safely holds.
			if len(line) > 1400 {
				line = strings.ToValidUTF8(line[:1400], "")
			}
			out = line
		} else {
			// Octet counting (RFC 6587), so a message is never split or joined wrongly.
			out = strconv.Itoa(len(line)) + " " + line
		}
		if _, err := io.WriteString(conn, out); err != nil {
			return errors.New("the syslog server closed the connection")
		}
	}
	return nil
}

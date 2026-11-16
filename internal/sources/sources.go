package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/secret"
)

// ErrNotFound means there is no such source, or it is on a device the person can't see.
var ErrNotFound = errors.New("not found")

const (
	sealContext = "metric-source-headers"
	maxBody     = 4 << 20
	keyPrefix   = "src:"
)

// Source is one place measures are read from, as people see it. Headers are never shown.
type Source struct {
	ID string `json:"id"`
	// Template is the template that made this copy, which is changed there instead.
	Template   string     `json:"template,omitempty"`
	DeviceID   string     `json:"device_id"`
	DeviceName string     `json:"device_name"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	URL        string     `json:"url"`
	HasHeaders bool       `json:"has_headers"`
	IntervalS  int        `json:"interval_s"`
	Items      []JSONItem `json:"items"`
	Prom       PromSpec   `json:"prom"`
	Enabled    bool       `json:"enabled"`
	LastRunAt  *time.Time `json:"last_run_at"`
	LastError  string     `json:"last_error"`
	LastCount  int        `json:"last_count"`
}

// Input is a source as someone enters it.
type Input struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	URL      string `json:"url"`
	// Headers are "Name: value" lines. Empty with KeepHeaders keeps the stored ones.
	Headers     string     `json:"headers"`
	KeepHeaders bool       `json:"keep_headers"`
	IntervalS   int        `json:"interval_s"`
	Items       []JSONItem `json:"items"`
	Prom        PromSpec   `json:"prom"`
	Enabled     bool       `json:"enabled"`
}

func (in *Input) validate() error {
	in.Name, in.URL = strings.TrimSpace(in.Name), strings.TrimSpace(in.URL)
	if in.Name == "" || len(in.Name) > 80 {
		return auth.FormError("Give it a name of up to 80 characters.")
	}
	if in.DeviceID == "" {
		return auth.FormError("Choose the device these measures belong to.")
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(in.URL) > 2000 {
		return auth.FormError("Enter a full web address starting with https:// or http://.")
	}
	if u.User != nil {
		return auth.FormError("Put a password in a header, not in the address, so it is stored sealed.")
	}
	if err := netguard.CheckHost(u.Hostname()); err != nil {
		return auth.FormError("That address belongs to this server's own network and can't be read from here.")
	}
	if in.IntervalS == 0 {
		in.IntervalS = 60
	}
	if in.IntervalS < 15 || in.IntervalS > 86400 {
		return auth.FormError("Read it every 15 seconds to once a day.")
	}
	if _, err := parseHeaders(in.Headers); err != nil {
		return err
	}
	switch in.Kind {
	case "json":
		in.Prom = PromSpec{}
		if len(in.Items) == 0 || len(in.Items) > maxItems {
			return auth.FormError(fmt.Sprintf("Add between 1 and %d values to read.", maxItems))
		}
		seen := map[string]bool{}
		for i := range in.Items {
			it := &in.Items[i]
			it.Name, it.Path, it.Unit = strings.TrimSpace(it.Name), strings.TrimSpace(it.Path), strings.TrimSpace(it.Unit)
			if it.Name == "" || it.Path == "" || len(it.Name) > 80 || len(it.Path) > 300 || len(it.Unit) > 16 {
				return auth.FormError("Each value needs a name and where it is in the answer, such as data.temperature.")
			}
			if seen[strings.ToLower(it.Name)] {
				return auth.FormError(fmt.Sprintf("%q is used twice. Give each value its own name.", it.Name))
			}
			seen[strings.ToLower(it.Name)] = true
		}
	case "prometheus":
		in.Items = nil
		var metrics []string
		for _, m := range in.Prom.Metrics {
			if m = strings.TrimSpace(m); m != "" {
				metrics = append(metrics, m)
			}
		}
		if len(metrics) == 0 || len(metrics) > 20 {
			return auth.FormError("Name between 1 and 20 metrics to keep, such as node_load1 or node_filesystem_*.")
		}
		in.Prom.Metrics = metrics
		if _, err := parseLabelTests(in.Prom.Labels); err != nil {
			return auth.FormError(err.Error())
		}
	default:
		return auth.FormError("Choose JSON or Prometheus.")
	}
	return nil
}

func parseHeaders(text string) (map[string]string, error) {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || strings.ContainsAny(name, " \t") || len(out) >= 10 {
			return nil, auth.FormError(fmt.Sprintf("%q isn't a header such as Authorization: Bearer abc.", clip(line, 40)))
		}
		out[name] = strings.TrimSpace(value)
	}
	return out, nil
}

// Writer keeps measures as history.
type Writer interface {
	Write(ctx context.Context, samples []metrics.Sample) error
}

// Store keeps sources and reads them.
type Store struct {
	pool   *pgxpool.Pool
	box    *secret.Box
	writer Writer
	// client is replaced in tests.
	client func(ctx context.Context) *http.Client
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, box *secret.Box, writer Writer) *Store {
	return &Store{pool: pool, box: box, writer: writer, client: guardedClient}
}

// guardedClient reaches only what the tenant in ctx may reach.
func guardedClient(context.Context) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = netguard.TargetDialer
	return &http.Client{Timeout: 20 * time.Second, Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		return nil
	}}
}

const columns = `s.id::text, COALESCE((SELECT t.name FROM template_sources ts JOIN templates t ON t.id = ts.template_id WHERE ts.id = s.template_source_id), ''), s.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), s.name, s.kind, s.url, s.headers IS NOT NULL, s.interval_s, s.spec, s.enabled, s.last_run_at, s.last_error, s.last_count`

func scanSource(row pgx.Row) (Source, error) {
	var s Source
	var spec []byte
	err := row.Scan(&s.ID, &s.Template, &s.DeviceID, &s.DeviceName, &s.Name, &s.Kind, &s.URL, &s.HasHeaders, &s.IntervalS, &spec, &s.Enabled, &s.LastRunAt, &s.LastError, &s.LastCount)
	if err != nil {
		return s, err
	}
	s.Items = []JSONItem{}
	if s.Kind == "json" {
		_ = json.Unmarshal(spec, &s.Items)
	} else {
		_ = json.Unmarshal(spec, &s.Prom)
	}
	return s, nil
}

// List returns a tenant's sources.
func (s *Store) List(ctx context.Context, tenantID string) ([]Source, error) {
	out := []Source{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM metric_sources s JOIN devices d ON d.id = s.device_id ORDER BY d.sys_name, s.name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			src, err := scanSource(rows)
			if err != nil {
				return err
			}
			out = append(out, src)
		}
		return rows.Err()
	})
	return out, err
}

func specOf(in Input) ([]byte, error) {
	if in.Kind == "json" {
		return json.Marshal(in.Items)
	}
	return json.Marshal(in.Prom)
}

func (s *Store) sealHeaders(text string) ([]byte, error) {
	headers, err := parseHeaders(text)
	if err != nil || len(headers) == 0 {
		return nil, err
	}
	raw, err := json.Marshal(headers)
	if err != nil {
		return nil, err
	}
	return s.box.Seal(raw, sealContext)
}

// Save creates a source, or changes one when id is given.
func (s *Store) Save(ctx context.Context, user auth.User, ip, id string, in Input) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	spec, err := specOf(in)
	if err != nil {
		return "", err
	}
	sealed, err := s.sealHeaders(in.Headers)
	if err != nil {
		return "", err
	}
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var deviceOK bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, in.DeviceID).Scan(&deviceOK); err != nil || !deviceOK {
			return auth.FormError("That device doesn't exist.")
		}
		if id == "" {
			err = tx.QueryRow(ctx, `INSERT INTO metric_sources (tenant_id, device_id, name, kind, url, headers, interval_s, spec, enabled, created_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id::text`,
				user.TenantID, in.DeviceID, in.Name, in.Kind, in.URL, sealed, in.IntervalS, spec, in.Enabled, user.Username).Scan(&id)
		} else {
			var oldDevice string
			var fromTemplate bool
			if err := tx.QueryRow(ctx, `SELECT template_source_id IS NOT NULL FROM metric_sources WHERE id = $1`, id).Scan(&fromTemplate); err == nil && fromTemplate {
				return auth.FormError("This source comes from a template. Change it in the template.")
			}
			err = tx.QueryRow(ctx, `UPDATE metric_sources SET device_id = $2, name = $3, kind = $4, url = $5,
				headers = CASE WHEN $10 AND $6::bytea IS NULL THEN headers ELSE $6 END, interval_s = $7, spec = $8, enabled = $9, next_run_at = now()
				WHERE id = $1 RETURNING (SELECT device_id::text FROM metric_sources WHERE id = $1)`,
				id, in.DeviceID, in.Name, in.Kind, in.URL, sealed, in.IntervalS, spec, in.Enabled, in.KeepHeaders).Scan(&oldDevice)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err == nil && oldDevice != in.DeviceID {
				// Its measures move with it: the old device's are removed, the new one's come at the next read.
				_, err = tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND kind = 'custom' AND key LIKE $2`, oldDevice, keyPrefix+id+":%")
			}
		}
		if err != nil {
			if strings.Contains(err.Error(), "metric_sources_name") {
				return auth.FormError("Another source already has that name.")
			}
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "metric_source.save", in.Name, ip, map[string]any{"id": id, "kind": in.Kind, "url": in.URL, "device": in.DeviceID})
	})
	return id, err
}

// Delete removes a source and the measures it read.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name, deviceID string
		err := tx.QueryRow(ctx, `DELETE FROM metric_sources WHERE id = $1 AND template_source_id IS NULL RETURNING name, device_id::text`, id).Scan(&name, &deviceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND kind = 'custom' AND key LIKE $2`, deviceID, keyPrefix+id+":%"); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "metric_source.delete", name, ip, map[string]any{"id": id})
	})
}

// Try reads a source as entered, without saving anything, so people see what it would keep.
// With id, stored headers are used when none are given.
func (s *Store) Try(ctx context.Context, tenantID, id string, in Input) ([]Reading, []string, error) {
	if err := in.validate(); err != nil {
		return nil, nil, err
	}
	headers, _ := parseHeaders(in.Headers)
	if len(headers) == 0 && id != "" && in.KeepHeaders {
		var sealed []byte
		err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT headers FROM metric_sources WHERE id = $1`, id).Scan(&sealed)
		})
		if err == nil && sealed != nil {
			headers, _ = s.openHeaders(sealed)
		}
	}
	readings, problems, err := s.read(ctx, tenantID, in.Kind, in.URL, headers, in.Items, in.Prom)
	return readings, problems, err
}

func (s *Store) openHeaders(sealed []byte) (map[string]string, error) {
	raw, err := s.box.Open(sealed, sealContext)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	return out, json.Unmarshal(raw, &out)
}

// read fetches a source and picks out its readings.
func (s *Store) read(ctx context.Context, tenantID, kind, address string, headers map[string]string, items []JSONItem, prom PromSpec) ([]Reading, []string, error) {
	ctx = netguard.ForTenant(ctx, tenantID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, errors.New("the address can't be read")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if kind == "prometheus" {
		req.Header.Set("Accept", "text/plain;version=0.0.4")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("User-Agent", "nocone")
	res, err := s.client(ctx).Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, nil, fmt.Errorf("it couldn't be reached: %s", clip(err.Error(), 160))
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, nil, fmt.Errorf("it answered with an error (%d)", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, nil, errors.New("the answer couldn't be read completely")
	}
	if len(body) > maxBody {
		return nil, nil, errors.New("the answer is larger than 4 MB")
	}
	if kind == "prometheus" {
		readings, problems := ParseProm(body, prom)
		return readings, problems, nil
	}
	readings, problems := ParseJSON(body, items)
	return readings, problems, nil
}

// due is a source whose time to be read has come.
type due struct {
	id, tenantID, deviceID, name, kind, url string
	sealed                                  []byte
	spec                                    []byte
}

// Run reads sources as they fall due, until ctx ends.
func (s *Store) Run(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.RunDue(ctx); err != nil && ctx.Err() == nil {
			slog.Error("read metric sources", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunDue reads every source that is due now.
func (s *Store) RunDue(ctx context.Context) error {
	var list []due
	err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE metric_sources m SET next_run_at = now() + make_interval(secs => m.interval_s)
			FROM (SELECT id FROM metric_sources WHERE enabled AND next_run_at <= now() AND `+db.TenantActive+` ORDER BY next_run_at LIMIT 100 FOR UPDATE SKIP LOCKED) d
			WHERE m.id = d.id
			RETURNING m.id::text, m.tenant_id::text, m.device_id::text, m.name, m.kind, m.url, m.headers, m.spec`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d due
			if err := rows.Scan(&d.id, &d.tenantID, &d.deviceID, &d.name, &d.kind, &d.url, &d.sealed, &d.spec); err != nil {
				return err
			}
			list = append(list, d)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, d := range list {
		wg.Add(1)
		slots <- struct{}{}
		go func(d due) {
			defer wg.Done()
			defer func() { <-slots }()
			s.runOne(ctx, d)
		}(d)
	}
	wg.Wait()
	return nil
}

func (s *Store) runOne(ctx context.Context, d due) {
	var items []JSONItem
	var prom PromSpec
	if d.kind == "json" {
		_ = json.Unmarshal(d.spec, &items)
	} else {
		_ = json.Unmarshal(d.spec, &prom)
	}
	headers := map[string]string{}
	if d.sealed != nil {
		if opened, err := s.openHeaders(d.sealed); err == nil {
			headers = opened
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	readings, problems, err := s.read(readCtx, d.tenantID, d.kind, d.url, headers, items, prom)
	message := ""
	if err != nil {
		message = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
	} else if len(problems) > 0 {
		message = strings.Join(problems, " ")
	}
	if err := s.store(ctx, d, readings, err == nil, clip(message, 500)); err != nil {
		slog.Error("store metric source readings", "source", d.id, "error", err)
	}
}

// store keeps what a source read as its device's measures, and their history.
func (s *Store) store(ctx context.Context, d due, readings []Reading, reached bool, message string) error {
	at := time.Now()
	var samples []metrics.Sample
	err := db.InTenant(ctx, s.pool, d.tenantID, func(tx pgx.Tx) error {
		if reached {
			keys := make([]string, 0, len(readings))
			for _, r := range readings {
				key := keyPrefix + d.id + ":" + r.Key
				keys = append(keys, key)
				var id string
				err := tx.QueryRow(ctx, `
					INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, attrs, state, state_text)
					VALUES ($1, $2, 'custom', $3, $4, $5, $6, $7, '', $8)
					ON CONFLICT (device_id, kind, key) DO UPDATE SET name = $4, value = $5, unit = $6, attrs = $7, state_text = $8, last_seen = now()
					RETURNING id::text`,
					d.tenantID, d.deviceID, key, clip(d.name+": "+r.Name, 200), r.Value, r.Unit, map[string]string{"source": d.name}, r.Text).Scan(&id)
				if err != nil {
					return err
				}
				if r.Value != nil {
					samples = append(samples, metrics.Sample{Name: "nocone_entity_value", Labels: map[string]string{"tenant": d.tenantID, "device": d.deviceID, "entity": id}, Value: *r.Value, At: at})
				}
			}
			// What the source no longer gives is removed. A source that couldn't be reached keeps its last readings.
			if _, err := tx.Exec(ctx, `DELETE FROM entities WHERE device_id = $1 AND kind = 'custom' AND key LIKE $2 AND NOT (key = ANY($3))`, d.deviceID, keyPrefix+d.id+":%", keys); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE metric_sources SET last_run_at = $2, last_error = $3, last_count = $4 WHERE id = $1`, d.id, at, message, len(readings))
		return err
	})
	if err != nil {
		return err
	}
	if len(samples) > 0 && s.writer != nil {
		return s.writer.Write(ctx, samples)
	}
	return nil
}

// HostPlaceholder in a template's address stands for each device's own address.
const HostPlaceholder = "{host}"

// CheckForTemplate checks a source a template copies to each of its devices. It belongs to no
// device yet, and its address may say {host}.
func CheckForTemplate(in *Input) error {
	in.URL = strings.TrimSpace(in.URL)
	probe := *in
	probe.DeviceID = "template"
	probe.URL = strings.ReplaceAll(in.URL, HostPlaceholder, "device.example.net")
	err := probe.validate()
	url := in.URL
	*in = probe
	in.DeviceID, in.URL = "", url
	return err
}

// Spec is what a source reads, as it is stored.
func Spec(in Input) ([]byte, error) { return specOf(in) }

// SealHeaders seals "Name: value" lines for storing, or returns nil for none.
func (s *Store) SealHeaders(text string) ([]byte, error) { return s.sealHeaders(text) }

// AddressFor puts a device's address in place of {host}, bracketing an IPv6 address.
func AddressFor(pattern, host string) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return strings.ReplaceAll(pattern, HostPlaceholder, host)
}

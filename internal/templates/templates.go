// Package templates bundles what to watch on a kind of device (custom OIDs, custom metric sources,
// alert rules and variable values) so that linking the template to devices, or to a device group,
// applies all of it. The sources a template names are copied onto each of its devices, and kept in
// step with it, so the reader that runs them needs to know nothing about templates.
package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/sources"
)

// ErrNotFound means there is no such template visible to the tenant.
var ErrNotFound = errors.New("template not found")

const (
	maxSources   = 20
	maxVariables = 50
)

// Source is a custom metric source a template copies to each of its devices.
type Source struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Kind        string             `json:"kind"`
	URL         string             `json:"url"`
	Headers     string             `json:"headers,omitempty"`
	KeepHeaders bool               `json:"keep_headers,omitempty"`
	HasHeaders  bool               `json:"has_headers"`
	IntervalS   int                `json:"interval_s"`
	Items       []sources.JSONItem `json:"items"`
	Prom        sources.PromSpec   `json:"prom"`
}

// Variable is a value for {$NAME} on the template's devices.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Template is what is applied to a kind of device.
type Template struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	CustomOIDIDs []string   `json:"custom_oid_ids"`
	Sources      []Source   `json:"sources"`
	Variables    []Variable `json:"variables"`
	DeviceIDs    []string   `json:"device_ids"`
	GroupIDs     []string   `json:"group_ids"`
	// Devices is how many devices it applies to, directly or through groups; Rules how many alert
	// rules belong to it.
	Devices   int       `json:"devices"`
	Rules     int       `json:"rules"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Store keeps templates.
type Store struct {
	pool    *pgxpool.Pool
	sources *sources.Store
}

// NewStore creates a Store. The sources store seals a template source's headers.
func NewStore(pool *pgxpool.Pool, src *sources.Store) *Store {
	return &Store{pool: pool, sources: src}
}

const columns = `t.id::text, t.name, t.description, t.updated_at,
	COALESCE((SELECT array_agg(o.custom_oid_id::text ORDER BY o.custom_oid_id) FROM template_oids o WHERE o.template_id = t.id), '{}'),
	COALESCE((SELECT array_agg(l.device_id::text ORDER BY l.device_id) FROM template_links l WHERE l.template_id = t.id AND l.device_id IS NOT NULL), '{}'),
	COALESCE((SELECT array_agg(l.group_id::text ORDER BY l.group_id) FROM template_links l WHERE l.template_id = t.id AND l.group_id IS NOT NULL), '{}'),
	(SELECT count(*) FROM template_devices d WHERE d.template_id = t.id),
	(SELECT count(*) FROM alert_rules r WHERE r.template_id = t.id)`

// List returns a tenant's templates.
func (s *Store) List(ctx context.Context, tenantID string) ([]Template, error) {
	out := []Template{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM templates t ORDER BY lower(t.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if err := withContents(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Get returns one template.
func (s *Store) Get(ctx context.Context, tenantID, id string) (Template, error) {
	var t Template
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		var err error
		t, err = scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM templates t WHERE t.id::text = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return withContents(ctx, tx, &t)
	})
	return t, err
}

func scan(row pgx.Row) (Template, error) {
	var t Template
	err := row.Scan(&t.ID, &t.Name, &t.Description, &t.UpdatedAt, &t.CustomOIDIDs, &t.DeviceIDs, &t.GroupIDs, &t.Devices, &t.Rules)
	return t, err
}

func withContents(ctx context.Context, tx pgx.Tx, t *Template) error {
	t.Sources, t.Variables = []Source{}, []Variable{}
	rows, err := tx.Query(ctx, `SELECT id::text, name, kind, url, headers IS NOT NULL, interval_s, spec FROM template_sources WHERE template_id = $1 ORDER BY lower(name)`, t.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var src Source
		var spec []byte
		if err := rows.Scan(&src.ID, &src.Name, &src.Kind, &src.URL, &src.HasHeaders, &src.IntervalS, &spec); err != nil {
			rows.Close()
			return err
		}
		src.Items = []sources.JSONItem{}
		if src.Kind == "json" {
			_ = json.Unmarshal(spec, &src.Items)
		} else {
			_ = json.Unmarshal(spec, &src.Prom)
		}
		t.Sources = append(t.Sources, src)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT name, value FROM template_variables WHERE template_id = $1 ORDER BY lower(name)`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v Variable
		if err := rows.Scan(&v.Name, &v.Value); err != nil {
			return err
		}
		t.Variables = append(t.Variables, v)
	}
	return rows.Err()
}

func (t *Template) check() error {
	t.Name, t.Description = strings.TrimSpace(t.Name), strings.TrimSpace(t.Description)
	switch {
	case t.Name == "" || len(t.Name) > 80:
		return auth.FormError("Give the template a name of up to 80 characters.")
	case len(t.Description) > 500:
		return auth.FormError("Keep the description to 500 characters.")
	case len(t.Sources) > maxSources:
		return auth.FormError(fmt.Sprintf("A template can have at most %d sources.", maxSources))
	case len(t.Variables) > maxVariables:
		return auth.FormError(fmt.Sprintf("A template can have at most %d variables.", maxVariables))
	}
	names := map[string]bool{}
	for i := range t.Sources {
		src := &t.Sources[i]
		in := sources.Input{Name: src.Name, Kind: src.Kind, URL: src.URL, Headers: src.Headers, IntervalS: src.IntervalS, Items: src.Items, Prom: src.Prom}
		if err := sources.CheckForTemplate(&in); err != nil {
			return auth.FormError(fmt.Sprintf("Source %q: %s", src.Name, err.Error()))
		}
		src.Name, src.URL, src.IntervalS, src.Items, src.Prom = in.Name, in.URL, in.IntervalS, in.Items, in.Prom
		if names[strings.ToLower(src.Name)] {
			return auth.FormError(fmt.Sprintf("Two sources are called %q. Give each its own name.", src.Name))
		}
		names[strings.ToLower(src.Name)] = true
	}
	seen := map[string]bool{}
	for i := range t.Variables {
		v := &t.Variables[i]
		v.Name = strings.ToUpper(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(v.Name), "{$"), "}"))
		v.Value = strings.TrimSpace(v.Value)
		if !variableName(v.Name) {
			return auth.FormError(fmt.Sprintf("%q isn't a variable name: start with a letter, then letters, digits, dots or underscores, up to 40.", v.Name))
		}
		if v.Value == "" || len(v.Value) > 200 {
			return auth.FormError(fmt.Sprintf("Give {$%s} a value of up to 200 characters.", v.Name))
		}
		if seen[v.Name] {
			return auth.FormError(fmt.Sprintf("{$%s} is set twice.", v.Name))
		}
		seen[v.Name] = true
	}
	return nil
}

func variableName(name string) bool {
	if name == "" || len(name) > 40 || !(name[0] >= 'A' && name[0] <= 'Z') {
		return false
	}
	for _, c := range name {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range list {
		if v = strings.TrimSpace(v); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Save creates a template, or replaces one's contents when it has an ID, and applies it at once.
func (s *Store) Save(ctx context.Context, user auth.User, ip string, t Template) (string, error) {
	if err := t.check(); err != nil {
		return "", err
	}
	sealed := make([][]byte, len(t.Sources))
	for i, src := range t.Sources {
		var err error
		if sealed[i], err = s.sources.SealHeaders(src.Headers); err != nil {
			return "", err
		}
	}
	t.CustomOIDIDs, t.DeviceIDs, t.GroupIDs = dedupe(t.CustomOIDIDs), dedupe(t.DeviceIDs), dedupe(t.GroupIDs)
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if t.ID == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO templates (tenant_id, name, description) VALUES ($1, $2, $3) RETURNING id::text`, user.TenantID, t.Name, t.Description).Scan(&t.ID); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE templates SET name = $2, description = $3, updated_at = now() WHERE id::text = $1`, t.ID, t.Name, t.Description)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return ErrNotFound
			}
		}
		if err := count(ctx, tx, `SELECT count(*) FROM custom_oids WHERE id::text = ANY($1)`, t.CustomOIDIDs, "One of the chosen custom OIDs no longer exists."); err != nil {
			return err
		}
		if err := count(ctx, tx, `SELECT count(*) FROM devices WHERE id::text = ANY($1)`, t.DeviceIDs, "One of the chosen devices no longer exists."); err != nil {
			return err
		}
		if err := count(ctx, tx, `SELECT count(*) FROM device_groups WHERE id::text = ANY($1)`, t.GroupIDs, "One of the chosen groups no longer exists."); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM template_oids WHERE template_id = $1`, `DELETE FROM template_links WHERE template_id = $1`, `DELETE FROM template_variables WHERE template_id = $1`} {
			if _, err := tx.Exec(ctx, q, t.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO template_oids (tenant_id, template_id, custom_oid_id) SELECT $1, $2, unnest($3::uuid[])`, user.TenantID, t.ID, t.CustomOIDIDs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO template_links (tenant_id, template_id, device_id) SELECT $1, $2, unnest($3::uuid[])`, user.TenantID, t.ID, t.DeviceIDs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO template_links (tenant_id, template_id, group_id) SELECT $1, $2, unnest($3::uuid[])`, user.TenantID, t.ID, t.GroupIDs); err != nil {
			return err
		}
		for _, v := range t.Variables {
			if _, err := tx.Exec(ctx, `INSERT INTO template_variables (tenant_id, template_id, name, value) VALUES ($1, $2, $3, $4)`, user.TenantID, t.ID, v.Name, v.Value); err != nil {
				return err
			}
		}
		kept := []string{}
		for i, src := range t.Sources {
			spec, err := sources.Spec(sources.Input{Kind: src.Kind, Items: src.Items, Prom: src.Prom})
			if err != nil {
				return err
			}
			id := ""
			if src.ID != "" {
				err = tx.QueryRow(ctx, `UPDATE template_sources SET name = $3, kind = $4, url = $5,
					headers = CASE WHEN $8 AND $6::bytea IS NULL THEN headers ELSE $6 END, interval_s = $7, spec = $9
					WHERE id::text = $1 AND template_id = $2 RETURNING id::text`, src.ID, t.ID, src.Name, src.Kind, src.URL, sealed[i], src.IntervalS, src.KeepHeaders, spec).Scan(&id)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}
			if id == "" {
				if err := tx.QueryRow(ctx, `INSERT INTO template_sources (tenant_id, template_id, name, kind, url, headers, interval_s, spec) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
					user.TenantID, t.ID, src.Name, src.Kind, src.URL, sealed[i], src.IntervalS, spec).Scan(&id); err != nil {
					return err
				}
			}
			kept = append(kept, id)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM template_sources WHERE template_id = $1 AND NOT id::text = ANY($2)`, t.ID, kept); err != nil {
			return err
		}
		if err := Apply(ctx, tx); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "template.save", t.Name, ip, map[string]any{
			"id": t.ID, "custom_oids": len(t.CustomOIDIDs), "sources": len(t.Sources), "variables": len(t.Variables), "devices": t.DeviceIDs, "groups": t.GroupIDs})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", auth.FormError("Another template already has that name.")
	}
	return t.ID, err
}

func count(ctx context.Context, tx pgx.Tx, query string, ids []string, problem string) error {
	var n int
	if err := tx.QueryRow(ctx, query, ids).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		return auth.FormError(problem)
	}
	return nil
}

// Delete removes a template, its rules, and what it put on its devices.
func (s *Store) Delete(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM templates WHERE id::text = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := Apply(ctx, tx); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "template.delete", name, ip, map[string]any{"id": id})
	})
}

// Apply brings every device in step with its templates: a copy of each template source on each
// device the template covers, no copies anywhere else, and no readings left from sources or
// custom OIDs a device no longer has. It works on whatever the transaction can see, so in a
// tenant it applies that tenant's templates, and as the system everyone's.
func Apply(ctx context.Context, tx pgx.Tx) error {
	steps := []string{
		// Copies to add, or to change after the template changed.
		`INSERT INTO metric_sources (tenant_id, device_id, name, kind, url, headers, interval_s, spec, enabled, created_by, template_source_id)
		SELECT s.tenant_id, d.id, s.name, s.kind,
			replace(s.url, '{host}', CASE WHEN d.host LIKE '%:%' AND d.host NOT LIKE '[%' THEN '[' || d.host || ']' ELSE d.host END),
			s.headers, s.interval_s, s.spec, true, 'template', s.id
		FROM template_sources s JOIN template_devices t ON t.template_id = s.template_id JOIN devices d ON d.id = t.device_id
		ON CONFLICT (template_source_id, device_id) WHERE template_source_id IS NOT NULL DO UPDATE
			SET name = EXCLUDED.name, kind = EXCLUDED.kind, url = EXCLUDED.url, headers = EXCLUDED.headers, interval_s = EXCLUDED.interval_s, spec = EXCLUDED.spec, next_run_at = now()
			WHERE (metric_sources.name, metric_sources.kind, metric_sources.url, metric_sources.interval_s, metric_sources.spec) IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.kind, EXCLUDED.url, EXCLUDED.interval_s, EXCLUDED.spec)
				OR metric_sources.headers IS DISTINCT FROM EXCLUDED.headers`,
		// Copies on devices the template no longer covers.
		`DELETE FROM metric_sources m WHERE m.template_source_id IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM template_sources s JOIN template_devices t ON t.template_id = s.template_id
			WHERE s.id = m.template_source_id AND t.device_id = m.device_id)`,
		// Readings of sources that are gone.
		`DELETE FROM entities e WHERE e.kind = 'custom' AND e.key LIKE 'src:%' AND NOT EXISTS (
			SELECT 1 FROM metric_sources m WHERE m.device_id = e.device_id AND m.id::text = split_part(e.key, ':', 2))`,
		// Readings of custom OIDs a device is no longer given, directly or by a template.
		`DELETE FROM entities e WHERE e.kind = 'custom' AND e.key LIKE 'custom-%'
			AND NOT EXISTS (SELECT 1 FROM device_custom_oids d WHERE d.device_id = e.device_id AND 'custom-' || d.custom_oid_id = e.key)
			AND NOT EXISTS (SELECT 1 FROM template_oids o JOIN template_devices t ON t.template_id = o.template_id
				WHERE t.device_id = e.device_id AND 'custom-' || o.custom_oid_id = e.key)`,
	}
	for _, q := range steps {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// Run applies everyone's templates every minute until ctx ends, so a device that joins or leaves
// a linked group, or is added or removed, is brought in step without anyone saving a template.
func (s *Store) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error { return Apply(ctx, tx) }); err != nil && ctx.Err() == nil {
			slog.Error("apply templates", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

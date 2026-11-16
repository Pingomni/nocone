package templates

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/sources"
)

// Format names a template file, so another kind of file is refused rather than half read.
const Format = "nocone-template"

// File is a template as it is exported and imported. It carries what to watch, not where:
// devices and groups stay behind, and so do source headers, which may hold keys.
type File struct {
	Format      string       `json:"format"`
	Version     int          `json:"version"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	CustomOIDs  []FileOID    `json:"custom_oids"`
	Sources     []FileSource `json:"sources"`
	Variables   []Variable   `json:"variables"`
	Rules       []FileRule   `json:"rules"`
}

// FileOID is a custom OID in a template file.
type FileOID struct {
	Name        string  `json:"name"`
	OID         string  `json:"oid"`
	Counter     bool    `json:"counter,omitempty"`
	Unit        string  `json:"unit,omitempty"`
	Scale       float64 `json:"scale,omitempty"`
	Description string  `json:"description,omitempty"`
}

// FileSource is a custom metric source in a template file.
type FileSource struct {
	Name      string             `json:"name"`
	Kind      string             `json:"kind"`
	URL       string             `json:"url"`
	IntervalS int                `json:"interval_s"`
	Items     []sources.JSONItem `json:"items,omitempty"`
	Prom      *sources.PromSpec  `json:"prom,omitempty"`
}

// FileRule is an alert rule in a template file, as raw JSON in the shape the rules API takes, so
// that the alert package checks it the same way as one typed in.
type FileRule = json.RawMessage

// Export writes a template out as a file. rules are its alert rules, already shaped for a file.
func (s *Store) Export(ctx context.Context, tenantID, id string, rules []FileRule) (File, error) {
	t, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return File{}, err
	}
	f := File{Format: Format, Version: 1, Name: t.Name, Description: t.Description, CustomOIDs: []FileOID{}, Sources: []FileSource{}, Variables: t.Variables, Rules: rules}
	err = db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT name, oid, counter, unit, scale, description FROM custom_oids WHERE id::text = ANY($1) ORDER BY lower(name)`, t.CustomOIDIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o FileOID
			if err := rows.Scan(&o.Name, &o.OID, &o.Counter, &o.Unit, &o.Scale, &o.Description); err != nil {
				return err
			}
			f.CustomOIDs = append(f.CustomOIDs, o)
		}
		return rows.Err()
	})
	for _, src := range t.Sources {
		fs := FileSource{Name: src.Name, Kind: src.Kind, URL: src.URL, IntervalS: src.IntervalS, Items: src.Items}
		if src.Kind == "prometheus" {
			prom := src.Prom
			fs.Prom = &prom
		}
		f.Sources = append(f.Sources, fs)
	}
	if f.Rules == nil {
		f.Rules = []FileRule{}
	}
	return f, err
}

// Check reads a file's shape and says what is wrong with it, before anything is created.
func (f *File) Check() error {
	if f.Format != Format {
		return auth.FormError("That isn't a NOCOne template file.")
	}
	if f.Version != 1 {
		return auth.FormError("That template file was made by a newer NOCOne. Update this server first.")
	}
	if len(f.CustomOIDs) > 100 || len(f.Rules) > 50 {
		return auth.FormError("That template file is too large: at most 100 custom OIDs and 50 rules.")
	}
	for i := range f.CustomOIDs {
		o := device.CustomOID{Name: f.CustomOIDs[i].Name, OID: f.CustomOIDs[i].OID, Unit: f.CustomOIDs[i].Unit, Scale: f.CustomOIDs[i].Scale, Description: f.CustomOIDs[i].Description}
		if err := o.Check(); err != nil {
			return auth.FormError(fmt.Sprintf("Custom OID %q: %s", f.CustomOIDs[i].Name, err.Error()))
		}
	}
	t := f.template()
	return t.check()
}

func (f *File) template() Template {
	t := Template{Name: f.Name, Description: f.Description, Variables: f.Variables}
	for _, src := range f.Sources {
		s := Source{Name: src.Name, Kind: src.Kind, URL: src.URL, IntervalS: src.IntervalS, Items: src.Items}
		if src.Prom != nil {
			s.Prom = *src.Prom
		}
		t.Sources = append(t.Sources, s)
	}
	return t
}

// Import creates a template from a file, under name if given. Custom OIDs already here with the
// same OID are used as they are; others are added. It returns the new template's ID. Rules are
// left to the caller, who checks them as rules.
func (s *Store) Import(ctx context.Context, user auth.User, ip string, f File, name string) (string, error) {
	if strings.TrimSpace(name) != "" {
		f.Name = name
	}
	if err := f.Check(); err != nil {
		return "", err
	}
	t := f.template()
	var exists bool
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM templates WHERE lower(name) = lower($1))`, strings.TrimSpace(t.Name)).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		for _, o := range f.CustomOIDs {
			oid := strings.TrimPrefix(strings.TrimSpace(o.OID), ".")
			var id string
			err := tx.QueryRow(ctx, `SELECT id::text FROM custom_oids WHERE oid = $1 AND counter = $2 ORDER BY created_at LIMIT 1`, oid, o.Counter).Scan(&id)
			if err == pgx.ErrNoRows {
				var n int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM custom_oids`).Scan(&n); err != nil {
					return err
				}
				if n >= device.MaxCustomOIDs {
					return auth.FormError("There's no room for the template's custom OIDs: 200 is the most. Remove some you don't use first.")
				}
				name := strings.TrimSpace(o.Name)
				var taken bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM custom_oids WHERE name = $1)`, name).Scan(&taken); err != nil {
					return err
				}
				if taken {
					name = clip(name, 80-len(t.Name)-3) + " (" + t.Name + ")"
				}
				scale := o.Scale
				if scale == 0 {
					scale = 1
				}
				err = tx.QueryRow(ctx, `INSERT INTO custom_oids (tenant_id, name, oid, counter, unit, scale, description) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
					user.TenantID, name, oid, o.Counter, strings.TrimSpace(o.Unit), scale, strings.TrimSpace(o.Description)).Scan(&id)
			}
			if err != nil {
				return err
			}
			t.CustomOIDIDs = append(t.CustomOIDIDs, id)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if exists {
		return "", auth.FormError(fmt.Sprintf("There is already a template called %q. Give this one another name.", strings.TrimSpace(t.Name)))
	}
	return s.Save(ctx, user, ip, t)
}

func clip(s string, n int) string {
	if n < 1 {
		n = 1
	}
	if len(s) <= n {
		return s
	}
	return s[:n]
}

//go:embed examples/*.json
var examples embed.FS

// Example is a ready-made template that ships with NOCOne.
type Example struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CustomOIDs  int    `json:"custom_oids"`
	Sources     int    `json:"sources"`
	Rules       int    `json:"rules"`
	Variables   int    `json:"variables"`
}

// Examples lists the ready-made templates.
func Examples() []Example {
	entries, _ := examples.ReadDir("examples")
	out := []Example{}
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		f, err := LoadExample(id)
		if err != nil {
			continue
		}
		out = append(out, Example{ID: id, Name: f.Name, Description: f.Description, CustomOIDs: len(f.CustomOIDs), Sources: len(f.Sources), Rules: len(f.Rules), Variables: len(f.Variables)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LoadExample reads one ready-made template.
func LoadExample(id string) (File, error) {
	var f File
	if strings.ContainsAny(id, "/\\.") || id == "" {
		return f, auth.FormError("There is no such example.")
	}
	data, err := examples.ReadFile(path.Join("examples", id+".json"))
	if err != nil {
		return f, auth.FormError("There is no such example.")
	}
	return f, json.Unmarshal(data, &f)
}

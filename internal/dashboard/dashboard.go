// Package dashboard keeps people's dashboards. Each belongs to its owner and can be shared with the
// rest of the tenant. Widgets ask for their data through the ordinary API, so sharing a dashboard
// never shows anyone data their own access doesn't allow.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// ErrNotFound means it doesn't exist, or isn't this person's to see or change.
var ErrNotFound = errors.New("dashboard not found")

// Widget is one placed card. Config is whatever that kind of widget was set up with.
type Widget struct {
	ID     string          `json:"id"`
	Widget string          `json:"widget"`
	X      int             `json:"x"`
	Y      int             `json:"y"`
	W      int             `json:"w"`
	H      int             `json:"h"`
	Config json.RawMessage `json:"config,omitempty"`
}

// Dashboard is a named page of widgets.
type Dashboard struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Shared    bool      `json:"shared"`
	Owner     string    `json:"owner"`
	Mine      bool      `json:"mine"`
	CanEdit   bool      `json:"can_edit"`
	Layout    []Widget  `json:"layout"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Input is what someone saves.
type Input struct {
	Name   string   `json:"name"`
	Shared bool     `json:"shared"`
	Layout []Widget `json:"layout"`
}

const (
	maxWidgets    = 60
	maxConfig     = 8 << 10
	maxDashboards = 100
)

// Validate checks a dashboard before it's stored.
func (d *Input) Validate() error {
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" || len(d.Name) > 80 {
		return auth.FormError("Enter a name of up to 80 characters.")
	}
	if len(d.Layout) > maxWidgets {
		return auth.FormError("A dashboard can have up to 60 widgets.")
	}
	if d.Layout == nil {
		d.Layout = []Widget{}
	}
	seen := map[string]bool{}
	for i := range d.Layout {
		w := &d.Layout[i]
		if w.ID == "" || len(w.ID) > 64 || seen[w.ID] || w.Widget == "" || len(w.Widget) > 40 {
			return auth.FormError("That layout isn't valid.")
		}
		seen[w.ID] = true
		if w.X < 0 || w.X > 11 || w.Y < 0 || w.Y > 10000 || w.W < 1 || w.W > 12 || w.H < 1 || w.H > 60 {
			return auth.FormError("That layout isn't valid.")
		}
		if len(w.Config) > maxConfig {
			return auth.FormError("A widget's settings are too long.")
		}
		if len(w.Config) > 0 {
			var settings map[string]any
			if err := json.Unmarshal(w.Config, &settings); err != nil {
				return auth.FormError("A widget's settings aren't valid.")
			}
		}
	}
	return nil
}

// Store keeps dashboards.
type Store struct{ pool *pgxpool.Pool }

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// canManageShared lets an administrator look after dashboards shared with everyone.
func canManageShared(user auth.User) bool { return user.Role == "admin" }

// List gives someone's own dashboards, then what's been shared with them.
func (s *Store) List(ctx context.Context, user auth.User) ([]Dashboard, error) {
	out := []Dashboard{}
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.id::text, d.name, d.shared, COALESCE((SELECT COALESCE(NULLIF(u.display_name, ''), u.username) FROM users u WHERE u.id = d.owner_id), ''), d.owner_id = $1, d.layout, d.updated_at
			FROM dashboards d WHERE d.owner_id = $1 OR d.shared
			ORDER BY d.owner_id = $1 DESC, lower(d.name), d.created_at`, user.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Dashboard
			if err := rows.Scan(&d.ID, &d.Name, &d.Shared, &d.Owner, &d.Mine, &d.Layout, &d.UpdatedAt); err != nil {
				return err
			}
			d.CanEdit = d.Mine || (d.Shared && canManageShared(user))
			if d.Layout == nil {
				d.Layout = []Widget{}
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Create adds a dashboard for this person, and gives its ID.
func (s *Store) Create(ctx context.Context, user auth.User, in Input) (string, error) {
	var id string
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var mine int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM dashboards WHERE owner_id = $1`, user.ID).Scan(&mine); err != nil {
			return err
		}
		if mine >= maxDashboards {
			return auth.FormError("You can have up to 100 dashboards.")
		}
		return tx.QueryRow(ctx, `INSERT INTO dashboards (tenant_id, owner_id, name, shared, layout) VALUES ($1, $2, $3, $4, $5) RETURNING id::text`,
			user.TenantID, user.ID, in.Name, in.Shared, in.Layout).Scan(&id)
	})
	return id, err
}

// Update saves a dashboard this person may change.
func (s *Store) Update(ctx context.Context, user auth.User, id string, in Input) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE dashboards SET name = $2, shared = $3, layout = $4, updated_at = now()
			WHERE id = $1 AND (owner_id = $5 OR (shared AND $6))`, id, in.Name, in.Shared, in.Layout, user.ID, canManageShared(user))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// Delete removes a dashboard this person may change.
func (s *Store) Delete(ctx context.Context, user auth.User, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM dashboards WHERE id = $1 AND (owner_id = $2 OR (shared AND $3))`, id, user.ID, canManageShared(user))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// OverviewLayout is how this person has arranged their overview page. Nil means they haven't, and get
// the standard arrangement, which can improve without overwriting anyone's choices.
// home is the tenant the account belongs to: someone's arrangement of the overview goes with them
// into any tenant they work in.
func home(user auth.User) string {
	if user.HomeTenantID != "" {
		return user.HomeTenantID
	}
	return user.TenantID
}

func (s *Store) OverviewLayout(ctx context.Context, user auth.User) ([]Widget, error) {
	var layout []Widget
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT overview_layout FROM users WHERE id = $1 AND tenant_id = $2`, user.ID, home(user)).Scan(&layout)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return layout, err
}

// SaveOverviewLayout keeps this person's arrangement. Removing every module is a valid choice.
func (s *Store) SaveOverviewLayout(ctx context.Context, user auth.User, layout []Widget) error {
	in := Input{Name: "Overview", Layout: layout}
	if err := in.Validate(); err != nil {
		return err
	}
	return s.setOverviewLayout(ctx, user, in.Layout)
}

// ResetOverviewLayout goes back to the standard arrangement.
func (s *Store) ResetOverviewLayout(ctx context.Context, user auth.User) error {
	return s.setOverviewLayout(ctx, user, nil)
}

func (s *Store) setOverviewLayout(ctx context.Context, user auth.User, layout []Widget) error {
	var value any
	if layout != nil {
		value = layout
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE users SET overview_layout = $3 WHERE id = $1 AND tenant_id = $2`, user.ID, home(user), value)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

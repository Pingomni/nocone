package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Preferences are one person's own choices of how NOCOne looks for them. They follow the person
// to any browser, and change nothing for anyone else.
type Preferences struct {
	// TZ shows times in this timezone; empty means the browser's.
	TZ string `json:"tz"`
	// Clock is "12" or "24"; empty means the browser's habit.
	Clock string `json:"clock"`
	// Units is "bytes" to show traffic in bytes a second; anything else is bits.
	Units string `json:"units"`
	// StartPage is where signing in lands.
	StartPage string `json:"start_page"`
	// Views are saved table views, by table.
	Views map[string][]SavedView `json:"views"`
}

// SavedView is a named search, sort and choice of columns for one table.
type SavedView struct {
	Name  string          `json:"name"`
	State json.RawMessage `json:"state"`
}

var (
	startPages   = []string{"", "/", "/alerts", "/problems", "/devices", "/map", "/dashboard"}
	dashboardURL = regexp.MustCompile(`^/dashboard\?d=[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	tableID      = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

const (
	maxViewTables   = 40
	maxViewsPerPage = 20
	maxViewState    = 4096
)

// Check tidies preferences and says what's wrong with them, if anything.
func (p *Preferences) Check() error {
	if p.TZ != "" {
		if _, err := time.LoadLocation(p.TZ); err != nil || len(p.TZ) > 64 {
			return FormError("Choose a timezone from the list.")
		}
	}
	if p.Clock != "" && p.Clock != "12" && p.Clock != "24" {
		return FormError("Choose a 12-hour or 24-hour clock.")
	}
	if p.Units != "" && p.Units != "bits" && p.Units != "bytes" {
		return FormError("Choose bits or bytes.")
	}
	if !slices.Contains(startPages, p.StartPage) && !dashboardURL.MatchString(p.StartPage) {
		return FormError("Choose a start page from the list.")
	}
	if len(p.Views) > maxViewTables {
		return FormError("That's too many saved views.")
	}
	for table, views := range p.Views {
		if !tableID.MatchString(table) {
			return FormError("Saved views belong to a table that doesn't exist.")
		}
		if len(views) > maxViewsPerPage {
			return FormError(fmt.Sprintf("A table can have up to %d saved views.", maxViewsPerPage))
		}
		names := map[string]bool{}
		for i, v := range views {
			v.Name = strings.TrimSpace(v.Name)
			if v.Name == "" || len(v.Name) > 60 {
				return FormError("Give each view a name of up to 60 characters.")
			}
			if names[strings.ToLower(v.Name)] {
				return FormError(fmt.Sprintf("There's already a view called %q.", v.Name))
			}
			names[strings.ToLower(v.Name)] = true
			if len(v.State) > maxViewState || !json.Valid(v.State) {
				return FormError("A saved view isn't valid.")
			}
			views[i] = v
		}
		if len(views) == 0 {
			delete(p.Views, table)
		}
	}
	return nil
}

// Preferences reads a person's preferences.
func (s *Service) Preferences(ctx context.Context, user User) (Preferences, error) {
	var p Preferences
	err := s.pool.QueryRow(ctx, `SELECT preferences FROM users WHERE id = $1`, user.ID).Scan(&p)
	if p.Views == nil {
		p.Views = map[string][]SavedView{}
	}
	return p, err
}

// SavePreferences stores a person's preferences.
func (s *Service) SavePreferences(ctx context.Context, user User, p Preferences) (Preferences, error) {
	if err := p.Check(); err != nil {
		return p, err
	}
	if p.Views == nil {
		p.Views = map[string][]SavedView{}
	}
	_, err := s.pool.Exec(ctx, `UPDATE users SET preferences = $2, updated_at = now() WHERE id = $1`, user.ID, p)
	return p, err
}

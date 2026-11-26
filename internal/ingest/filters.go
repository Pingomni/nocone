package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/textmatch"
)

// Syslog filters run on each message as it arrives, before it's stored: one drops it, another
// changes its severity. The first filter that matches decides. How many messages each caught is
// counted in memory and added to the database with the regular settings refresh.

// Filter actions.
const (
	FilterDrop     = "drop"
	FilterSeverity = "severity"
)

// ErrUnknownFilter is returned for a filter that doesn't exist in this tenant.
var ErrUnknownFilter = errors.New("unknown syslog filter")

// SyslogFilter is one filter as people see it.
type SyslogFilter struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	TextPattern string     `json:"text_pattern"`
	AppPattern  string     `json:"app_pattern"`
	DeviceID    string     `json:"device_id"`
	DeviceName  string     `json:"device_name"`
	Action      string     `json:"action"`
	Severity    *int       `json:"severity"`
	Hits        int64      `json:"hits"`
	LastHitAt   *time.Time `json:"last_hit_at"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	text, app   textmatch.Pattern
}

func (f *SyslogFilter) compile() error {
	var err error
	if f.text, err = textmatch.Compile(f.TextPattern); err != nil {
		return err
	}
	f.app, err = textmatch.Compile(f.AppPattern)
	return err
}

// Filters run on the receiver every tenant shares, so their cost is bounded: how many a tenant may
// have, how many wildcards a pattern may hold, and how much of a message they look at.
const (
	maxFiltersPerTenant = 50
	maxWildcards        = 8
	matchPrefix         = 4096
)

// Matches says whether a message from a device is one the filter is about. Only the start of a long
// message is looked at.
func (f *SyslogFilter) Matches(deviceID string, msg Message) bool {
	text := msg.Text
	if len(text) > matchPrefix {
		text = strings.ToValidUTF8(text[:matchPrefix], "")
	}
	return (f.DeviceID == "" || f.DeviceID == deviceID) && f.text.Match(text) && f.app.Match(msg.App)
}

// Validate checks a new filter, naming it after what it matches if no name was given.
func (f *SyslogFilter) Validate() error {
	f.Label = strings.TrimSpace(f.Label)
	f.TextPattern = strings.TrimSpace(f.TextPattern)
	f.AppPattern = strings.TrimSpace(f.AppPattern)
	switch f.Action {
	case FilterDrop:
		f.Severity = nil
	case FilterSeverity:
		if f.Severity == nil || *f.Severity < 0 || *f.Severity > 7 {
			return auth.FormError("Choose the severity to give these messages.")
		}
	default:
		return auth.FormError("Choose what the filter does.")
	}
	if f.TextPattern == "" && f.AppPattern == "" {
		return auth.FormError("Give some text or a program to match, or the filter would catch every message.")
	}
	if len(f.Label) > 80 || len(f.TextPattern) > 300 || len(f.AppPattern) > 100 {
		return auth.FormError("That's too long.")
	}
	if strings.Count(f.TextPattern, "*")+strings.Count(f.TextPattern, "?") > maxWildcards ||
		strings.Count(f.AppPattern, "*")+strings.Count(f.AppPattern, "?") > maxWildcards {
		return auth.FormError(fmt.Sprintf("Use at most %d wildcards in a pattern.", maxWildcards))
	}
	if err := f.compile(); err != nil {
		return auth.FormError("That pattern isn't valid.")
	}
	if f.Label == "" {
		var parts []string
		if f.TextPattern != "" {
			parts = append(parts, "“"+f.TextPattern+"”")
		}
		if f.AppPattern != "" {
			parts = append(parts, "from "+f.AppPattern)
		}
		f.Label = "Messages " + strings.Join(parts, " ")
	}
	return nil
}

// filters is what the receiver applies, by tenant, and what it has caught since the last flush.
type filters struct {
	mu     sync.RWMutex
	byTeam map[string][]SyslogFilter
	hitsMu sync.Mutex
	hits   map[string]int64
}

func (f *filters) set(list map[string][]SyslogFilter) {
	f.mu.Lock()
	f.byTeam = list
	f.mu.Unlock()
}

// apply runs a tenant's filters on a message. It reports whether to keep it, and may change its
// severity.
func (f *filters) apply(ref deviceRef, msg *Message) bool {
	f.mu.RLock()
	list := f.byTeam[ref.tenantID]
	f.mu.RUnlock()
	for i := range list {
		if !list[i].Matches(ref.deviceID, *msg) {
			continue
		}
		f.hitsMu.Lock()
		if f.hits == nil {
			f.hits = map[string]int64{}
		}
		f.hits[list[i].ID]++
		f.hitsMu.Unlock()
		if list[i].Action == FilterDrop {
			return false
		}
		msg.Severity = *list[i].Severity
		return true
	}
	return true
}

func (f *filters) takeHits() map[string]int64 {
	f.hitsMu.Lock()
	defer f.hitsMu.Unlock()
	out := f.hits
	f.hits = nil
	return out
}

// refreshFilters adds up what filters caught and reads them again, for every tenant.
func refreshFilters(ctx context.Context, pool *pgxpool.Pool, f *filters) error {
	hits := f.takeHits()
	byTeam := map[string][]SyslogFilter{}
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		for id, n := range hits {
			if _, err := tx.Exec(ctx, `UPDATE syslog_filters SET hits = hits + $2, last_hit_at = now() WHERE id = $1`, id, n); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT id::text, tenant_id::text, text_pattern, app_pattern, COALESCE(device_id::text, ''), action, severity FROM syslog_filters ORDER BY created_at`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x SyslogFilter
			var tenant string
			if err := rows.Scan(&x.ID, &tenant, &x.TextPattern, &x.AppPattern, &x.DeviceID, &x.Action, &x.Severity); err != nil {
				return err
			}
			if err := x.compile(); err != nil {
				slog.Warn("syslog filter", "id", x.ID, "error", err)
				continue
			}
			byTeam[tenant] = append(byTeam[tenant], x)
		}
		return rows.Err()
	})
	if err != nil {
		// Keep the counts for next time rather than lose them.
		f.hitsMu.Lock()
		for id, n := range hits {
			if f.hits == nil {
				f.hits = map[string]int64{}
			}
			f.hits[id] += n
		}
		f.hitsMu.Unlock()
		return err
	}
	f.set(byTeam)
	return nil
}

// ListSyslogFilters gives a tenant's filters in the order they're tried.
func ListSyslogFilters(ctx context.Context, tx pgx.Tx) ([]SyslogFilter, error) {
	rows, err := tx.Query(ctx, `
		SELECT f.id::text, f.label, f.text_pattern, f.app_pattern, COALESCE(f.device_id::text, ''),
		       COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''), f.action, f.severity, f.hits, f.last_hit_at, f.created_by_name, f.created_at
		FROM syslog_filters f LEFT JOIN devices d ON d.id = f.device_id ORDER BY f.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyslogFilter{}
	for rows.Next() {
		var x SyslogFilter
		if err := rows.Scan(&x.ID, &x.Label, &x.TextPattern, &x.AppPattern, &x.DeviceID, &x.DeviceName, &x.Action, &x.Severity, &x.Hits, &x.LastHitAt, &x.CreatedBy, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AddSyslogFilter saves a filter. It applies to messages arriving from within about half a minute.
func AddSyslogFilter(ctx context.Context, tx pgx.Tx, user auth.User, ip string, f SyslogFilter) (string, error) {
	if err := f.Validate(); err != nil {
		return "", err
	}
	if f.DeviceID != "" {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1::uuid)`, f.DeviceID).Scan(&ok); err != nil || !ok {
			return "", auth.FormError("That device doesn't exist.")
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM syslog_filters`).Scan(&count); err != nil {
		return "", err
	}
	if count >= maxFiltersPerTenant {
		return "", auth.FormError(fmt.Sprintf("You can have at most %d syslog filters. Delete one first.", maxFiltersPerTenant))
	}
	var id string
	err := tx.QueryRow(ctx, `
		INSERT INTO syslog_filters (tenant_id, label, text_pattern, app_pattern, device_id, action, severity, created_by_name)
		VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, NULLIF($4, '')::uuid, $5, $6, $7) RETURNING id::text`,
		f.Label, f.TextPattern, f.AppPattern, f.DeviceID, f.Action, f.Severity, user.Username).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "syslog_filter.add", f.Label, ip, map[string]any{"text": f.TextPattern, "app": f.AppPattern, "action": f.Action, "severity": f.Severity, "device": f.DeviceID})
}

// DeleteSyslogFilter removes a filter.
func DeleteSyslogFilter(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string) error {
	var label string
	err := tx.QueryRow(ctx, `DELETE FROM syslog_filters WHERE id = $1 RETURNING label`, id).Scan(&label)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknownFilter
	}
	if err != nil {
		return err
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "syslog_filter.delete", label, ip, nil)
}

// FilterPreview is how a filter would have done on recent messages.
type FilterPreview struct {
	Checked  int      `json:"checked"`
	Matched  int      `json:"matched"`
	Examples []string `json:"examples"`
}

// PreviewSyslogFilter tries a filter on the latest stored messages.
func PreviewSyslogFilter(ctx context.Context, tx pgx.Tx, f SyslogFilter, limit int) (FilterPreview, error) {
	out := FilterPreview{Examples: []string{}}
	if err := f.Validate(); err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, `SELECT COALESCE(device_id::text, ''), app, message FROM syslog_messages ORDER BY at DESC LIMIT $1`, limit)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID string
		var msg Message
		if err := rows.Scan(&deviceID, &msg.App, &msg.Text); err != nil {
			return out, err
		}
		out.add(f, deviceID, msg)
	}
	return out, rows.Err()
}

// add counts one message against a filter, keeping the first few that match as examples.
func (p *FilterPreview) add(f SyslogFilter, deviceID string, msg Message) {
	p.Checked++
	if !f.Matches(deviceID, msg) {
		return
	}
	p.Matched++
	if len(p.Examples) < 5 {
		text := msg.Text
		if len(text) > 140 {
			text = text[:137] + "..."
		}
		p.Examples = append(p.Examples, fmt.Sprintf("%s%s", prefix(msg.App), text))
	}
}

func prefix(app string) string {
	if app == "" {
		return ""
	}
	return app + ": "
}

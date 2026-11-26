package ingest

import (
	"context"
	"hash/fnv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/logstore"
)

// Logs reads stored messages from wherever this installation keeps them: the log store when
// there is one, PostgreSQL otherwise.
type Logs struct {
	Pool  *pgxpool.Pool
	Store *logstore.Client
}

// removedDevice names messages whose device has been deleted since. The database removes a
// device's messages with it; a log store keeps them until they age out.
const removedDevice = "Removed device"

// logView is what the person asking may see in the log store, which doesn't know about tenants'
// settings or device groups by itself.
type logView struct {
	names map[string]string
	// devices is nil for someone who sees the whole tenant.
	devices []string
	since   time.Time
}

func (l Logs) view(ctx context.Context, tenantID string, now time.Time) (logView, error) {
	v := logView{names: map[string]string{}}
	days := DefaultSyslogDays
	err := db.InTenant(ctx, l.Pool, tenantID, func(tx pgx.Tx) error {
		// Row-level security leaves out devices outside the person's groups.
		rows, err := tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) FROM devices d`)
		if err != nil {
			return err
		}
		var id, name string
		if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error { v.names[id] = name; return nil }); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT COALESCE(syslog_retention_days, $2) FROM tenants WHERE id = $1`, tenantID, DefaultSyslogDays).Scan(&days)
	})
	if err != nil {
		return v, err
	}
	if db.Scoped(ctx) {
		v.devices = make([]string, 0, len(v.names))
		for id := range v.names {
			v.devices = append(v.devices, id)
		}
	}
	// The store has one retention for everyone, so a tenant's own shorter one is applied here.
	v.since = now.AddDate(0, 0, -days)
	return v, nil
}

func (v logView) entries(found []logstore.Entry) []LogEntry {
	out := make([]LogEntry, 0, len(found))
	for i, e := range found {
		name, ok := v.names[e.DeviceID]
		if !ok {
			name = removedDevice
		}
		// The store has no row numbers. The page only needs each row to have its own, and one
		// that fits a browser's whole numbers.
		h := fnv.New64a()
		_, _ = h.Write([]byte(e.DeviceID + e.At.Format(time.RFC3339Nano) + e.Text))
		id := int64(h.Sum64()>>12)&^0xffff | int64(i&0xffff)
		out = append(out, LogEntry{ID: id, DeviceID: e.DeviceID, DeviceName: name, Severity: e.Severity, Facility: e.Facility, App: e.App, Message: e.Text, At: e.At})
	}
	return out
}

// Page returns a page of messages, newest first, and how many match, up to maxCounted.
func (l Logs) Page(ctx context.Context, tenantID string, f LogSearch) ([]LogEntry, int, error) {
	if l.Store == nil {
		return SearchLogPage(ctx, l.Pool, tenantID, f)
	}
	v, err := l.view(ctx, tenantID, time.Now())
	if err != nil {
		return nil, 0, err
	}
	search := logstore.Search{TenantID: tenantID, DeviceID: f.DeviceID, Devices: v.devices, Query: f.Query, MaxSeverity: f.MaxSeverity, From: v.since}
	if f.From != nil && f.From.After(v.since) {
		search.From = *f.From
	}
	if f.To != nil {
		search.To = *f.To
	}
	total, err := l.Store.Count(ctx, search)
	if err != nil {
		return nil, 0, err
	}
	if total == 0 || f.Offset >= total {
		return []LogEntry{}, min(total, maxCounted), nil
	}
	found, err := l.Store.Find(ctx, search, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	return v.entries(found), min(total, maxCounted), nil
}

// Recent returns the newest matching messages.
func (l Logs) Recent(ctx context.Context, tenantID string, f LogFilter) ([]LogEntry, error) {
	if l.Store == nil {
		return SearchLogs(ctx, l.Pool, tenantID, f)
	}
	v, err := l.view(ctx, tenantID, time.Now())
	if err != nil {
		return nil, err
	}
	found, err := l.Store.Find(ctx, logstore.Search{TenantID: tenantID, DeviceID: f.DeviceID, Devices: v.devices, Query: f.Query, MaxSeverity: f.MaxSeverity, From: v.since}, f.Limit, 0)
	if err != nil {
		return nil, err
	}
	return v.entries(found), nil
}

// Preview tries a filter on the latest stored messages.
func (l Logs) Preview(ctx context.Context, tenantID string, f SyslogFilter, limit int) (FilterPreview, error) {
	if l.Store == nil {
		var out FilterPreview
		err := db.InTenant(ctx, l.Pool, tenantID, func(tx pgx.Tx) error {
			var err error
			out, err = PreviewSyslogFilter(ctx, tx, f, limit)
			return err
		})
		return out, err
	}
	out := FilterPreview{Examples: []string{}}
	if err := f.Validate(); err != nil {
		return out, err
	}
	v, err := l.view(ctx, tenantID, time.Now())
	if err != nil {
		return out, err
	}
	found, err := l.Store.Find(ctx, logstore.Search{TenantID: tenantID, Devices: v.devices, MaxSeverity: 7, From: v.since}, limit, 0)
	if err != nil {
		return out, err
	}
	for _, e := range found {
		out.add(f, e.DeviceID, Message{App: e.App, Text: e.Text})
	}
	return out, nil
}

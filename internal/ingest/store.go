package ingest

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// LogEntry is a syslog message as shown to users.
type LogEntry struct {
	ID         int64     `json:"id"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Severity   int       `json:"severity"`
	Facility   int       `json:"facility"`
	App        string    `json:"app"`
	Message    string    `json:"message"`
	At         time.Time `json:"at"`
}

// LogFilter narrows a syslog search.
type LogFilter struct {
	Query       string
	MaxSeverity int // show this severity and worse; 7 shows everything
	DeviceID    string
	Limit       int
}

// SearchLogs finds messages, newest first.
func SearchLogs(ctx context.Context, pool *pgxpool.Pool, tenantID string, f LogFilter) ([]LogEntry, error) {
	out := []LogEntry{}
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT m.id, m.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), m.severity, m.facility, m.app, m.message, m.at
			FROM syslog_messages m JOIN devices d ON d.id = m.device_id
			WHERE m.severity <= $1 AND ($2 = '' OR m.device_id = NULLIF($2, '')::uuid)
			  AND ($3 = '' OR m.message ILIKE $3 OR m.app ILIKE $3)
			ORDER BY m.at DESC LIMIT $4`, f.MaxSeverity, f.DeviceID, likePattern(f.Query), f.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e LogEntry
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Facility, &e.App, &e.Message, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// TrapEntry is a trap as shown to users.
type TrapEntry struct {
	ID         int64             `json:"id"`
	DeviceID   string            `json:"device_id"`
	DeviceName string            `json:"device_name"`
	TrapOID    string            `json:"trap_oid"`
	TrapName   string            `json:"trap_name"`
	Vars       map[string]string `json:"vars"`
	At         time.Time         `json:"at"`
}

// ListTraps returns recent traps, newest first.
func ListTraps(ctx context.Context, pool *pgxpool.Pool, tenantID string, limit int) ([]TrapEntry, error) {
	out := []TrapEntry{}
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT t.id, t.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), t.trap_oid, t.vars, t.at
			FROM snmp_traps t JOIN devices d ON d.id = t.device_id ORDER BY t.at DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e TrapEntry
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.TrapOID, &e.Vars, &e.At); err != nil {
				return err
			}
			e.TrapName = TrapName(e.TrapOID)
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// DropOldPartitions removes whole days of syslog past their retention, and old traps.
func DropOldPartitions(ctx context.Context, pool *pgxpool.Pool, keep time.Duration, now time.Time) error {
	return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		cutoff := now.Add(-keep).UTC().Format("20060102")
		rows, err := tx.Query(ctx, `
			SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid JOIN pg_class p ON p.oid = i.inhparent
			WHERE p.relname = 'syslog_messages'`)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			names = append(names, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, name := range names {
			if len(name) == len("syslog_messages_20060102") && name[len("syslog_messages_"):] < cutoff {
				if _, err := tx.Exec(ctx, `DROP TABLE `+pgx.Identifier{name}.Sanitize()); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM snmp_traps WHERE at < $1`, now.Add(-keep))
		return err
	})
}

func likePattern(query string) string {
	if query == "" {
		return ""
	}
	replacer := map[rune]string{'\\': `\\`, '%': `\%`, '_': `\_`}
	out := "%"
	for _, r := range query {
		if esc, ok := replacer[r]; ok {
			out += esc
		} else {
			out += string(r)
		}
	}
	return out + "%"
}

// LogSearch narrows a page of syslog.
type LogSearch struct {
	DeviceID    string
	Query       string
	MaxSeverity int
	From, To    *time.Time
	Limit       int
	Offset      int
}

// maxCounted stops a count over a huge table taking longer than the search it describes.
const maxCounted = 100000

// SearchLogPage returns a page of messages, newest first, and how many match, up to maxCounted.
func SearchLogPage(ctx context.Context, pool *pgxpool.Pool, tenantID string, f LogSearch) ([]LogEntry, int, error) {
	out := []LogEntry{}
	total := 0
	const match = `m.severity <= $1 AND ($2 = '' OR m.device_id = NULLIF($2, '')::uuid)
		AND ($3 = '' OR m.message ILIKE $3 OR m.app ILIKE $3)
		AND ($4::timestamptz IS NULL OR m.at >= $4) AND ($5::timestamptz IS NULL OR m.at <= $5)`
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		args := []any{f.MaxSeverity, f.DeviceID, likePattern(f.Query), f.From, f.To}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM syslog_messages m WHERE `+match+` LIMIT $6) c`, append(args, maxCounted)...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT m.id, m.device_id::text, COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host), m.severity, m.facility, m.app, m.message, m.at
			FROM syslog_messages m JOIN devices d ON d.id = m.device_id
			WHERE `+match+` ORDER BY m.at DESC, m.id DESC LIMIT $6 OFFSET $7`, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e LogEntry
			if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Facility, &e.App, &e.Message, &e.At); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, total, err
}

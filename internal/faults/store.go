package faults

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/buildinfo"
)

// ErrNotFound means there is no such fault or report.
var ErrNotFound = errors.New("not found")

// List returns faults, the latest first. resolved picks the ones marked fixed instead of the open ones.
func List(ctx context.Context, pool *pgxpool.Pool, resolved bool, limit int) ([]Fault, error) {
	rows, err := pool.Query(ctx, `
		SELECT id, source, level, title, detail, version, count, first_seen, last_seen, resolved_at
		FROM system_faults WHERE (resolved_at IS NOT NULL) = $1 ORDER BY last_seen DESC LIMIT $2`, resolved, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Fault, error) {
		var f Fault
		err := row.Scan(&f.ID, &f.Source, &f.Level, &f.Title, &f.Detail, &f.Version, &f.Count, &f.FirstSeen, &f.LastSeen, &f.ResolvedAt)
		return f, err
	})
}

// Resolve marks one fault fixed, or every open one when id is empty. It returns how many changed.
func Resolve(ctx context.Context, pool *pgxpool.Pool, id string) (int64, error) {
	tag, err := pool.Exec(ctx, `UPDATE system_faults SET resolved_at = now() WHERE resolved_at IS NULL AND ($1 = '' OR id = NULLIF($1, '')::uuid)`, id)
	if err != nil {
		return 0, err
	}
	if id != "" && tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	return tag.RowsAffected(), nil
}

// Summary is what the settings menu and the overview need: how much is waiting.
type Summary struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Crashes  int `json:"crashes"`
	Reports  int `json:"reports"`
}

// Summarize counts what is open.
func Summarize(ctx context.Context, pool *pgxpool.Pool) (Summary, error) {
	var s Summary
	err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE level = 'error' AND source <> 'crash'), count(*) FILTER (WHERE level = 'warning'),
		       count(*) FILTER (WHERE source = 'crash'), (SELECT count(*) FROM problem_reports WHERE closed_at IS NULL)
		FROM system_faults WHERE resolved_at IS NULL`).Scan(&s.Errors, &s.Warnings, &s.Crashes, &s.Reports)
	return s, err
}

// Report is what someone said went wrong.
type Report struct {
	ID           string     `json:"id"`
	Organization string     `json:"organization"`
	Username     string     `json:"username"`
	Description  string     `json:"description"`
	Page         string     `json:"page"`
	Version      string     `json:"version"`
	Browser      string     `json:"browser"`
	CreatedAt    time.Time  `json:"created_at"`
	ClosedAt     *time.Time `json:"closed_at"`
}

// AddReport stores a report. The description is the person's own words, kept as written.
func AddReport(ctx context.Context, pool *pgxpool.Pool, tenantID, username, description, page, browser string) error {
	description = strings.TrimSpace(description)
	if description == "" {
		return errors.New("empty report")
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO problem_reports (tenant_id, username, description, page, version, browser)
		VALUES (NULLIF($1, '')::uuid, $2, $3, $4, $5, $6)`,
		tenantID, username, clip(description, 4000), clip(page, 300), buildinfo.Version, clip(browser, 300))
	return err
}

// Reports lists reports, the latest first.
func Reports(ctx context.Context, pool *pgxpool.Pool, closed bool, limit int) ([]Report, error) {
	rows, err := pool.Query(ctx, `
		SELECT r.id, COALESCE(t.name, ''), r.username, r.description, r.page, r.version, r.browser, r.created_at, r.closed_at
		FROM problem_reports r LEFT JOIN tenants t ON t.id = r.tenant_id
		WHERE (r.closed_at IS NOT NULL) = $1 ORDER BY r.created_at DESC LIMIT $2`, closed, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Report, error) {
		var r Report
		err := row.Scan(&r.ID, &r.Organization, &r.Username, &r.Description, &r.Page, &r.Version, &r.Browser, &r.CreatedAt, &r.ClosedAt)
		return r, err
	})
}

// CloseReport marks a report dealt with.
func CloseReport(ctx context.Context, pool *pgxpool.Pool, id string) error {
	tag, err := pool.Exec(ctx, `UPDATE problem_reports SET closed_at = now() WHERE id = $1 AND closed_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Package housekeeping removes old operational data.
package housekeeping

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// Retention says how long each kind of record is kept. The audit log isn't listed
// because it's kept permanently.
type Retention struct {
	Events        time.Duration
	Alerts        time.Duration
	Notifications time.Duration
	Discovery     time.Duration
	// DeletedPorts is how long a port that's gone stays listed, and can return to its history.
	DeletedPorts time.Duration
}

// Default keeps ten years of history and three months of delivery records.
func Default() Retention {
	return Retention{Events: 3650 * 24 * time.Hour, Alerts: 3650 * 24 * time.Hour, Notifications: 90 * 24 * time.Hour, Discovery: 90 * 24 * time.Hour, DeletedPorts: 90 * 24 * time.Hour}
}

// Run cleans up once an hour until ctx is cancelled.
func Run(ctx context.Context, pool *pgxpool.Pool, r Retention) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := Clean(ctx, pool, r, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("housekeeping", "error", err)
			}
		}
	}
}

// Clean deletes everything older than its retention period. Alerts that are still open are kept
// however old they are, and so are notifications that still have retries left.
func Clean(ctx context.Context, pool *pgxpool.Pool, r Retention, now time.Time) error {
	return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		// A tenant can choose its own period for these two.
		for _, step := range []struct {
			query string
			age   time.Duration
		}{
			{`DELETE FROM device_events e USING tenants t WHERE t.id = e.tenant_id
				AND e.at < $1::timestamptz - make_interval(days => COALESCE(t.event_retention_days, $2::int))`, r.Events},
			{`DELETE FROM alerts a USING tenants t WHERE t.id = a.tenant_id AND a.state = 'resolved'
				AND a.resolved_at < $1::timestamptz - make_interval(days => COALESCE(t.alert_retention_days, $2::int))`, r.Alerts},
		} {
			if _, err := tx.Exec(ctx, step.query, now, int(step.age.Hours()/24)); err != nil {
				return fmt.Errorf("%s: %w", step.query, err)
			}
		}
		steps := []struct {
			query string
			age   time.Duration
		}{
			{`DELETE FROM notifications WHERE created_at < $1 AND (sent_at IS NOT NULL OR failed_at IS NOT NULL)`, r.Notifications},
			{`DELETE FROM deleted_ports WHERE deleted_at < $1`, r.DeletedPorts},
			{`DELETE FROM discovery_jobs WHERE status <> 'running' AND started_at < $1`, r.Discovery},
			{`DELETE FROM problems WHERE state = 'resolved' AND resolved_at < $1`, r.Alerts},
			{`DELETE FROM trace_route_changes WHERE at < $1`, r.Alerts},
		}
		for _, step := range steps {
			if _, err := tx.Exec(ctx, step.query, now.Add(-step.age)); err != nil {
				return fmt.Errorf("%s: %w", step.query, err)
			}
		}
		return nil
	})
}

package ingest

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/logstore"
)

// copyLock keeps two servers from copying the same messages at once.
const copyLock = 0x6e6f636c6f67 // "noclog"

// copyBatch is how many messages are copied at a time.
const copyBatch = 5000

// CopyToLogStore moves the installation's history into the log store, once: the messages that
// were in the database when it first started keeping syslog in the store. It carries on from
// where it stopped, and returns when everything is copied or ctx ends. Until it finishes,
// searches don't find the older messages that are still to come.
func CopyToLogStore(ctx context.Context, pool *pgxpool.Pool, store *logstore.Client) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var mine bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, int64(copyLock)).Scan(&mine); err != nil || !mine {
		return err // another server is doing it
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(copyLock))
	}()

	var target, done int64
	err = db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		// Set once. Messages stored after this moment go to the log store as they arrive.
		_, err := tx.Exec(ctx, `UPDATE installation_settings SET log_store_copy_to = (SELECT COALESCE(max(id), 0) FROM syslog_messages) WHERE log_store_copy_to IS NULL`)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT log_store_copy_to, log_store_copied FROM installation_settings`).Scan(&target, &done)
	})
	if err != nil || done >= target {
		return err
	}
	slog.Info("copying stored syslog to the log store", "from", done, "to", target)
	copied := 0
	for done < target && ctx.Err() == nil {
		var entries []logstore.Entry
		last := done
		err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `
				SELECT id, tenant_id::text, device_id::text, facility, severity, app, message, at
				FROM syslog_messages WHERE id > $1 AND id <= $2 AND device_id IS NOT NULL ORDER BY id LIMIT $3`, done, target, copyBatch)
			if err != nil {
				return err
			}
			var e logstore.Entry
			_, err = pgx.ForEachRow(rows, []any{&last, &e.TenantID, &e.DeviceID, &e.Facility, &e.Severity, &e.App, &e.Text, &e.At}, func() error {
				e.Text = strings.ReplaceAll(e.Text, "\x00", "")
				entries = append(entries, e)
				return nil
			})
			return err
		})
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			last = target // nothing left below the mark: deleted since, or without a device
		} else if err := store.Write(ctx, entries); err != nil {
			// The store may only be starting. What is copied so far is remembered.
			slog.Warn("copy syslog to the log store; trying again in a minute", "error", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Minute):
			}
			continue
		}
		if _, err := pool.Exec(ctx, `UPDATE installation_settings SET log_store_copied = $1`, last); err != nil {
			return err
		}
		done = last
		copied += len(entries)
	}
	if done >= target {
		slog.Info("stored syslog is in the log store", "messages", copied)
	}
	return ctx.Err()
}

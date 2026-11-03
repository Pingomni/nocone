package billing

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
)

const (
	sampleStep = SampleSeconds * time.Second
	// settle is how long after a five minutes ends before reading it, so that its polls have arrived.
	settle = 2 * time.Minute
	// reach is how far back it can catch up after an outage, within the metric store's retention.
	reach = 25 * 24 * time.Hour
	// batch is how much it reads in one go when catching up.
	batch       = 7 * 24 * time.Hour
	billingLock = 7240002
	// lateArrivals is how far back each read goes again.
	lateArrivals = time.Hour
)

// Querier reads traffic from the metric store.
type Querier interface {
	QueryRange(ctx context.Context, queries []metrics.NamedQuery, start, end time.Time, step time.Duration) (metrics.RangeResult, error)
}

// Worker copies each bill's traffic out of the metric store and closes finished periods.
type Worker struct {
	pool    *pgxpool.Pool
	metrics Querier
}

// NewWorker creates a Worker.
func NewWorker(pool *pgxpool.Pool, metrics Querier) *Worker {
	return &Worker{pool: pool, metrics: metrics}
}

// Run works every minute until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.Once(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("collect bills", "error", err)
			}
		}
	}
}

type dueBill struct {
	Terms
	id, tenantID string
	day          int
	created      time.Time
	last         *time.Time
	ports        []string
}

// Once brings every bill up to date. With several servers, one does it at a time.
func (w *Worker) Once(ctx context.Context, now time.Time) error {
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var leader bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, billingLock).Scan(&leader); err != nil {
		return err
	}
	if !leader {
		return nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, billingLock); err != nil {
			conn.Conn().Close(unlockCtx)
		}
	}()
	var bills []dueBill
	err = db.AsSystem(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT b.id::text, b.tenant_id::text, b.kind, b.basis, b.commit_bps, b.quota_bytes, b.billing_day, b.created_at, b.last_sample_at,
			(SELECT COALESCE(array_agg(p.port_id::text), '{}') FROM bill_ports p WHERE p.bill_id = b.id)
			FROM bills b WHERE `+db.TenantActive)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b dueBill
			if err := rows.Scan(&b.id, &b.tenantID, &b.Kind, &b.Basis, &b.CommitBps, &b.QuotaBytes, &b.day, &b.created, &b.last, &b.ports); err != nil {
				return err
			}
			bills = append(bills, b)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, b := range bills {
		// One bill failing mustn't hold up the others.
		if err := w.collect(ctx, b, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("collect bill", "bill", b.id, "error", err)
			continue
		}
		if err := db.InTenant(ctx, w.pool, b.tenantID, func(tx pgx.Tx) error { return closePeriods(ctx, tx, b, now) }); err != nil {
			slog.Warn("close bill period", "bill", b.id, "error", err)
		}
	}
	return nil
}

func (w *Worker) collect(ctx context.Context, b dueBill, now time.Time) error {
	if len(b.ports) == 0 {
		return nil
	}
	end := now.Add(-settle).Truncate(sampleStep)
	start := b.created.Truncate(sampleStep).Add(sampleStep)
	if b.last != nil {
		if !end.After(*b.last) {
			return nil // nothing new has finished yet
		}
		// Reads the last while again, because a remote site's polls can arrive late.
		start = b.last.Add(-lateArrivals)
		if first := b.created.Truncate(sampleStep).Add(sampleStep); start.Before(first) {
			start = first
		}
	}
	if oldest := end.Add(-reach); start.Before(oldest) {
		start = oldest
	}
	for !start.After(end) {
		stop := start.Add(batch)
		if stop.After(end) {
			stop = end
		}
		if err := w.collectRange(ctx, b, start, stop); err != nil {
			return err
		}
		start = stop.Add(sampleStep)
	}
	return nil
}

func (w *Worker) collectRange(ctx context.Context, b dueBill, start, end time.Time) error {
	// IDs come from the database and are validated when saved, so they're safe in a query.
	selector := fmt.Sprintf(`tenant="%s",port=~"%s"`, b.tenantID, strings.Join(b.ports, "|"))
	query := func(metric string) string {
		return fmt.Sprintf(`sum(increase(%s{%s}[%ds]))`, metric, selector, SampleSeconds)
	}
	result, err := w.metrics.QueryRange(ctx, []metrics.NamedQuery{{Name: "in", Query: query("nocone_port_in_octets_total")}, {Name: "out", Query: query("nocone_port_out_octets_total")}}, start, end, sampleStep)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, w.pool, b.tenantID, func(tx pgx.Tx) error {
		if len(result.Series) == 2 {
			for i, at := range result.Times {
				inValue, outValue := result.Series[0].Values[i], result.Series[1].Values[i]
				if inValue == nil && outValue == nil {
					continue // no data then, which isn't the same as no traffic
				}
				if _, err := tx.Exec(ctx, `INSERT INTO bill_samples (bill_id, tenant_id, at, in_bytes, out_bytes) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (bill_id, at) DO UPDATE SET in_bytes = $4, out_bytes = $5`,
					b.id, b.tenantID, time.Unix(at, 0).UTC(), orZero(inValue), orZero(outValue)); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `UPDATE bills SET last_sample_at = $2 WHERE id = $1`, b.id, end)
		return err
	})
}

func orZero(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

// closePeriods freezes every period that has ended, with the terms that applied when it did.
func closePeriods(ctx context.Context, tx pgx.Tx, b dueBill, now time.Time) error {
	var last *time.Time
	if err := tx.QueryRow(ctx, `SELECT max(period_end) FROM bill_periods WHERE bill_id = $1`, b.id).Scan(&last); err != nil {
		return err
	}
	var start time.Time
	if last != nil {
		start = *last
	} else {
		start, _ = Period(b.day, b.created)
	}
	// Its last samples have to be in before it closes.
	cutoff := now.Add(-settle - sampleStep)
	for {
		periodStart, periodEnd := Period(b.day, start)
		if periodEnd.After(cutoff) {
			return nil
		}
		samples, err := samplesBetween(ctx, tx, b.id, periodStart, periodEnd)
		if err != nil {
			return err
		}
		u := Measure(samples, b.Basis)
		overBps, overBytes := Over(b.Terms, u)
		_, err = tx.Exec(ctx, `INSERT INTO bill_periods (bill_id, tenant_id, period_start, period_end, kind, basis, commit_bps, quota_bytes, in_95_bps, out_95_bps, rate_95_bps, in_bytes, out_bytes, over_bps, over_bytes, samples, expected_samples)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) ON CONFLICT (bill_id, period_start) DO NOTHING`,
			b.id, b.tenantID, periodStart, periodEnd, b.Kind, b.Basis, b.CommitBps, b.QuotaBytes, u.In95Bps, u.Out95Bps, u.Rate95, u.InBytes, u.OutBytes, overBps, overBytes, u.Samples, Expected(periodStart, periodEnd, b.created))
		if err != nil {
			return err
		}
		start = periodEnd
	}
}

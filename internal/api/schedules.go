package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/db"
)

// ReportSchedule mails a report to an email channel on a schedule.
type ReportSchedule struct {
	ID        string     `json:"id"`
	Report    string     `json:"report"`
	Days      int        `json:"days"`
	Frequency string     `json:"frequency"`
	ChannelID string     `json:"channel_id"`
	NextRunAt time.Time  `json:"next_run_at"`
	LastRunAt *time.Time `json:"last_run_at"`
	LastError string     `json:"last_error"`
}

func nextRun(from time.Time, frequency string) time.Time {
	switch frequency {
	case "weekly":
		return from.AddDate(0, 0, 7)
	case "monthly":
		return from.AddDate(0, 1, 0)
	}
	return from.AddDate(0, 0, 1)
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	out := []ReportSchedule{}
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT id::text, report, days, frequency, channel_id::text, next_run_at, last_run_at, last_error FROM report_schedules ORDER BY created_at`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item ReportSchedule
			if err := rows.Scan(&item.ID, &item.Report, &item.Days, &item.Frequency, &item.ChannelID, &item.NextRunAt, &item.LastRunAt, &item.LastError); err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, "list schedules", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Report    string `json:"report"`
		Days      int    `json:"days"`
		Frequency string `json:"frequency"`
		ChannelID string `json:"channel_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !uuidPattern.MatchString(req.ChannelID) {
		writeError(w, http.StatusBadRequest, "Choose an email or Telegram channel.")
		return
	}
	if req.Days < 1 || req.Days > 400 {
		writeError(w, http.StatusBadRequest, "The period must be between 1 and 400 days.")
		return
	}
	if req.Frequency != "daily" && req.Frequency != "weekly" && req.Frequency != "monthly" {
		writeError(w, http.StatusBadRequest, "Choose how often to send it.")
		return
	}
	if req.Report != "summary" && req.Report != "availability" && req.Report != "capacity" && req.Report != "billing" {
		writeError(w, http.StatusBadRequest, "Choose a report.")
		return
	}
	user := userFrom(r.Context())
	// This also proves that the channel is in this tenant, and is one that can carry a file.
	if _, _, err := s.alerts.ReportChannel(r.Context(), user.TenantID, req.ChannelID); err != nil {
		writeError(w, http.StatusBadRequest, "Choose an email or Telegram channel.")
		return
	}
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `INSERT INTO report_schedules (tenant_id, report, days, frequency, channel_id, next_run_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			user.TenantID, req.Report, req.Days, req.Frequency, req.ChannelID, nextRun(time.Now(), req.Frequency)); err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "report_schedule.create", req.Report, clientOf(r).IP, map[string]any{"frequency": req.Frequency, "days": req.Days})
	})
	if err != nil {
		s.fail(w, "create schedule", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var report string
		if err := tx.QueryRow(r.Context(), `DELETE FROM report_schedules WHERE id = $1 RETURNING report`, chi.URLParam(r, "scheduleID")).Scan(&report); err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "report_schedule.delete", report, clientOf(r).IP, nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err != nil {
		s.fail(w, "delete schedule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type dueSchedule struct {
	ReportSchedule
	tenantID string
}

// RunSchedules sends due reports once a minute until ctx is cancelled.
func (s *Server) RunSchedules(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.SendDueReports(ctx, now); err != nil && ctx.Err() == nil {
				slog.Error("send scheduled reports", "error", err)
			}
		}
	}
}

// SendDueReports claims what's due by moving its next run forward, so that with several servers each
// is sent once. A failed send is recorded, and is tried again at the next scheduled time.
func (s *Server) SendDueReports(ctx context.Context, now time.Time) error {
	var due []dueSchedule
	err := db.AsSystem(ctx, s.dbPool(), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (SELECT id FROM report_schedules WHERE next_run_at <= $1 AND `+db.TenantActive+` ORDER BY next_run_at LIMIT 50 FOR UPDATE SKIP LOCKED)
			UPDATE report_schedules r SET last_run_at = $1,
				next_run_at = CASE r.frequency WHEN 'weekly' THEN $1 + interval '7 days' WHEN 'monthly' THEN $1 + interval '1 month' ELSE $1 + interval '1 day' END
			FROM due WHERE r.id = due.id
			RETURNING r.id::text, r.tenant_id::text, r.report, r.days, r.frequency, r.channel_id::text`, now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d dueSchedule
			if err := rows.Scan(&d.ID, &d.tenantID, &d.Report, &d.Days, &d.Frequency, &d.ChannelID); err != nil {
				return err
			}
			due = append(due, d)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, d := range due {
		failure := ""
		if err := s.sendScheduled(ctx, d, now); err != nil {
			slog.Warn("scheduled report failed", "schedule", d.ID, "error", err)
			failure = truncateMessage(err.Error())
		}
		err := db.InTenant(ctx, s.dbPool(), d.tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE report_schedules SET last_error = $2 WHERE id = $1`, d.ID, failure)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func truncateMessage(s string) string {
	if len(s) > 500 {
		return s[:500]
	}
	return s
}

func (s *Server) sendScheduled(ctx context.Context, d dueSchedule, now time.Time) error {
	table, err := s.buildReport(ctx, auth.User{TenantID: d.tenantID}, d.Report, d.Days)
	if err != nil {
		return err
	}
	var csvData bytes.Buffer
	if err := writeCSV(&csvData, table); err != nil {
		return err
	}
	date := now.UTC().Format("2006-01-02")
	subject := fmt.Sprintf("%s %s report, %s", branding.Name(), d.Report, date)
	body := fmt.Sprintf("Your %s report for the last %d days is attached.\n", d.Report, d.Days)
	if d.Report == "summary" {
		subject = fmt.Sprintf("%s network summary, last %d days to %s", branding.Name(), d.Days, date)
		body = summaryText(table, subject)
	}
	return s.alerts.SendReport(ctx, d.tenantID, d.ChannelID, subject, body, fmt.Sprintf("nocone-%s-%s.csv", d.Report, date), csvData.Bytes())
}

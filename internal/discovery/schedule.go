package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

// A schedule repeats a scan, so devices that appear on a network are added without anyone starting
// a scan. Devices already monitored are skipped, so each run only adds what's new. Runs aren't
// audited one by one; saving, changing and deleting the schedule are.
const (
	Neighbours       = "neighbours" // a schedule's target that scans unmonitored neighbours
	minEvery         = 15
	maxEvery         = 7 * 24 * 60
	scheduleLock     = 7240007
	scheduleTick     = time.Minute
	scheduledJobKeep = 7 * 24 * time.Hour
)

// ErrUnknownSchedule is returned for a schedule that doesn't exist in this tenant.
var ErrUnknownSchedule = errors.New("unknown discovery schedule")

// Schedule is a repeating scan as shown to users. The credentials are never sent back.
type Schedule struct {
	ID           string     `json:"id"`
	Target       string     `json:"target"`
	Port         int        `json:"port"`
	PollInterval int        `json:"poll_interval_s"`
	EveryMinutes int        `json:"every_minutes"`
	Enabled      bool       `json:"enabled"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	LastRunAt    *time.Time `json:"last_run_at"`
	Credentials  int        `json:"credentials"`
	LastStatus   string     `json:"last_status"`
	LastFound    int        `json:"last_found"`
	LastAdded    int        `json:"last_added"`
	AddedInTotal int        `json:"added_total"`
	NextRunAt    *time.Time `json:"next_run_at"`
}

// ScheduleRequest saves a repeating scan.
type ScheduleRequest struct {
	Request
	EveryMinutes int `json:"every_minutes"`
}

// UseSecrets lets the service keep the credentials of repeating scans.
func (s *Service) UseSecrets(box *secret.Box) { s.box = box }

func sealContext(id string) string { return "discovery-schedule:" + id }

func checkEvery(minutes int) error {
	if minutes < minEvery || minutes > maxEvery {
		return auth.FormError("Repeat every 15 minutes at the least, and 7 days at the most.")
	}
	return nil
}

// AddSchedule saves a repeating scan. Its first run starts within a minute.
func (s *Service) AddSchedule(ctx context.Context, user auth.User, ip string, req ScheduleRequest) (string, error) {
	if s.box == nil {
		return "", errors.New("discovery schedules need the secret key")
	}
	target := strings.TrimSpace(req.Target)
	if strings.EqualFold(target, Neighbours) {
		target = Neighbours
	} else if _, err := ParseTarget(target); err != nil {
		return "", err
	}
	if req.EveryMinutes == 0 {
		req.EveryMinutes = 60
	}
	if err := checkEvery(req.EveryMinutes); err != nil {
		return "", err
	}
	if err := checkRequest(&req.Request); err != nil {
		return "", err
	}
	plain, err := json.Marshal(req.Credentials)
	if err != nil {
		return "", err
	}
	var id string
	err = db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		sealed, err := s.box.Seal(plain, sealContext(id))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO discovery_schedules (id, tenant_id, target, port, credentials, poll_interval_s, every_minutes, created_by, created_by_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, $9)`,
			id, user.TenantID, target, req.Port, sealed, req.PollInterval, req.EveryMinutes, user.ID, user.Username); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "discovery.schedule", target, ip, map[string]any{"every_minutes": req.EveryMinutes, "port": req.Port})
	})
	return id, err
}

// UpdateSchedule changes how often a scan repeats, or pauses and resumes it.
func (s *Service) UpdateSchedule(ctx context.Context, user auth.User, ip, id string, everyMinutes int, enabled bool) error {
	if err := checkEvery(everyMinutes); err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var target string
		err := tx.QueryRow(ctx, `UPDATE discovery_schedules SET every_minutes = $2, enabled = $3 WHERE id = $1 RETURNING target`, id, everyMinutes, enabled).Scan(&target)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownSchedule
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "discovery.schedule.update", target, ip, map[string]any{"every_minutes": everyMinutes, "enabled": enabled})
	})
}

// DeleteSchedule stops a scan repeating. Its past runs stay in the list of scans.
func (s *Service) DeleteSchedule(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var target string
		err := tx.QueryRow(ctx, `DELETE FROM discovery_schedules WHERE id = $1 RETURNING target`, id).Scan(&target)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownSchedule
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "discovery.schedule.delete", target, ip, nil)
	})
}

// Schedules lists a tenant's repeating scans with how their last run went.
func (s *Service) Schedules(ctx context.Context, tenantID string) ([]Schedule, error) {
	out := []Schedule{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT s.id::text, s.target, s.port, s.poll_interval_s, s.every_minutes, s.enabled, s.created_by_name, s.created_at, s.last_run_at,
			       COALESCE(j.status, ''), COALESCE(j.found, 0), COALESCE(j.added, 0),
			       (SELECT COALESCE(sum(added), 0)::int FROM discovery_jobs WHERE schedule_id = s.id),
			       CASE WHEN s.enabled THEN COALESCE(s.last_run_at + make_interval(mins => s.every_minutes), now()) END
			FROM discovery_schedules s LEFT JOIN discovery_jobs j ON j.id = s.last_job_id
			ORDER BY s.created_at`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sc Schedule
			if err := rows.Scan(&sc.ID, &sc.Target, &sc.Port, &sc.PollInterval, &sc.EveryMinutes, &sc.Enabled, &sc.CreatedBy, &sc.CreatedAt, &sc.LastRunAt,
				&sc.LastStatus, &sc.LastFound, &sc.LastAdded, &sc.AddedInTotal, &sc.NextRunAt); err != nil {
				return err
			}
			out = append(out, sc)
		}
		return rows.Err()
	})
	return out, err
}

// due is a schedule whose next run has come.
type due struct {
	id, tenantID, target, createdBy, createdByName string
	port, pollInterval                             int
	sealed                                         []byte
}

// RunNow starts a schedule's scan straight away, unless it's running already.
func (s *Service) RunNow(ctx context.Context, user auth.User, id string) (string, error) {
	var d due
	var running bool
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT s.id::text, s.tenant_id::text, s.target, COALESCE(s.created_by::text, ''), s.created_by_name, s.port, s.poll_interval_s, s.credentials,
			       EXISTS (SELECT 1 FROM discovery_jobs j WHERE j.id = s.last_job_id AND j.status = 'running')
			FROM discovery_schedules s WHERE s.id = $1`, id).Scan(&d.id, &d.tenantID, &d.target, &d.createdBy, &d.createdByName, &d.port, &d.pollInterval, &d.sealed, &running)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownSchedule
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if running {
		return "", auth.FormError("This scan is already running.")
	}
	return s.runSchedule(ctx, d)
}

// RunSchedules starts the scans that are due, once a minute, until ctx ends. With several servers,
// only the one holding the lock starts them.
func (s *Service) RunSchedules(ctx context.Context) {
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()
	for {
		s.runDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) runDue(ctx context.Context) {
	if s.box == nil {
		return
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var leader bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, scheduleLock).Scan(&leader); err != nil || !leader {
		return
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlock, `SELECT pg_advisory_unlock($1)`, scheduleLock)
	}()
	var list []due
	err = db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		// Scheduled runs are only worth a week of history; the schedule shows the rest.
		if _, err := tx.Exec(ctx, `DELETE FROM discovery_jobs WHERE schedule_id IS NOT NULL AND status <> 'running' AND started_at < $1`, time.Now().Add(-scheduledJobKeep)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT s.id::text, s.tenant_id::text, s.target, COALESCE(s.created_by::text, ''), s.created_by_name, s.port, s.poll_interval_s, s.credentials
			FROM discovery_schedules s JOIN tenants t ON t.id = s.tenant_id
			WHERE s.enabled AND t.suspended_at IS NULL
			  AND (s.last_run_at IS NULL OR s.last_run_at + make_interval(mins => s.every_minutes) <= now())
			  AND NOT EXISTS (SELECT 1 FROM discovery_jobs j WHERE j.id = s.last_job_id AND j.status = 'running')`)
		if err != nil {
			return err
		}
		list, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
			var d due
			return d, r.Scan(&d.id, &d.tenantID, &d.target, &d.createdBy, &d.createdByName, &d.port, &d.pollInterval, &d.sealed)
		})
		return err
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("discovery schedules", "error", err)
		}
		return
	}
	for _, d := range list {
		if _, err := s.runSchedule(ctx, d); err != nil && ctx.Err() == nil {
			var form auth.FormError
			if errors.As(err, &form) {
				slog.Info("scheduled discovery skipped", "target", d.target, "reason", form.Error())
			} else {
				slog.Warn("scheduled discovery", "target", d.target, "error", err)
			}
		}
	}
}

// runSchedule starts one scheduled scan and records that it ran, even if there was nothing to scan,
// so a schedule with no neighbours to try doesn't retry every minute.
func (s *Service) runSchedule(ctx context.Context, d due) (string, error) {
	user := auth.User{ID: d.createdBy, TenantID: d.tenantID, Username: "Scheduled discovery"}
	if d.createdByName != "" {
		user.Username = "Scheduled discovery by " + d.createdByName
	}
	mark := func(jobID string) {
		err := db.InTenant(ctx, s.pool, d.tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE discovery_schedules SET last_run_at = now(), last_job_id = COALESCE(NULLIF($2, '')::uuid, last_job_id) WHERE id = $1`, d.id, jobID)
			return err
		})
		if err != nil && ctx.Err() == nil {
			slog.Warn("mark discovery schedule", "error", err)
		}
	}
	plain, err := s.box.Open(d.sealed, sealContext(d.id))
	if err != nil {
		mark("")
		return "", err
	}
	req := Request{Target: d.target, Port: d.port, PollInterval: d.pollInterval}
	if err := json.Unmarshal(plain, &req.Credentials); err != nil {
		mark("")
		return "", err
	}
	var hosts []string
	label := d.target
	if d.target == Neighbours {
		label = "Neighbours"
		hosts, err = s.neighbours(ctx, d.tenantID)
	} else {
		hosts, err = ParseTarget(d.target)
	}
	if err != nil {
		mark("")
		return "", err
	}
	id, err := s.begin(ctx, user, "", label, hosts, req, d.id)
	mark(id)
	return id, err
}

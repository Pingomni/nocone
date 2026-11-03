package device

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

const (
	maintenanceCheck     = 15 * time.Second
	maxMaintenanceLength = 30 * 24 * time.Hour
	// finishedWindowsKept is how long a one-off window stays listed, as a record of what was planned.
	finishedWindowsKept = 30 * 24 * time.Hour
)

// ErrWindowNotFound means no such window exists in the tenant.
var ErrWindowNotFound = errors.New("maintenance window not found")

// Window is a planned period when a device's alerts and notifications are held.
type Window struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
	Repeats    string    `json:"repeats"`
	DeviceID   string    `json:"device_id"`
	GroupID    string    `json:"group_id"`
	TargetName string    `json:"target_name"`
	CreatedBy  string    `json:"created_by"`
	// Status is scheduled, active or finished, and NextStart and NextEnd are the period that applies to.
	Status    string    `json:"status"`
	NextStart time.Time `json:"next_start"`
	NextEnd   time.Time `json:"next_end"`
}

// NewWindow is the input for planning a window.
type NewWindow struct {
	Name     string    `json:"name"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	Repeats  string    `json:"repeats"`
	DeviceID string    `json:"device_id"`
	GroupID  string    `json:"group_id"`
}

func repeatPeriod(repeats string) time.Duration {
	switch repeats {
	case "daily":
		return 24 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	}
	return 0
}

// currentPeriod works out which occurrence of a window matters at a moment: the one under way, or
// else the next, or else for a one-off that's over, the one that was. Repeats are whole days in
// UTC, so a daylight saving change moves their local time by an hour.
func currentPeriod(starts, ends time.Time, repeats string, now time.Time) (start, end time.Time, status string) {
	length := ends.Sub(starts)
	start, end = starts, ends
	if period := repeatPeriod(repeats); period > 0 && now.After(starts) {
		start = starts.Add(now.Sub(starts).Truncate(period))
		end = start.Add(length)
		if !now.Before(end) {
			start = start.Add(period)
			end = start.Add(length)
		}
	}
	switch {
	case now.Before(start):
		return start, end, "scheduled"
	case now.Before(end):
		return start, end, "active"
	}
	return start, end, "finished"
}

// CheckWindow reports the first problem with a planned window, in words fit for a form.
func (n *NewWindow) CheckWindow() error {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" || len(n.Name) > 128 {
		return errors.New("give the window a name of up to 128 characters")
	}
	if !n.EndsAt.After(n.StartsAt) {
		return errors.New("the end must be after the start")
	}
	if n.EndsAt.Sub(n.StartsAt) > maxMaintenanceLength {
		return errors.New("a window can last up to 30 days")
	}
	if n.Repeats == "" {
		n.Repeats = "none"
	}
	if n.Repeats != "none" && repeatPeriod(n.Repeats) == 0 {
		return errors.New("a window repeats daily, weekly or not at all")
	}
	if period := repeatPeriod(n.Repeats); period > 0 && n.EndsAt.Sub(n.StartsAt) >= period {
		return errors.New("a repeating window must end before its next repeat starts")
	}
	if n.DeviceID != "" && n.GroupID != "" {
		return errors.New("choose a device or a group, not both")
	}
	return nil
}

func nullable(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// Windows lists a tenant's planned windows, those under way first.
func (s *Store) Windows(ctx context.Context, tenantID string, now time.Time) ([]Window, error) {
	out := []Window{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT w.id::text, w.name, w.starts_at, w.ends_at, w.repeats, COALESCE(w.device_id::text, ''), COALESCE(w.group_id::text, ''),
				COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, g.name, ''), w.created_by
			FROM maintenance_windows w
			LEFT JOIN devices d ON d.id = w.device_id
			LEFT JOIN device_groups g ON g.id = w.group_id
			ORDER BY w.starts_at DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w Window
			if err := rows.Scan(&w.ID, &w.Name, &w.StartsAt, &w.EndsAt, &w.Repeats, &w.DeviceID, &w.GroupID, &w.TargetName, &w.CreatedBy); err != nil {
				return err
			}
			w.NextStart, w.NextEnd, w.Status = currentPeriod(w.StartsAt, w.EndsAt, w.Repeats, now)
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}

// CreateWindow plans a window, and starts it straight away if it's already due. Row security means
// a device or group of another tenant simply isn't found.
func (s *Store) CreateWindow(ctx context.Context, user auth.User, ip string, n NewWindow) (string, error) {
	if err := n.CheckWindow(); err != nil {
		return "", err
	}
	var id string
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if n.DeviceID != "" {
			var found bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, n.DeviceID).Scan(&found); err != nil {
				return err
			}
			if !found {
				return errors.New("that device doesn't exist")
			}
		}
		if n.GroupID != "" {
			var found bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_groups WHERE id = $1)`, n.GroupID).Scan(&found); err != nil {
				return err
			}
			if !found {
				return errors.New("that group doesn't exist")
			}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO maintenance_windows (tenant_id, name, starts_at, ends_at, repeats, device_id, group_id, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
			user.TenantID, n.Name, n.StartsAt, n.EndsAt, n.Repeats, nullable(n.DeviceID), nullable(n.GroupID), user.Username).Scan(&id); err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "maintenance.create", n.Name, ip, map[string]any{
			"starts_at": n.StartsAt.UTC().Format(time.RFC3339), "ends_at": n.EndsAt.UTC().Format(time.RFC3339), "repeats": n.Repeats, "device": n.DeviceID, "group": n.GroupID,
		})
	})
	if err != nil {
		return "", err
	}
	return id, s.ApplyWindows(ctx, time.Now())
}

// windowTarget limits an update to the devices a window covers. It's written here, never from input.
const windowTarget = `
	(($3::uuid IS NULL AND $4::uuid IS NULL)
	 OR d.id = $3::uuid
	 OR d.id IN (SELECT device_id FROM device_group_members WHERE group_id = $4::uuid))`

// DeleteWindow removes a window. If it's under way, the devices it was holding are released, unless
// someone has since held them for longer.
func (s *Store) DeleteWindow(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name, repeats string
		var starts, ends time.Time
		var deviceID, groupID *string
		err := tx.QueryRow(ctx, `DELETE FROM maintenance_windows WHERE id = $1 RETURNING name, starts_at, ends_at, repeats, device_id::text, group_id::text`, id).
			Scan(&name, &starts, &ends, &repeats, &deviceID, &groupID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWindowNotFound
		}
		if err != nil {
			return err
		}
		if _, end, status := currentPeriod(starts, ends, repeats, time.Now()); status == "active" {
			if _, err := tx.Exec(ctx, `UPDATE devices d SET maintenance_until = NULL WHERE d.tenant_id = $1 AND d.maintenance_until = $2 AND `+windowTarget, user.TenantID, end, deviceID, groupID); err != nil {
				return err
			}
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "maintenance.delete", name, ip, nil)
	})
}

// ApplyWindows holds the devices of every window under way, using the same hold as starting
// maintenance by hand, which the alert engine already respects. Several servers can run it, as it
// gives the same answer each time. A hold set for longer by hand isn't shortened.
func (s *Store) ApplyWindows(ctx context.Context, now time.Time) error {
	return db.AsSystem(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_windows WHERE repeats = 'none' AND ends_at < $1`, now.Add(-finishedWindowsKept)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT tenant_id::text, starts_at, ends_at, repeats, device_id::text, group_id::text FROM maintenance_windows WHERE `+db.TenantActive)
		if err != nil {
			return err
		}
		type hold struct {
			tenant          string
			end             time.Time
			deviceID, group *string
		}
		var holds []hold
		for rows.Next() {
			var tenant, repeats string
			var starts, ends time.Time
			var deviceID, groupID *string
			if err := rows.Scan(&tenant, &starts, &ends, &repeats, &deviceID, &groupID); err != nil {
				rows.Close()
				return err
			}
			if _, end, status := currentPeriod(starts, ends, repeats, now); status == "active" {
				holds = append(holds, hold{tenant, end, deviceID, groupID})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, h := range holds {
			if _, err := tx.Exec(ctx, `
				UPDATE devices d SET maintenance_until = $2
				WHERE d.tenant_id = $1 AND (d.maintenance_until IS NULL OR d.maintenance_until < $2) AND `+windowTarget, h.tenant, h.end, h.deviceID, h.group); err != nil {
				return err
			}
		}
		return nil
	})
}

// RunMaintenance keeps holds up to date until ctx is cancelled.
func (s *Store) RunMaintenance(ctx context.Context) {
	ticker := time.NewTicker(maintenanceCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.ApplyWindows(ctx, now); err != nil && ctx.Err() == nil {
				slog.Error("apply maintenance windows", "error", err)
			}
		}
	}
}

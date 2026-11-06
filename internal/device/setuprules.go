package device

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

// Setup rules finish setting up a device the first time it answers, so devices added by discovery
// or by hand don't each need the same settings changed. They match with the same conditions as
// device groups, and run once per device, after its first poll, when its vendor and type are known.
// Each rule that matches applies in turn, so a later rule overrides an earlier one.

// ErrUnknownSetupRule is returned for a rule that doesn't exist in this tenant.
var ErrUnknownSetupRule = errors.New("unknown setup rule")

// SetupRule is one rule for devices that are new.
type SetupRule struct {
	ID       string      `json:"id"`
	Label    string      `json:"label"`
	Rules    []GroupRule `json:"rules"`
	MatchAny bool        `json:"match_any"`
	// What it sets. Nil leaves that setting alone.
	PollInterval     *int      `json:"poll_interval_s"`
	ParentID         *string   `json:"parent_id"`
	ParentName       string    `json:"parent_name"`
	Notes            *string   `json:"notes"`
	MaintenanceHours *int      `json:"maintenance_hours"`
	Applied          int       `json:"applied"`
	CreatedBy        string    `json:"created_by"`
	CreatedAt        time.Time `json:"created_at"`
}

func (r *SetupRule) validate(ctx context.Context, tx pgx.Tx) error {
	r.Label = strings.TrimSpace(r.Label)
	if r.Label == "" || len(r.Label) > 80 {
		return auth.FormError("Give the rule a name of up to 80 characters.")
	}
	rules, err := CheckRules(r.Rules)
	if err != nil {
		return err
	}
	r.Rules = rules
	if r.PollInterval == nil && r.ParentID == nil && r.Notes == nil && r.MaintenanceHours == nil {
		return auth.FormError("Choose at least one thing for the rule to set.")
	}
	if r.PollInterval != nil && (*r.PollInterval < 5 || *r.PollInterval > 3600) {
		return auth.FormError("Poll every 5 to 3600 seconds.")
	}
	if r.MaintenanceHours != nil && (*r.MaintenanceHours < 1 || *r.MaintenanceHours > 720) {
		return auth.FormError("Maintenance can last 1 to 720 hours.")
	}
	if r.Notes != nil {
		text := strings.TrimSpace(*r.Notes)
		if len(text) > 2000 {
			return auth.FormError("Keep notes to 2000 characters.")
		}
		r.Notes = &text
	}
	if r.ParentID != nil {
		if *r.ParentID == "" {
			r.ParentID = nil
		} else {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1::uuid)`, *r.ParentID).Scan(&ok); err != nil || !ok {
				return auth.FormError("That upstream device doesn't exist.")
			}
		}
	}
	return nil
}

// ListSetupRules gives a tenant's setup rules in the order they apply.
func ListSetupRules(ctx context.Context, tx pgx.Tx) ([]SetupRule, error) {
	rows, err := tx.Query(ctx, `
		SELECT r.id::text, r.label, r.rules, r.match_any, r.poll_interval_s, r.parent_id::text,
		       COALESCE(NULLIF(p.display_name, ''), NULLIF(p.sys_name, ''), p.host, ''), r.notes, r.maintenance_hours, r.applied, r.created_by_name, r.created_at
		FROM device_setup_rules r LEFT JOIN devices p ON p.id = r.parent_id ORDER BY r.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SetupRule{}
	for rows.Next() {
		var r SetupRule
		if err := rows.Scan(&r.ID, &r.Label, &r.Rules, &r.MatchAny, &r.PollInterval, &r.ParentID, &r.ParentName, &r.Notes, &r.MaintenanceHours, &r.Applied, &r.CreatedBy, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddSetupRule saves a rule. With existingToo it also applies to the devices there are now.
func AddSetupRule(ctx context.Context, tx pgx.Tx, user auth.User, ip string, r SetupRule, existingToo bool) (string, int, error) {
	if err := r.validate(ctx, tx); err != nil {
		return "", 0, err
	}
	err := tx.QueryRow(ctx, `
		INSERT INTO device_setup_rules (tenant_id, label, rules, match_any, poll_interval_s, parent_id, notes, maintenance_hours, created_by_name)
		VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5::uuid, $6, $7, $8) RETURNING id::text`,
		r.Label, r.Rules, r.MatchAny, r.PollInterval, r.ParentID, r.Notes, r.MaintenanceHours, user.Username).Scan(&r.ID)
	if err != nil {
		return "", 0, ruleError(err)
	}
	applied := 0
	if existingToo {
		where, args := rulesWhere(r.Rules, r.MatchAny, 1)
		rows, err := tx.Query(ctx, `SELECT d.id::text FROM devices d WHERE `+where, args...)
		if err != nil {
			return "", 0, ruleError(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return "", 0, err
		}
		for _, id := range ids {
			if err := applySetupRule(ctx, tx, user.TenantID, id, r); err != nil {
				return "", 0, err
			}
		}
		applied = len(ids)
	}
	return r.ID, applied, auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "setup_rule.add", r.Label, ip, map[string]any{"rules": r.Rules, "existing": applied})
}

// DeleteSetupRule removes a rule. Devices it already set up keep their settings.
func DeleteSetupRule(ctx context.Context, tx pgx.Tx, user auth.User, ip, id string) error {
	var label string
	err := tx.QueryRow(ctx, `DELETE FROM device_setup_rules WHERE id = $1 RETURNING label`, id).Scan(&label)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknownSetupRule
	}
	if err != nil {
		return err
	}
	return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "setup_rule.delete", label, ip, nil)
}

// PreviewSetupRule lists the devices there are now that a rule's conditions match.
func PreviewSetupRule(ctx context.Context, tx pgx.Tx, rules []GroupRule, matchAny bool) ([]string, error) {
	rules, err := CheckRules(rules)
	if err != nil {
		return nil, err
	}
	where, args := rulesWhere(rules, matchAny, 1)
	rows, err := tx.Query(ctx, `SELECT COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) FROM devices d WHERE `+where+` ORDER BY 1`, args...)
	if err != nil {
		return nil, ruleError(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return names, ruleError(err)
}

// applySetupRule sets what one rule sets on one device, and says so in the device's log.
func applySetupRule(ctx context.Context, tx pgx.Tx, tenantID, deviceID string, r SetupRule) error {
	var did []string
	if r.PollInterval != nil {
		if _, err := tx.Exec(ctx, `UPDATE devices SET poll_interval_s = $2 WHERE id = $1`, deviceID, *r.PollInterval); err != nil {
			return err
		}
		did = append(did, fmt.Sprintf("poll every %d s", *r.PollInterval))
	}
	if r.ParentID != nil && *r.ParentID != deviceID {
		switch err := setParent(ctx, tx, deviceID, r.ParentID); {
		case err == nil:
			if _, err := tx.Exec(ctx, `UPDATE devices SET parent_id = $2::uuid WHERE id = $1`, deviceID, *r.ParentID); err != nil {
				return err
			}
			did = append(did, "upstream device set")
		case errors.Is(err, ErrParentLoop), errors.Is(err, ErrNotFound):
			// Leave the device as it is rather than fail the poll.
		default:
			return err
		}
	}
	if r.Notes != nil && *r.Notes != "" {
		if _, err := tx.Exec(ctx, `UPDATE devices SET notes = CASE WHEN notes = '' THEN $2 ELSE notes || E'\n' || $2 END WHERE id = $1`, deviceID, *r.Notes); err != nil {
			return err
		}
		did = append(did, "notes added")
	}
	if r.MaintenanceHours != nil {
		if _, err := tx.Exec(ctx, `UPDATE devices SET maintenance_until = greatest(COALESCE(maintenance_until, now()), now() + make_interval(hours => $2)) WHERE id = $1`, deviceID, *r.MaintenanceHours); err != nil {
			return err
		}
		did = append(did, fmt.Sprintf("in maintenance for %d h", *r.MaintenanceHours))
	}
	if len(did) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE device_setup_rules SET applied = applied + 1 WHERE id = $1`, r.ID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, 'good', $3)`,
		tenantID, deviceID, fmt.Sprintf("Set up by rule %q: %s", r.Label, strings.Join(did, ", ")))
	return err
}

// SetUpNewDevice applies the setup rules to a device the first time it's been polled. It does
// nothing for a device already set up, so it's safe to call after every poll.
func SetUpNewDevice(ctx context.Context, tx pgx.Tx, tenantID, deviceID string) error {
	tag, err := tx.Exec(ctx, `UPDATE devices SET set_up = true WHERE id = $1 AND NOT set_up AND last_polled_at IS NOT NULL`, deviceID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	rules, err := ListSetupRules(ctx, tx)
	if err != nil {
		return err
	}
	for _, r := range rules {
		where, args := rulesWhere(r.Rules, r.MatchAny, 2)
		var match bool
		// A savepoint, so one rule with a pattern the database rejects is skipped, not the poll.
		sub, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		err = sub.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices d WHERE d.id = $1 AND `+where+`)`, append([]any{deviceID}, args...)...).Scan(&match)
		if err != nil {
			_ = sub.Rollback(ctx)
			var form auth.FormError
			if errors.As(ruleError(err), &form) {
				continue
			}
			return err
		}
		if err := sub.Commit(ctx); err != nil {
			return err
		}
		if match {
			if err := applySetupRule(ctx, tx, tenantID, deviceID, r); err != nil {
				return err
			}
		}
	}
	return nil
}

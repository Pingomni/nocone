package alert

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// A rule that keeps firing for problems that clear by themselves a few minutes later teaches
// people to ignore it. Suggestions finds those rules in the last thirty days of alerts and works
// out, from the alerts themselves, how much quieter a longer wait would have made each one. It
// only counts what happened: an alert that lasted less than the extra wait would not have fired.

const (
	suggestWindow = 30 * 24 * time.Hour
	// A rule needs this many alerts before its history says anything.
	suggestMinAlerts = 10
)

// extraWaits are the longer waits tried, shortest first.
var extraWaits = []int{120, 300, 600, 900, 1800}

// Suggestion is a quieter setting for one rule, with the history that argues for it.
type Suggestion struct {
	RuleID   string `json:"rule_id"`
	RuleName string `json:"rule_name"`
	// Alerts fired in the last thirty days, and how many of them nobody acknowledged.
	Alerts  int `json:"alerts"`
	Unacked int `json:"unacked"`
	// ForSeconds is the rule's wait now, and Suggested the longer one.
	ForSeconds int `json:"for_seconds"`
	Suggested  int `json:"suggested_for_seconds"`
	// WouldSkip is how many of those alerts would not have fired with the suggested wait.
	WouldSkip int `json:"would_skip"`
}

// Suggestions returns rules whose alerts mostly clear by themselves soon after firing. The
// shortest extra wait that would have spared at least half of a rule's alerts is suggested.
func (s *Store) Suggestions(ctx context.Context, tenantID string, now time.Time) ([]Suggestion, error) {
	out := []Suggestion{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		// Rules whose wait means something else (how far back to look), or that fire once on
		// purpose, have nothing to tune this way.
		rows, err := tx.Query(ctx, `
			SELECT r.id::text, r.name, r.for_seconds, count(*), count(*) FILTER (WHERE a.acked_at IS NULL),
				array_agg(EXTRACT(EPOCH FROM (a.resolved_at - a.fired_at))::int) FILTER (WHERE a.resolved_at IS NOT NULL AND a.acked_at IS NULL)
			FROM alerts a JOIN alert_rules r ON r.id = a.rule_id
			WHERE a.fired_at > $1 AND r.enabled
			  AND r.kind NOT IN ('syslog_match', 'trap_match', 'service_restart', 'loop_detected', 'ddos', 'config_rule')
			GROUP BY r.id HAVING count(*) >= $2
			ORDER BY count(*) DESC`, now.Add(-suggestWindow), suggestMinAlerts)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sg Suggestion
			var lasted []int
			if err := rows.Scan(&sg.RuleID, &sg.RuleName, &sg.ForSeconds, &sg.Alerts, &sg.Unacked, &lasted); err != nil {
				return err
			}
			for _, extra := range extraWaits {
				skipped := 0
				for _, seconds := range lasted {
					if seconds < extra {
						skipped++
					}
				}
				if skipped*2 >= sg.Alerts && sg.ForSeconds+extra <= 86400 {
					sg.Suggested, sg.WouldSkip = sg.ForSeconds+extra, skipped
					break
				}
			}
			if sg.Suggested > 0 {
				out = append(out, sg)
			}
		}
		return rows.Err()
	})
	return out, err
}

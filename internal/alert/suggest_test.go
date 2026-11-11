package alert

import (
	"context"
	"testing"
	"time"
)

func TestSuggestionsComeFromWhatAlertsDid(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	now := time.Now()
	f.evaluate(t, now)
	f.exec(t, `DELETE FROM alerts`)
	// alerts adds n alerts of a rule that each lasted the given seconds, some of them acknowledged.
	alerts := func(kind string, n, lasted int, acked bool) {
		t.Helper()
		f.exec(t, `
			INSERT INTO alerts (tenant_id, rule_id, entity_key, state, severity, message, started_at, fired_at, resolved_at, acked_at, acked_by)
			SELECT r.tenant_id, r.id, 'k' || $2 || '-' || i, 'resolved', r.severity, 'x', $4::timestamptz - interval '2 days', $4::timestamptz - interval '2 days',
				$4::timestamptz - interval '2 days' + make_interval(secs => $3), CASE WHEN $5 THEN $4::timestamptz ELSE NULL END, CASE WHEN $5 THEN 'someone' ELSE '' END
			FROM alert_rules r, generate_series(1, $1::int) i WHERE r.kind = $6 AND r.tenant_id = $7`,
			n, kind+time.Duration(lasted).String(), lasted, now, acked, kind, f.user.TenantID)
	}
	// High CPU: 30 alerts cleared by themselves within 90 seconds, 10 lasted an hour.
	alerts("device_cpu", 30, 90, false)
	alerts("device_cpu", 10, 3600, false)
	// Port down: every alert lasted a long time. Nothing to tune.
	alerts("port_down", 20, 7200, false)
	// Device down: short ones, but people acknowledged them, so they mattered.
	alerts("device_down", 20, 60, true)
	// High port use: short, but too few to say anything.
	alerts("port_use", 5, 30, false)
	// A syslog rule's wait is how far back it looks, so it is never suggested.
	f.exec(t, `INSERT INTO alert_rules (tenant_id, name, kind, for_seconds, severity, pattern) VALUES ($1, 'Log noise', 'syslog_match', 60, 'warning', 'x')`, f.user.TenantID)
	alerts("syslog_match", 40, 30, false)

	list, err := f.store.Suggestions(ctx, f.user.TenantID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("suggestions %+v", list)
	}
	// The shortest extra wait that spares at least half: two minutes more skips the thirty short ones.
	if s := list[0]; s.RuleName != "High CPU" || s.Alerts != 40 || s.Unacked != 40 || s.ForSeconds != 300 || s.Suggested != 420 || s.WouldSkip != 30 {
		t.Fatalf("suggestion %+v", s)
	}
	// Alerts older than thirty days no longer count.
	f.exec(t, `UPDATE alerts SET fired_at = fired_at - interval '40 days'`)
	if list, err := f.store.Suggestions(ctx, f.user.TenantID, now); err != nil || len(list) != 0 {
		t.Fatalf("old alerts still counted: %+v %v", list, err)
	}
}

package alert

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

func TestConditionTests(t *testing.T) {
	values := map[string]string{"use": "92.5", "name": "Ether1", "state": "Up", "low": "10", "empty": "", "path": "Ethernet1/1/3", "odd": "abc",
		"seen": "7", previousKey + "seen": "7", "grew": "8", previousKey + "grew": "7"}
	cases := []struct {
		c    Condition
		want bool
	}{
		{Condition{"use", "gt", "90"}, true},
		{Condition{"use", "gt", "92.5"}, false},
		{Condition{"use", "ge", "92.5"}, true},
		{Condition{"use", "lt", "100"}, true},
		{Condition{"use", "le", "1"}, false},
		{Condition{"use", "eq", "92.50"}, true}, // compared as numbers, not text
		{Condition{"use", "ne", "92.50"}, false},
		{Condition{"state", "eq", "up"}, true},
		{Condition{"state", "ne", "down"}, true},
		{Condition{"name", "gt", "5"}, false}, // text is never greater than a number
		{Condition{"name", "match", "ether*"}, true},
		{Condition{"name", "match", "sfp*"}, false},
		{Condition{"name", "notmatch", "sfp*"}, true},
		{Condition{"name", "regex", "^Ether[0-9]+$"}, true},
		{Condition{"name", "notregex", "^Ether"}, false},
		{Condition{"use", "gt", "@low"}, true},
		{Condition{"use", "gt", "@missing"}, false}, // no limit set, so nothing to break
		{Condition{"missing", "gt", "1"}, false},
		{Condition{"missing", "ne", "1"}, false}, // what isn't there can't differ from anything
		{Condition{"missing", "null", ""}, true},
		{Condition{"empty", "null", ""}, true},
		{Condition{"name", "notnull", ""}, true},
		{Condition{"name", "null", ""}, false},
		{Condition{"name", "in", "x, ether1 ,y"}, true},
		{Condition{"name", "notin", "x,y"}, true},
		{Condition{"name", "in", "x,y"}, false},
		{Condition{"use", "between", "90,95"}, true},
		{Condition{"use", "between", "1,2"}, false},
		{Condition{"use", "notbetween", "1,2"}, true},
		{Condition{"name", "between", "1,2"}, false},
		{Condition{"path", "match", "ethernet1/*"}, true}, // a wildcard crosses a slash
		{Condition{"path", "match", "*1/1/?"}, true},
		{Condition{"path", "match", "ethernet1/1/3/9"}, false},
		{Condition{"odd", "match", "a.c"}, false}, // only * and ? are special
		{Condition{"odd", "match", "a?c"}, true},
		{Condition{"use", "eq", "@previous"}, false},
		{Condition{"seen", "eq", "@previous"}, true},
		{Condition{"seen", "ne", "@previous"}, false},
		{Condition{"grew", "ne", "@previous"}, true},
	}
	for _, c := range cases {
		if got, _ := c.c.test(values, compiled{}); got != c.want {
			t.Errorf("%+v: got %v", c.c, got)
		}
	}
}

func TestCheckerValidation(t *testing.T) {
	good := Condition{"in_use_percent", "gt", "90"}
	bad := map[string]Rule{
		"no type":        {EntityType: "", Conditions: []Condition{good}},
		"unknown type":   {EntityType: "nonsense", Conditions: []Condition{good}},
		"no conditions":  {EntityType: "port"},
		"unknown metric": {EntityType: "port", Conditions: []Condition{{"nonsense", "gt", "1"}}},
		"attr on a port": {EntityType: "port", Conditions: []Condition{{"attr.x", "eq", "1"}}},
		"sql in attr":    {EntityType: "sensor", Conditions: []Condition{{"attr.x' OR 1=1", "eq", "1"}}},
		"unknown op":     {EntityType: "port", Conditions: []Condition{{"mtu", "drop", "1"}}},
		"not a number":   {EntityType: "port", Conditions: []Condition{{"mtu", "gt", "lots"}}},
		"bad regex":      {EntityType: "port", Conditions: []Condition{{"name", "regex", "("}}},
		"bad reference":  {EntityType: "port", Conditions: []Condition{{"mtu", "gt", "@nonsense"}}},
		"bad rule":       {EntityType: "port", Conditions: []Condition{good}, Ruleset: Ruleset{Condition: "AND", Rules: []Ruleset{{Scope: "entity", Metric: "nonsense", Op: "eq", Value: "1"}}}},
		"rule, no scope": {EntityType: "port", Conditions: []Condition{good}, Ruleset: Ruleset{Condition: "AND", Rules: []Ruleset{{Metric: "name", Op: "eq", Value: "1"}}}},
		"bad group":      {EntityType: "port", Conditions: []Condition{good}, Ruleset: Ruleset{Condition: "XOR"}},
		"previous rule":  {EntityType: "port", Conditions: []Condition{good}, Ruleset: Ruleset{Condition: "AND", Rules: []Ruleset{{Scope: "entity", Metric: "name", Op: "eq", Value: "@previous"}}}},
		"bad between":    {EntityType: "port", Conditions: []Condition{{"mtu", "between", "100"}}},
		"bad channel":    {EntityType: "port", Conditions: []Condition{good}, ChannelIDs: []string{"x"}},
	}
	for name, r := range bad {
		r.Name, r.Kind, r.Severity = "x", "checker", "warning"
		if err := r.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	ok := Rule{Name: "x", Kind: "checker", Severity: "warning", EntityType: "sensor", Conditions: []Condition{{"value", "gt", "@limit_high"}, {"attr.port", "match", "sfp*"}},
		Ruleset: Ruleset{Condition: "AND", Rules: []Ruleset{{Scope: "device", Metric: "group", Op: "eq", Value: "Core"}}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("good checker refused: %v", err)
	}
}

func (f fixture) notifications(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	err := db.AsSystem(context.Background(), f.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT event, count(*) FROM notifications GROUP BY 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var event string
			var n int
			if err := rows.Scan(&event, &n); err != nil {
				return err
			}
			out[event] = n
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f fixture) channel(t *testing.T, name string) string {
	t.Helper()
	var id string
	err := db.InTenant(context.Background(), f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO notification_channels (id, tenant_id, name, kind, target, config, min_severity) VALUES (gen_random_uuid(), $1, $2, 'webhook', 'https://example.net/x', '\x00', 'warning') RETURNING id::text`, f.user.TenantID, name).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCheckerLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM alert_rules`)
	wanted, other := f.channel(t, "Wanted"), f.channel(t, "Other")
	f.exec(t, `UPDATE devices SET status = 'up', sys_location = 'Tirana', vendor = 'MikroTik'`)
	f.exec(t, `INSERT INTO ports (tenant_id, device_id, if_index, name, alias, speed_bps, admin_up, oper_up, in_bps)
		VALUES ($1, $2, 1, 'ether1', 'Uplink', 1000, true, true, 950), ($1, $2, 2, 'ether2', '', 1000, true, true, 950), ($1, $2, 3, 'sfp1', '', 1000, true, true, 950), ($1, $2, 4, 'ether4', '', 1000, true, true, 10)`, f.user.TenantID, f.device.ID)
	checker := Rule{Name: "Busy copper", Kind: "checker", EntityType: "port", Severity: "serious", ForSeconds: 60, Enabled: true, MatchAll: true, SendRecovery: false,
		Conditions: []Condition{{"in_use_percent", "gt", "90"}, {"oper_status", "eq", "up"}},
		Ruleset:    Ruleset{Condition: "AND", Rules: []Ruleset{{Scope: "device", Metric: "location", Op: "eq", Value: "tirana"}, {Scope: "entity", Metric: "name", Op: "match", Value: "ether*"}}},
		Message:    "{device} {name} is at {in_use_percent}%: {failed}",
		ChannelIDs: []string{wanted},
	}
	if err := checker.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateRule(ctx, f.user, "", checker); err != nil {
		t.Fatal(err)
	}
	// Trying it out shows what it covers, without raising anything.
	tested, err := f.store.TestChecker(ctx, f.user.TenantID, checker)
	if err != nil {
		t.Fatal(err)
	}
	if tested.Matched != 3 || tested.Failing != 2 || tested.Entries[0].Status != "failing" || len(f.firing(t)) != 0 {
		t.Fatalf("tested: %+v", tested)
	}
	// The wait applies.
	f.evaluate(t, start.Add(time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatal("fired before its wait")
	}
	f.evaluate(t, start.Add(2*time.Minute))
	got := f.firing(t)
	if len(got) != 2 {
		t.Fatalf("firing: %+v", got)
	}
	joined := got[0].Message + " | " + got[1].Message
	if !strings.Contains(joined, "ether1 is at 95%") || !strings.Contains(joined, "ether2") || strings.Contains(joined, "sfp1") {
		t.Fatalf("messages: %s", joined)
	}
	if len(got[0].Details) != 2 || got[0].Details[0].Actual != "95" {
		t.Errorf("details: %+v", got[0].Details)
	}
	// Only the chosen channel hears.
	var toOther, toWanted int
	err = db.AsSystem(ctx, f.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE channel_id = $1), count(*) FILTER (WHERE channel_id = $2) FROM notifications`, wanted, other).Scan(&toWanted, &toOther)
	})
	if err != nil || toWanted != 2 || toOther != 0 {
		t.Fatalf("to wanted %d, to other %d: %v", toWanted, toOther, err)
	}
	// With recovery off, clearing tells nobody.
	f.exec(t, `UPDATE ports SET in_bps = 10 WHERE name = 'ether2'`)
	f.evaluate(t, start.Add(3*time.Minute))
	if len(f.firing(t)) != 1 {
		t.Fatalf("ether2 should have cleared: %+v", f.firing(t))
	}
	if n := f.notifications(t)["resolved"]; n != 0 {
		t.Errorf("recovery was sent: %d", n)
	}
	// Maintenance holds it, and an ignored port raises nothing.
	f.exec(t, `UPDATE ports SET ignored = true WHERE name = 'ether1'`)
	f.evaluate(t, start.Add(4*time.Minute))
	if len(f.firing(t)) != 0 {
		t.Fatalf("ignored port: %+v", f.firing(t))
	}
}

func TestIgnoringAnAlertStopsNotificationsUntilItClears(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM alert_rules`)
	f.channel(t, "All")
	f.exec(t, `UPDATE devices SET status = 'up', cpu_percent = 95`)
	checker := Rule{Name: "CPU", Kind: "checker", EntityType: "device", Severity: "critical", Enabled: true, MatchAll: true, SendRecovery: true, EscalateAfter: 60,
		Conditions: []Condition{{"cpu_percent", "gt", "90"}}}
	if err := checker.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateRule(ctx, f.user, "", checker); err != nil {
		t.Fatal(err)
	}
	f.evaluate(t, start.Add(time.Second))
	got := f.firing(t)
	if len(got) != 1 || f.notifications(t)["firing"] != 1 {
		t.Fatalf("firing: %+v, %v", got, f.notifications(t))
	}
	if err := f.store.IgnoreAlert(ctx, f.user, "", got[0].ID, nil, true); err != nil {
		t.Fatal(err)
	}
	// It stays visible, but doesn't escalate.
	f.evaluate(t, start.Add(5*time.Minute))
	got = f.firing(t)
	if len(got) != 1 || !got[0].IgnoredUntilOK {
		t.Fatalf("should stay visible: %+v", got)
	}
	if n := f.notifications(t)["escalated"]; n != 0 {
		t.Errorf("escalated while ignored: %d", n)
	}
	// Clearing ends it quietly, and the next problem is a new alert that notifies again.
	f.exec(t, `UPDATE devices SET cpu_percent = 5`)
	f.evaluate(t, start.Add(6*time.Minute))
	if len(f.firing(t)) != 0 || f.notifications(t)["resolved"] != 0 {
		t.Fatalf("should clear quietly: %+v, %v", f.firing(t), f.notifications(t))
	}
	f.exec(t, `UPDATE devices SET cpu_percent = 95`)
	f.evaluate(t, start.Add(7*time.Minute))
	if got := f.firing(t); len(got) != 1 || got[0].IgnoredUntilOK || f.notifications(t)["firing"] != 2 {
		t.Fatalf("a new problem should notify: %+v, %v", got, f.notifications(t))
	}
	// Ignoring for a while lets escalation resume afterwards.
	until := start.Add(10 * time.Minute)
	got = f.firing(t)
	if err := f.store.IgnoreAlert(ctx, f.user, "", got[0].ID, &until, false); err != nil {
		t.Fatal(err)
	}
	f.evaluate(t, start.Add(9*time.Minute))
	if n := f.notifications(t)["escalated"]; n != 0 {
		t.Errorf("escalated during the wait: %d", n)
	}
	f.evaluate(t, start.Add(11*time.Minute))
	if n := f.notifications(t)["escalated"]; n != 1 {
		t.Errorf("should escalate after the wait: %d", n)
	}
}

func TestReadingLimitsAndAttrsAndGroups(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start) // seeds, including the limits checker
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0 WHERE kind = 'checker'`)
	f.exec(t, `UPDATE alert_rules SET enabled = false WHERE kind <> 'checker'`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, attrs) VALUES
		($1, $2, 'sensor', 'a', 'Inlet', 50, '°C', '{"port":"sfp1"}'), ($1, $2, 'sensor', 'b', 'Fan', 900, 'rpm', '{}'), ($1, $2, 'sensor', 'c', 'Quiet', 60, '°C', '{}')`, f.user.TenantID, f.device.ID)
	f.evaluate(t, start.Add(time.Second))
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("no limits are set, so nothing can break them: %+v", got)
	}
	f.exec(t, `UPDATE entities SET limit_high = 40 WHERE key = 'a'`)
	f.exec(t, `UPDATE entities SET limit_low = 1000 WHERE key = 'b'`)
	f.exec(t, `UPDATE entities SET limit_high = 40, ignored = true WHERE key = 'c'`)
	f.evaluate(t, start.Add(2*time.Second))
	got := f.firing(t)
	joined := ""
	for _, a := range got {
		joined += a.Message + " | "
	}
	if len(got) != 2 || !strings.Contains(joined, "Inlet") || !strings.Contains(joined, "Fan") || strings.Contains(joined, "Quiet") {
		t.Fatalf("limits: %s", joined)
	}
	// Attributes and groups can narrow a checker.
	f.exec(t, `DELETE FROM device_groups`)
	var group string
	err := db.InTenant(ctx, f.pool, f.user.TenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO device_groups (tenant_id, name) VALUES ($1, 'Core') RETURNING id::text`, f.user.TenantID).Scan(&group); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO device_group_members (group_id, device_id, tenant_id) VALUES ($1, $2, $3)`, group, f.device.ID, f.user.TenantID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(a Ruleset, want int) {
		t.Helper()
		r := Rule{Name: "x", Kind: "checker", EntityType: "sensor", Severity: "warning", MatchAll: true, Conditions: []Condition{{"value", "notnull", ""}}, Ruleset: Ruleset{Condition: "AND", Rules: []Ruleset{a}}}
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		tested, err := f.store.TestChecker(ctx, f.user.TenantID, r)
		if err != nil {
			t.Fatal(err)
		}
		if tested.Matched != want {
			t.Errorf("%+v: matched %d, want %d", a, tested.Matched, want)
		}
	}
	// All three are covered, including the one that can't raise anything.
	check(Ruleset{Scope: "entity", Metric: "attr.port", Op: "eq", Value: "sfp1"}, 1)
	check(Ruleset{Scope: "device", Metric: "group", Op: "eq", Value: "core"}, 3)
	check(Ruleset{Scope: "device", Metric: "group", Op: "eq", Value: "edge"}, 0)
	check(Ruleset{Scope: "device", Metric: "group", Op: "ne", Value: "core"}, 0)
	check(Ruleset{Scope: "device", Metric: "group", Op: "ne", Value: "edge"}, 3)
	// Groups nest: (Inlet or Fan) and in group core.
	check(Ruleset{Condition: "AND", Rules: []Ruleset{
		{Condition: "OR", Rules: []Ruleset{{Scope: "entity", Metric: "name", Op: "eq", Value: "Inlet"}, {Scope: "entity", Metric: "name", Op: "eq", Value: "Fan"}}},
		{Scope: "device", Metric: "group", Op: "eq", Value: "core"},
	}}, 2)
}

func TestNaturalLess(t *testing.T) {
	for _, c := range [][2]string{{"ether2", "ether10"}, {"a", "b"}, {"sfp1", "sfp1/2"}, {"e9", "e10"}, {"e01", "e2"}} {
		if !naturalLess(c[0], c[1]) || naturalLess(c[1], c[0]) {
			t.Errorf("%q should sort before %q", c[0], c[1])
		}
	}
	if naturalLess("e1", "e1") {
		t.Error("equal names")
	}
}

func TestObserviumNamesWork(t *testing.T) {
	cases := []struct {
		entityType string
		in, want   Condition
	}{
		{"port", Condition{"ifInOctets_perc", "ge", "85"}, Condition{"in_use_percent", "ge", "85"}},
		{"port", Condition{"ifOperStatus", "notequals", "up"}, Condition{"oper_status", "ne", "up"}},
		{"port", Condition{"ifInErrors_rate", "greater", "1"}, Condition{"in_errors_rate", "gt", "1"}},
		{"port", Condition{"ifSpeed", "!=", "@previous"}, Condition{"speed_bps", "ne", "@previous"}},
		{"sensor", Condition{"sensor_value", ">", "@sensor_limit"}, Condition{"value", "gt", "@limit_high"}},
		{"sensor", Condition{"sensor_value", "less", "@sensor_limit_low"}, Condition{"value", "lt", "@limit_low"}},
		{"sensor", Condition{"sensor_event", "is", "alert"}, Condition{"event", "eq", "alert"}},
		{"status", Condition{"status_event", "equals", "alert"}, Condition{"event", "eq", "alert"}},
		{"processor", Condition{"processor_usage", "greater", "80"}, Condition{"value", "gt", "80"}},
		{"memory", Condition{"mempool_perc", "greater", "70"}, Condition{"value", "gt", "70"}},
		{"storage", Condition{"storage_perc", "ge", "85"}, Condition{"value", "ge", "85"}},
		{"device", Condition{"device_status", "equals", "0"}, Condition{"up", "eq", "0"}},
		{"bgp_peer", Condition{"bgpPeerState", "notequals", "established"}, Condition{"state_text", "ne", "established"}},
		{"port", Condition{"mtu", "regexp", "^15"}, Condition{"mtu", "regex", "^15"}},
		{"port", Condition{"mtu", "list", "1500,9000"}, Condition{"mtu", "in", "1500,9000"}},
	}
	for _, c := range cases {
		r := Rule{Name: "x", Kind: "checker", Severity: "warning", EntityType: c.entityType, Conditions: []Condition{c.in}}
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", c.in, err)
			continue
		}
		if r.Conditions[0] != c.want {
			t.Errorf("%+v became %+v", c.in, r.Conditions[0])
		}
	}
}

func TestPreviousComparesWithTheLastPollAndClears(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM alert_rules`)
	polled := start
	f.exec(t, `UPDATE devices SET status = 'up', last_polled_at = $1`, polled)
	f.exec(t, `INSERT INTO ports (tenant_id, device_id, if_index, name, speed_bps, admin_up, oper_up) VALUES ($1, $2, 1, 'ether1', 1000, true, true)`, f.user.TenantID, f.device.ID)
	checker := Rule{Name: "Speed changed", Kind: "checker", EntityType: "port", Severity: "warning", Enabled: true, MatchAll: true, SendRecovery: true,
		Conditions: []Condition{{"ifSpeed", "ne", "@previous"}}}
	if err := checker.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateRule(ctx, f.user, "", checker); err != nil {
		t.Fatal(err)
	}
	poll := func(at time.Duration) {
		t.Helper()
		polled = polled.Add(time.Minute)
		f.exec(t, `UPDATE devices SET last_polled_at = $1`, polled)
		f.evaluate(t, start.Add(at))
	}
	// Nothing to compare with on the first look, so no alert.
	f.evaluate(t, start.Add(time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatalf("first look: %+v", f.firing(t))
	}
	poll(time.Minute)
	if len(f.firing(t)) != 0 {
		t.Fatalf("no change: %+v", f.firing(t))
	}
	// A change raises it.
	f.exec(t, `UPDATE ports SET speed_bps = 100`)
	poll(2 * time.Minute)
	if got := f.firing(t); len(got) != 1 || !strings.Contains(got[0].Message, "speed_bps is 100") {
		t.Fatalf("after a change: %+v", got)
	}
	// Checks between polls see the same two values, so it holds until the next poll.
	f.evaluate(t, start.Add(2*time.Minute+15*time.Second))
	if len(f.firing(t)) != 1 {
		t.Fatal("should hold until the next poll")
	}
	// At the next poll the new speed is what's normal, so it clears.
	poll(3 * time.Minute)
	if got := f.firing(t); len(got) != 0 {
		t.Fatalf("should clear: %+v", got)
	}
}

func TestSensorLimitsAreCalculatedFromTheFirstReading(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM alert_rules`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.exec(t, `INSERT INTO entities (tenant_id, device_id, kind, key, name, value, unit, baseline_value) VALUES ($1, $2, 'sensor', 'a', 'Inlet', 40, '°C', 40), ($1, $2, 'sensor', 'b', 'Rail', 12, 'V', 12)`, f.user.TenantID, f.device.ID)
	checker := Rule{Name: "Temperature out of limits", Kind: "checker", EntityType: "sensor", Severity: "warning", Enabled: true, SendRecovery: true,
		Conditions: []Condition{{"sensor_value", "greater", "@sensor_limit"}, {"sensor_value", "less", "@sensor_limit_low"}},
		Ruleset:    Ruleset{Condition: "AND", Rules: []Ruleset{{Scope: "entity", Metric: "sensor_class", Op: "equals", Value: "temperature"}}}}
	if err := checker.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateRule(ctx, f.user, "", checker); err != nil {
		t.Fatal(err)
	}
	f.evaluate(t, start.Add(time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatalf("within its limits: %+v", f.firing(t))
	}
	// The voltage is way out, but this checker only covers temperature.
	f.exec(t, `UPDATE entities SET value = 75 WHERE key = 'a'`)
	f.exec(t, `UPDATE entities SET value = 20 WHERE key = 'b'`)
	f.evaluate(t, start.Add(2*time.Second))
	got := f.firing(t)
	if len(got) != 1 || !strings.Contains(got[0].Message, "Inlet") || !strings.Contains(got[0].Message, "70") {
		t.Fatalf("above its calculated limit: %+v", got)
	}
	// Your own limit replaces the calculated one, and turning calculation off removes the rest.
	f.exec(t, `UPDATE entities SET limit_high = 80 WHERE key = 'a'`)
	f.evaluate(t, start.Add(3*time.Second))
	if len(f.firing(t)) != 0 {
		t.Fatalf("own limit should win: %+v", f.firing(t))
	}
	entities, err := f.devices.Entities(ctx, f.user.TenantID, f.device.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entities {
		if e.Name == "Rail" && (e.Class != "voltage" || e.Event != "alert" || e.Limits.High == nil) {
			t.Errorf("rail: %+v", e)
		}
		if e.Name == "Inlet" && (e.Class != "temperature" || e.Event != "warning" || e.Limits.High == nil || *e.Limits.High != 80) {
			t.Errorf("inlet: %+v event %s", e.Limits, e.Event)
		}
	}
}

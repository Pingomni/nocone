package alert

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOnDutyHours(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// 2026-11-06 is a Friday.
	cases := []struct {
		duty, at string
		want     bool
	}{
		{`null`, `2026-11-06 03:00+00`, true},
		{`{"tz":"Europe/Tirane","windows":[{"days":[1,2,3,4,5],"from":"08:00","to":"18:00"}]}`, `2026-11-06 09:30+01`, true},
		{`{"tz":"Europe/Tirane","windows":[{"days":[1,2,3,4,5],"from":"08:00","to":"18:00"}]}`, `2026-11-06 18:00+01`, false},
		{`{"tz":"Europe/Tirane","windows":[{"days":[1,2,3,4,5],"from":"08:00","to":"18:00"}]}`, `2026-11-07 10:00+01`, false}, // Saturday
		// Overnight from Friday into Saturday morning.
		{`{"tz":"UTC","windows":[{"days":[5],"from":"18:00","to":"08:00"}]}`, `2026-11-07 07:59+00`, true},
		{`{"tz":"UTC","windows":[{"days":[5],"from":"18:00","to":"08:00"}]}`, `2026-11-06 07:59+00`, false},
		// The same start and end is the whole day; only Sunday here.
		{`{"tz":"UTC","windows":[{"days":[7],"from":"00:00","to":"00:00"}]}`, `2026-11-08 23:59+00`, true},
		{`{"tz":"UTC","windows":[{"days":[7],"from":"00:00","to":"00:00"}]}`, `2026-11-09 00:01+00`, false},
		// The timezone matters: 07:30 UTC is 08:30 in Tirane.
		{`{"tz":"Europe/Tirane","windows":[{"days":[5],"from":"08:00","to":"09:00"}]}`, `2026-11-06 07:30+00`, true},
	}
	for _, c := range cases {
		var got bool
		if err := f.pool.QueryRow(ctx, `SELECT channel_on_duty($1::jsonb, $2::timestamptz)`, c.duty, c.at).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s at %s: %v", c.duty, c.at, got)
		}
	}

	for _, bad := range []*Duty{{TZ: "UTC"}, {TZ: "Mars/Olympus", Windows: []DutyWindow{{Days: []int{1}, From: "08:00", To: "09:00"}}}, {TZ: "UTC", Windows: []DutyWindow{{Days: []int{8}, From: "08:00", To: "09:00"}}}, {TZ: "UTC", Windows: []DutyWindow{{Days: []int{1}, From: "8am", To: "09:00"}}}} {
		if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Bad", Kind: "webhook", Duty: bad, Config: ChannelConfig{URL: "https://example.com/hook"}}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}

	// An alert goes to the channel on duty now, not the one off duty, and both channels say which they are.
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0 WHERE kind = 'device_down'`)
	sink := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	defer srv.Close()
	now := time.Now().UTC()
	later := now.Add(3 * time.Hour)
	offDuty := &Duty{TZ: "UTC", Windows: []DutyWindow{{Days: []int{1, 2, 3, 4, 5, 6, 7}, From: later.Format("15:04"), To: later.Add(time.Hour).Format("15:04")}}}
	allDay := &Duty{TZ: "UTC", Windows: []DutyWindow{{Days: []int{1, 2, 3, 4, 5, 6, 7}, From: "00:00", To: "00:00"}}}
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Day team", Kind: "webhook", Duty: allDay, Config: ChannelConfig{URL: srv.URL + "/on"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: "Night team", Kind: "webhook", Duty: offDuty, Config: ChannelConfig{URL: srv.URL + "/off"}}); err != nil {
		t.Fatal(err)
	}
	channels, err := f.store.Channels(ctx, f.user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range channels {
		if c.Duty == nil || c.OnDutyNow != (c.Name == "Day team") {
			t.Errorf("%s: on duty now %v, %+v", c.Name, c.OnDutyNow, c.Duty)
		}
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(time.Second))
	if err := NewNotifier(f.pool, f.box, NewSender()).Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.bodies) != 1 || len(sink.paths) != 1 || sink.paths[0] != "/on" || !strings.Contains(sink.bodies[0], `"event":"firing"`) {
		t.Fatalf("sent to %v: %v", sink.paths, sink.bodies)
	}
}

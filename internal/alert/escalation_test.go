package alert

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/auth"
)

func TestEscalationPolicyWalksItsSteps(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0, escalate_after_s = 0 WHERE kind = 'device_down'`)
	f.exec(t, `UPDATE alert_rules SET enabled = false WHERE kind <> 'device_down'`)

	var mu sync.Mutex
	var heard []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heard = append(heard, r.URL.Path)
		mu.Unlock()
	}))
	defer srv.Close()
	ids := map[string]string{}
	for _, name := range []string{"first", "team", "manager"} {
		// Only "first" hears alerts as they fire; the others only through the policy.
		if err := f.store.CreateChannel(ctx, f.user, "", NewChannel{Name: name, Kind: "webhook", EscalationOnly: name != "first", Config: ChannelConfig{URL: srv.URL + "/" + name}}); err != nil {
			t.Fatal(err)
		}
	}
	channels, err := f.store.Channels(ctx, f.user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range channels {
		ids[c.Name] = c.ID
	}

	var form auth.FormError
	for name, bad := range map[string]EscalationPolicy{
		"no steps":        {Name: "x"},
		"too soon":        {Name: "x", Steps: []EscalationStep{{AfterS: 5, ChannelIDs: []string{ids["team"]}}}},
		"out of order":    {Name: "x", Steps: []EscalationStep{{AfterS: 600, ChannelIDs: []string{ids["team"]}}, {AfterS: 300, ChannelIDs: []string{ids["manager"]}}}},
		"no channels":     {Name: "x", Steps: []EscalationStep{{AfterS: 600}}},
		"unknown channel": {Name: "x", Steps: []EscalationStep{{AfterS: 600, ChannelIDs: []string{"11111111-1111-4111-8111-111111111111"}}}},
		"short repeat":    {Name: "x", RepeatS: 10, Steps: []EscalationStep{{AfterS: 600, ChannelIDs: []string{ids["team"]}}}},
	} {
		if _, err := f.store.SaveEscalationPolicy(ctx, f.user, "", "", bad); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}
	policy := EscalationPolicy{Name: "Core network", RepeatS: 1800, Steps: []EscalationStep{
		{AfterS: 600, ChannelIDs: []string{ids["team"]}},
		{AfterS: 1800, ChannelIDs: []string{ids["manager"]}},
	}}
	policyID, err := f.store.SaveEscalationPolicy(ctx, f.user, "", "", policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveEscalationPolicy(ctx, f.user, "", "", policy); !errors.As(err, &form) {
		t.Fatalf("a second policy of the same name: %v", err)
	}
	rules, err := f.store.Rules(ctx, f.user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	var down Rule
	for _, r := range rules {
		if r.Kind == "device_down" {
			down = r
		}
	}
	down.EscalationPolicyID = "11111111-1111-4111-8111-111111111111"
	if err := f.store.UpdateRule(ctx, f.user, "", down.ID, down); !errors.As(err, &form) {
		t.Fatalf("a rule took a policy that doesn't exist: %v", err)
	}
	down.EscalationPolicyID = policyID
	if err := f.store.UpdateRule(ctx, f.user, "", down.ID, down); err != nil {
		t.Fatal(err)
	}
	listed, err := f.store.EscalationPolicies(ctx, f.user.TenantID)
	if err != nil || len(listed) != 1 || listed[0].Rules != 1 || len(listed[0].Steps) != 2 || !slices.Equal(listed[0].Steps[1].ChannelNames, []string{"manager"}) {
		t.Fatalf("listed %+v %v", listed, err)
	}

	notifier := NewNotifier(f.pool, f.box, NewSender())
	at := func(d time.Duration, want ...string) {
		t.Helper()
		f.evaluate(t, start.Add(d))
		if err := notifier.Deliver(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		got := slices.Clone(heard)
		heard = nil
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("at %v heard %v, want %v", d, got, want)
		}
	}
	f.exec(t, `UPDATE devices SET status = 'down'`)
	at(time.Second, "/first")
	at(5 * time.Minute)
	at(11*time.Minute, "/team")    // the first step, once
	at(20 * time.Minute)           // not again
	at(31*time.Minute, "/manager") // the second step
	at(45 * time.Minute)           // the repeat isn't due yet
	at(62*time.Minute, "/manager") // the last step repeats
	firing := f.firing(t)
	if err := f.store.Acknowledge(ctx, f.user, "", firing[0].ID); err != nil {
		t.Fatal(err)
	}
	at(3 * time.Hour) // acknowledged: the chain stops

	// A server that was away sends every step that came due, each once.
	f.exec(t, `UPDATE alerts SET acked_at = NULL, acked_by = '', escalation_step = 0, last_escalated_at = NULL`)
	at(4*time.Hour, "/team", "/manager")

	// Deleting the policy leaves the rule without escalation.
	if err := f.store.DeleteEscalationPolicy(ctx, f.user, "", policyID); err != nil {
		t.Fatal(err)
	}
	at(8 * time.Hour)
}

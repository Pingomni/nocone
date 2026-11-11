package alert

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/auth"
)

type received struct{ method, path, body, signature, token string }

func TestResponseActions(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	start := time.Now()
	f.evaluate(t, start)
	f.exec(t, `DELETE FROM response_actions`)
	f.exec(t, `UPDATE alert_rules SET for_seconds = 0 WHERE kind = 'device_down'`)
	f.exec(t, `UPDATE alert_rules SET enabled = false WHERE kind <> 'device_down'`)
	f.exec(t, `UPDATE devices SET display_name = 'core "one"'`)

	var mu sync.Mutex
	var got []received
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, received{r.Method, r.URL.Path, string(body), r.Header.Get("X-NOCOne-Signature"), r.Header.Get("Authorization")})
		code := status
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = w.Write([]byte("job 42 started"))
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("a request left the saved host") }))
	defer other.Close()
	take := func() []received {
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}

	rules, err := f.store.Rules(ctx, f.user.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	var down string
	for _, r := range rules {
		if r.Kind == "device_down" {
			down = r.ID
		}
	}
	base := Action{Name: "Run playbook", Enabled: true, OnEvent: "firing", RuleIDs: []string{down}, Mode: "auto", MaxPerHour: 2}
	var form auth.FormError
	for name, cfg := range map[string]ActionConfig{
		"no host":             {Method: "POST", URL: "/hook"},
		"template as host":    {Method: "POST", URL: "https://{{.Host}}/hook"},
		"template in host":    {Method: "POST", URL: "https://api.example.com{{.Host}}/hook"},
		"credentials in URL":  {Method: "POST", URL: "https://user:pass@example.com/hook"},
		"odd method":          {Method: "TRACE", URL: srv.URL},
		"host header":         {Method: "POST", URL: srv.URL, Headers: map[string]string{"Host": "elsewhere"}},
		"header with newline": {Method: "POST", URL: srv.URL, Headers: map[string]string{"X-A": "a\r\nX-B: b"}},
		"unknown detail":      {Method: "POST", URL: srv.URL, Body: "{{.Nonsense}}"},
		"broken template":     {Method: "POST", URL: srv.URL, Body: "{{"},
	} {
		a := base
		a.Config = &cfg
		if _, err := f.store.SaveAction(ctx, f.user, "", "", a); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}
	noRules := base
	noRules.RuleIDs, noRules.Config = nil, &ActionConfig{Method: "POST", URL: srv.URL}
	if _, err := f.store.SaveAction(ctx, f.user, "", "", noRules); !errors.As(err, &form) {
		t.Errorf("no rules: %v", err)
	}

	auto := base
	auto.Config = &ActionConfig{Method: "PUT", URL: srv.URL + "/hosts/{{urlpath .Device}}/isolate", Secret: "s3cret",
		Headers: map[string]string{"Authorization": "Bearer job-token"}, Body: `{"device": {{json .Device}}, "why": {{json .Text}}}`}
	autoID, err := f.store.SaveAction(ctx, f.user, "", "", auto)
	if err != nil {
		t.Fatal(err)
	}
	approval := Action{Name: "Open change", Enabled: true, OnEvent: "firing", RuleIDs: []string{down}, Mode: "approval", Config: &ActionConfig{Method: "POST", URL: srv.URL + "/change"}}
	if _, err := f.store.SaveAction(ctx, f.user, "", "", approval); err != nil {
		t.Fatal(err)
	}
	cleared := Action{Name: "Close change", Enabled: true, OnEvent: "resolved", RuleIDs: []string{down}, Mode: "auto", Config: &ActionConfig{Method: "DELETE", URL: srv.URL + "/change"}}
	if _, err := f.store.SaveAction(ctx, f.user, "", "", cleared); err != nil {
		t.Fatal(err)
	}

	// Listing never gives the signing secret back, and gives settings only to those who manage.
	listed, err := f.store.Actions(ctx, f.user.TenantID, true)
	if err != nil || len(listed) != 3 {
		t.Fatalf("listed %+v %v", listed, err)
	}
	for _, a := range listed {
		if a.Config == nil || a.Config.Secret != "" || strings.Contains(a.Target, "/hosts") {
			t.Errorf("listed %+v", a)
		}
	}
	plain, _ := f.store.Actions(ctx, f.user.TenantID, false)
	if plain[0].Config != nil {
		t.Fatal("settings shown to someone who can't manage actions")
	}

	runner := NewActionRunner(f.pool, f.box)
	work := func() {
		t.Helper()
		if err := runner.Work(ctx); err != nil {
			t.Fatal(err)
		}
	}
	runs := func() map[string]string {
		t.Helper()
		list, err := f.store.ActionRuns(ctx, f.user.TenantID, 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range list {
			out[r.Action+"/"+r.Event] += r.State + " "
		}
		return out
	}

	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(time.Second))
	work()
	sent := take()
	if len(sent) != 1 {
		t.Fatalf("the automatic action runs, the other waits: %+v", sent)
	}
	// The device's name is escaped where it goes, and the body is signed.
	if sent[0].method != "PUT" || sent[0].path != `/hosts/core "one"/isolate` || !strings.Contains(sent[0].body, `"device": "core \"one\""`) ||
		!strings.HasPrefix(sent[0].signature, "sha256=") || sent[0].token != "Bearer job-token" {
		t.Fatalf("request %+v", sent[0])
	}
	if got := runs(); got["Run playbook/firing"] != "done " || got["Open change/firing"] != "awaiting " {
		t.Fatalf("runs %v", got)
	}

	// Approval sends it; a second decision on the same run is refused.
	list, _ := f.store.ActionRuns(ctx, f.user.TenantID, 10)
	if list[0].State != "awaiting" {
		t.Fatalf("waiting runs come first: %+v", list[0])
	}
	if err := f.store.DecideRun(ctx, f.user, "", list[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DecideRun(ctx, f.user, "", list[0].ID, false); !errors.Is(err, ErrActionState) {
		t.Fatalf("decided twice: %v", err)
	}
	work()
	if sent := take(); len(sent) != 1 || sent[0].path != "/change" || sent[0].method != "POST" || !strings.Contains(sent[0].body, `"event":"firing"`) {
		t.Fatalf("approved run %+v", sent)
	}

	// A failure is recorded with what the other system said, and isn't tried again by itself.
	mu.Lock()
	status = http.StatusInternalServerError
	mu.Unlock()
	var doneID string
	list, _ = f.store.ActionRuns(ctx, f.user.TenantID, 10)
	for _, r := range list {
		if r.Action == "Run playbook" {
			doneID = r.ID
			if r.Detail != "job 42 started" || r.StatusCode == nil || *r.StatusCode != 200 {
				t.Fatalf("run %+v", r)
			}
		}
	}
	if err := f.store.RunAgain(ctx, f.user, "", doneID); err != nil {
		t.Fatal(err)
	}
	work()
	work()
	if sent := take(); len(sent) != 1 {
		t.Fatalf("a failed run was repeated: %d requests", len(sent))
	}
	if got := runs(); !strings.Contains(got["Run playbook/firing"], "failed") {
		t.Fatalf("runs %v", got)
	}
	// It has now run twice this hour, its limit: the next is skipped without a request.
	if err := f.store.RunAgain(ctx, f.user, "", doneID); err != nil {
		t.Fatal(err)
	}
	work()
	if sent := take(); len(sent) != 0 {
		t.Fatalf("ran past its hourly limit: %+v", sent)
	}
	if got := runs(); !strings.Contains(got["Run playbook/firing"], "skipped") {
		t.Fatalf("runs %v", got)
	}

	// Changing an action without its settings keeps them; a new URL replaces them.
	keep := base
	keep.Name, keep.MaxPerHour = "Run playbook", 50
	if _, err := f.store.SaveAction(ctx, f.user, "", autoID, keep); err != nil {
		t.Fatal(err)
	}
	stored, err := f.store.StoredConfig(ctx, f.user.TenantID, autoID)
	if err != nil || stored.Secret != "s3cret" || stored.Method != "PUT" {
		t.Fatalf("stored %+v %v", stored, err)
	}

	// When the alert clears, the clearing action runs, and nothing is left waiting.
	mu.Lock()
	status = http.StatusOK
	mu.Unlock()
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.exec(t, `DELETE FROM action_runs WHERE state = 'awaiting'`)
	f.exec(t, `INSERT INTO action_runs (tenant_id, action_id, alert_id, event, state) SELECT a.tenant_id, a.id, (SELECT id FROM alerts LIMIT 1), 'firing', 'awaiting' FROM response_actions a WHERE a.name = 'Open change'`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(2*time.Minute))
	work()
	if sent := take(); len(sent) != 1 || sent[0].method != "DELETE" || sent[0].body != "" && !strings.Contains(sent[0].body, `"event":"resolved"`) {
		t.Fatalf("on clearing %+v", sent)
	}
	if got := runs(); !strings.Contains(got["Open change/firing"], "expired") || got["Close change/resolved"] != "done " {
		t.Fatalf("runs %v", got)
	}

	// A silenced alert triggers nothing.
	f.exec(t, `DELETE FROM action_runs`)
	f.exec(t, `UPDATE devices SET status = 'down'`)
	f.evaluate(t, start.Add(3*time.Minute))
	f.exec(t, `DELETE FROM action_runs`)
	f.exec(t, `UPDATE alerts SET ignored_until_ok = true WHERE state <> 'resolved'`)
	f.exec(t, `UPDATE devices SET status = 'up'`)
	f.evaluate(t, start.Add(4*time.Minute))
	work()
	if sent := take(); len(sent) != 0 {
		t.Fatalf("a silenced alert ran an action: %+v", sent)
	}
}

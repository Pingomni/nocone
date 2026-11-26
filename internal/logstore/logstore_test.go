package logstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSearchCannotLeaveItsTenant(t *testing.T) {
	tenant := "3f0c1a52-1111-4222-8333-444455556666"
	got, err := Search{TenantID: tenant, Query: `x" OR tenant:"other"} | delete`, MaxSeverity: 7}.filter()
	if err != nil {
		t.Fatal(err)
	}
	// What was typed is one quoted pattern, with its quote escaped, and nothing after it.
	want := `{tenant="` + tenant + `"} (_msg:~"(?i)x\" OR tenant:\"other\"\\} \\| delete" OR app:~"(?i)x\" OR tenant:\"other\"\\} \\| delete")`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	for name, s := range map[string]Search{
		"no tenant":        {},
		"tenant with text": {TenantID: `a"} OR {tenant="b`},
		"device with text": {TenantID: tenant, DeviceID: `x"}`},
		"listed device":    {TenantID: tenant, Devices: []string{`") OR *`}},
	} {
		if q, err := s.filter(); err == nil {
			t.Errorf("%s was accepted: %s", name, q)
		}
	}
	// Someone who may see no device sees nothing, rather than everything.
	none, err := Search{TenantID: tenant, Devices: []string{}, MaxSeverity: 3}.filter()
	if err != nil || none != `{tenant="`+tenant+`"} device:in("none") severity:<=3` {
		t.Fatalf("no devices: %s %v", none, err)
	}
	if _, err := New("http://127.0.0.1:1").Find(context.Background(), Search{TenantID: tenant}, 10, 0); err == nil || !strings.Contains(err.Error(), "start time") {
		t.Fatalf("a search without a start time: %v", err)
	}
}

func TestAStoreThatRefusesIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "disk is full", http.StatusInsufficientStorage)
	}))
	defer srv.Close()
	c := New(srv.URL)
	err := c.Write(context.Background(), []Entry{{TenantID: "a", DeviceID: "b", Text: "x", At: time.Now()}})
	if err == nil || !strings.Contains(err.Error(), "disk is full") {
		t.Fatalf("write: %v", err)
	}
	if _, err := c.Count(context.Background(), Search{TenantID: "aa", From: time.Now().Add(-time.Hour)}); err == nil {
		t.Fatal("count from a failing store gave no error")
	}
	if err := c.Ping(context.Background()); err == nil {
		t.Fatal("ping of a failing store gave no error")
	}
}

func randomID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// TestAgainstVictoriaLogs runs against the real store, because what matters is how it reads the
// queries. Set NOCONE_TEST_LOGS_URL to run it.
func TestAgainstVictoriaLogs(t *testing.T) {
	url := os.Getenv("NOCONE_TEST_LOGS_URL")
	if url == "" {
		t.Skip("NOCONE_TEST_LOGS_URL is not set")
	}
	ctx := context.Background()
	c := New(url)
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	mine, other := randomID(t), randomID(t)
	router, sw := randomID(t), randomID(t)
	base := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	entries := []Entry{
		{TenantID: mine, DeviceID: router, Facility: 4, Severity: 6, App: "sshd", Text: "Failed password for ROOT from 192.0.2.7 port 22 ssh2", At: base},
		{TenantID: mine, DeviceID: router, Facility: 4, Severity: 5, App: "sshd", Text: `SSHD_LOGIN_FAILED [junos@2636 username="root"]`, At: base.Add(time.Second)},
		{TenantID: mine, DeviceID: sw, Facility: 3, Severity: 3, App: "mib2d", Text: `link "up" on ge-0/0/1 (50%) | a.b`, At: base.Add(2 * time.Second)},
		{TenantID: mine, DeviceID: sw, Facility: 3, Severity: 4, App: "chassisd", Text: "", At: base.Add(3 * time.Second)},
		{TenantID: other, DeviceID: randomID(t), Facility: 3, Severity: 3, App: "x", Text: "Failed password for someone else's root", At: base},
	}
	// Three at one instant, to see that pages don't repeat or skip them.
	for _, text := range []string{"same instant a", "same instant b", "same instant c"} {
		entries = append(entries, Entry{TenantID: mine, DeviceID: sw, Severity: 6, App: "tick", Text: text, At: base.Add(4 * time.Second)})
	}
	if err := c.Write(ctx, entries); err != nil {
		t.Fatal(err)
	}
	all := Search{TenantID: mine, MaxSeverity: 7, From: base.Add(-time.Hour)}
	deadline := time.Now().Add(15 * time.Second)
	for {
		n, err := c.Count(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		if n == 7 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored 7 messages, the store counts %d", n)
		}
		time.Sleep(200 * time.Millisecond)
	}
	count := func(s Search) int {
		t.Helper()
		s.TenantID, s.From = mine, base.Add(-time.Hour)
		n, err := c.Count(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, c := range map[string]struct {
		s    Search
		want int
	}{
		"text in any case, never the other tenant's":  {Search{Query: "failed PASSWORD for root", MaxSeverity: 7}, 1},
		"the program's name":                          {Search{Query: "SSHD", MaxSeverity: 7}, 2},
		"characters that mean something in a pattern": {Search{Query: `(50%) | a.b`, MaxSeverity: 7}, 1},
		"a dot is a dot":                              {Search{Query: `aXb`, MaxSeverity: 7}, 0},
		"a quote":                                     {Search{Query: `username="root"]`, MaxSeverity: 7}, 1},
		"severity and worse":                          {Search{MaxSeverity: 4}, 2},
		"one device":                                  {Search{DeviceID: router, MaxSeverity: 7}, 2},
		"only the devices one may see":                {Search{Devices: []string{router}, MaxSeverity: 7}, 2},
		"no devices one may see":                      {Search{Devices: []string{}, MaxSeverity: 7}, 0},
		"a time range":                                {Search{MaxSeverity: 7, To: base.Add(1500 * time.Millisecond)}, 2},
	} {
		if got := count(c.s); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	// Newest first, in pages that together hold each message once.
	var seen []string
	for offset := 0; offset < 8; offset += 2 {
		page, err := c.Find(ctx, all, 2, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page {
			seen = append(seen, e.Text)
		}
	}
	if len(seen) != 7 || !strings.HasPrefix(seen[0], "same instant") || seen[6] != entries[0].Text {
		t.Fatalf("pages: %q", seen)
	}
	distinct := map[string]bool{}
	for _, text := range seen {
		distinct[text] = true
	}
	if len(distinct) != 7 || !distinct[""] {
		t.Fatalf("pages repeat or lose a message, or the one without text came back changed: %q", seen)
	}
	first, err := c.Find(ctx, Search{TenantID: mine, DeviceID: sw, MaxSeverity: 3, From: base.Add(-time.Hour)}, 5, 0)
	if err != nil || len(first) != 1 {
		t.Fatalf("find: %v %v", first, err)
	}
	if e := first[0]; e.DeviceID != sw || e.App != "mib2d" || e.Severity != 3 || e.Facility != 3 || !e.At.Equal(base.Add(2*time.Second)) || e.Text != entries[2].Text {
		t.Fatalf("a message came back changed: %+v", e)
	}

	// Deleting a tenant removes its messages and leaves everyone else's. Needs -delete.enable.
	if err := c.DeleteTenant(ctx, mine); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteTenant(ctx, `x"} OR {tenant="`+other); err == nil {
		t.Fatal("a tenant that isn't an ID was accepted for deleting")
	}
	deadline = time.Now().Add(30 * time.Second)
	for {
		n, err := c.Count(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d messages of a deleted tenant are still there", n)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if n, err := c.Count(ctx, Search{TenantID: other, MaxSeverity: 7, From: base.Add(-time.Hour)}); err != nil || n != 1 {
		t.Fatalf("the other tenant has %d messages after the delete: %v", n, err)
	}
}

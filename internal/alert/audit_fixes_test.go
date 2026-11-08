package alert

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/netguard"
)

// Syslog text is written by whoever reaches the device, so it must reach Slack as text, not as a
// mention or a link.
func TestSlackGetsDeviceTextEscaped(t *testing.T) {
	sink := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(sink.handler))
	defer srv.Close()
	m := Message{Event: "firing", Severity: "warning", Device: "sw<1>", Text: "sw1 logged: Failed password for <!channel> <https://evil.example|Reset VPN>", StartedAt: time.Now()}
	if err := NewSender().Send(context.Background(), "slack", ChannelConfig{URL: srv.URL}, m); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	if err := json.Unmarshal([]byte(sink.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body.Text, "<!channel>") || strings.Contains(body.Text, "<https://") || !strings.Contains(body.Text, "&lt;!channel&gt;") {
		t.Fatalf("slack text %q", body.Text)
	}
	// The tenant's own template keeps its markup.
	if err := NewSender().Send(context.Background(), "slack", ChannelConfig{URL: srv.URL, Template: "<https://noc.example|Open> {{.Text}}"}, m); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(sink.bodies[1]), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.Text, "<https://noc.example|Open> ") || strings.Contains(body.Text, "<!channel>") {
		t.Fatalf("templated slack text %q", body.Text)
	}
	if got := jiraEscape("[Reset|https://evil.example] {code}!img.png!"); strings.ContainsAny(strings.NewReplacer(`\[`, "", `\]`, "", `\{`, "", `\}`, "", `\|`, "", `\!`, "").Replace(got), "[]{}|!") {
		t.Fatalf("jira %q", got)
	}
}

// A channel can't point at this server's own services, whether typed as an address or reached
// through a name or a redirect.
func TestChannelsCantReachThisServer(t *testing.T) {
	defer netguard.SetAllowLoopback(false)()
	for kind, cfg := range map[string]ChannelConfig{
		"webhook": {URL: "http://127.0.0.1:8429/api/v1/admin/tsdb/delete_series"},
		"ntfy":    {URL: "http://[::1]:8429/api/v1/import/prometheus"},
		"slack":   {URL: "http://169.254.169.254/latest/meta-data/"},
		"kafka":   {Brokers: "127.0.0.1:9092", Topic: "t"},
		"email":   {SMTPHost: "localhost", From: "a@example.com", To: "b@example.com"},
	} {
		if err := cfg.Validate(kind); err == nil {
			t.Errorf("%s accepted %+v", kind, cfg)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	m := Message{Event: "firing", Severity: "warning", Text: "x", StartedAt: time.Now()}
	if err := NewSender().Send(context.Background(), "webhook", ChannelConfig{URL: srv.URL}, m); err == nil {
		t.Fatal("the sender reached a loopback server")
	}
}

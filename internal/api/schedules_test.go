package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
)

// mailbox is enough of a mail server to receive what's sent.
func mailbox(t *testing.T) (int, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	got := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				fmt.Fprint(conn, "220 test\r\n")
				var data strings.Builder
				inData := false
				for {
					line, err := reader.ReadString(10)
					if err != nil {
						return
					}
					switch {
					case inData && line == ".\r\n":
						inData = false
						got <- data.String()
						fmt.Fprint(conn, "250 ok\r\n")
					case inData:
						data.WriteString(line)
					case strings.HasPrefix(line, "DATA"):
						inData = true
						fmt.Fprint(conn, "354 go\r\n")
					case strings.HasPrefix(line, "QUIT"):
						fmt.Fprint(conn, "221 bye\r\n")
						return
					default:
						fmt.Fprint(conn, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, got
}

func TestScheduledReportIsSentOnceAndOnlyToItsTenant(t *testing.T) {
	var pool *pgxpool.Pool
	var server *Server
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) { pool, server = p, s })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	port, inbox := mailbox(t)
	status, body := call(t, http.MethodPost, base+"/channels", fmt.Sprintf(`{"name":"Mail","kind":"email","min_severity":"warning","config":{"smtp_host":"127.0.0.1","smtp_port":%d,"from":"noc@example.net","to":"boss@example.net"}}`, port), admin)
	if status/100 != 2 {
		t.Fatalf("channel %d %s", status, body)
	}
	status, body = call(t, http.MethodPost, base+"/channels", `{"name":"Hook","kind":"webhook","min_severity":"warning","config":{"url":"https://example.net/x"}}`, admin)
	if status/100 != 2 {
		t.Fatalf("webhook %d %s", status, body)
	}
	id := func(name string) string {
		var out string
		err := pool.QueryRow(ctx, `SELECT count(*)::text FROM users`).Scan(&out)
		if err != nil {
			t.Fatal(err)
		}
		_, list := call(t, http.MethodGet, base+"/channels", "", admin)
		found := regexp.MustCompile(`"id":"([0-9a-f-]+)"[^}]*"name":"` + name + `"`).FindStringSubmatch(list)
		if found == nil {
			t.Fatalf("no %s in %s", name, list)
		}
		return found[1]
	}
	if status, _ := call(t, http.MethodPost, base+"/report-schedules", fmt.Sprintf(`{"report":"availability","days":7,"frequency":"weekly","channel_id":%q}`, id("Hook")), admin); status != http.StatusBadRequest {
		t.Fatalf("a webhook can't carry a file: %d", status)
	}
	for _, bad := range []string{`{"report":"secrets","days":7,"frequency":"weekly"`, `{"report":"availability","days":9999,"frequency":"weekly"`, `{"report":"availability","days":7,"frequency":"hourly"`} {
		if status, _ := call(t, http.MethodPost, base+"/report-schedules", bad+fmt.Sprintf(`,"channel_id":%q}`, id("Mail")), admin); status != http.StatusBadRequest {
			t.Errorf("%s accepted: %d", bad, status)
		}
	}
	if status, body := call(t, http.MethodPost, base+"/report-schedules", fmt.Sprintf(`{"report":"availability","days":7,"frequency":"weekly","channel_id":%q}`, id("Mail")), admin); status != http.StatusCreated {
		t.Fatalf("schedule %d %s", status, body)
	}
	// Another tenant's administrator can't use this channel, or see the schedule.
	if err := auth.CreateUser(ctx, pool, "Other", "other-admin", "", "admin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	other := signIn(t, srv.URL, "other-admin", "correct horse battery")
	if status, _ := call(t, http.MethodPost, base+"/report-schedules", fmt.Sprintf(`{"report":"availability","days":7,"frequency":"weekly","channel_id":%q}`, id("Mail")), other); status != http.StatusBadRequest {
		t.Errorf("used another tenant's channel: %d", status)
	}
	if _, list := call(t, http.MethodGet, base+"/report-schedules", "", other); list != "[]\n" {
		t.Errorf("saw another tenant's schedule: %s", list)
	}
	// Not due yet.
	if err := server.SendDueReports(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case mail := <-inbox:
		t.Fatalf("sent early: %s", mail)
	case <-time.After(200 * time.Millisecond):
	}
	later := time.Now().AddDate(0, 0, 8)
	if err := server.SendDueReports(ctx, later); err != nil {
		t.Fatal(err)
	}
	select {
	case mail := <-inbox:
		if !strings.Contains(mail, "availability report") || !strings.Contains(mail, "boss@example.net") {
			t.Fatalf("mail %s", mail)
		}
		attachment := regexp.MustCompile(`(?s)Content-Disposition: attachment[^\r]*\r\n\r\n(.*?)\r\n--`).FindStringSubmatch(mail)
		if attachment == nil {
			t.Fatalf("no attachment: %s", mail)
		}
		csv, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(attachment[1], "\r\n", ""))
		if err != nil || !strings.HasPrefix(string(csv), "Device,Address,Availability %") {
			t.Fatalf("attachment %q %v", csv, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent")
	}
	// It's moved on, so it doesn't go twice.
	if err := server.SendDueReports(ctx, later.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inbox:
		t.Fatal("sent twice")
	case <-time.After(200 * time.Millisecond):
	}
	_, list := call(t, http.MethodGet, base+"/report-schedules", "", admin)
	if !strings.Contains(list, `"last_error":""`) || !strings.Contains(list, `"last_run_at":"`) {
		t.Fatalf("list %s", list)
	}
}

func TestSummaryReportGoesToTelegram(t *testing.T) {
	var server *Server
	srv := testServerWith(t, func(s *Server, _ *pgxpool.Pool) { server = s })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	type sent struct{ path, contentType, body string }
	got := make(chan sent, 4)
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- sent{r.URL.Path, r.Header.Get("Content-Type"), string(body)}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(telegram.Close)
	server.alerts.Sender().TelegramAPI = telegram.URL

	// The summary itself.
	status, body := call(t, http.MethodGet, base+"/reports/summary?days=7", "", admin)
	if status != http.StatusOK || !strings.Contains(body, `"Section","What","Value"`) || !strings.Contains(body, `"Devices monitored"`) || !strings.Contains(body, `"Alerts raised"`) {
		t.Fatalf("summary %d %s", status, body)
	}

	status, body = call(t, http.MethodPost, base+"/channels", `{"name":"Team chat","kind":"telegram","min_severity":"warning","config":{"bot_token":"123:abc","chat_id":"42"}}`, admin)
	if status/100 != 2 {
		t.Fatalf("channel %d %s", status, body)
	}
	_, list := call(t, http.MethodGet, base+"/channels", "", admin)
	channel := regexp.MustCompile(`"id":"([0-9a-f-]+)"[^}]*"name":"Team chat"`).FindStringSubmatch(list)
	if channel == nil {
		t.Fatalf("no channel in %s", list)
	}
	if status, body := call(t, http.MethodPost, base+"/report-schedules", fmt.Sprintf(`{"report":"summary","days":7,"frequency":"weekly","channel_id":%q}`, channel[1]), admin); status != http.StatusCreated {
		t.Fatalf("schedule %d %s", status, body)
	}
	if err := server.SendDueReports(ctx, time.Now().AddDate(0, 0, 8)); err != nil {
		t.Fatal(err)
	}
	var message, document sent
	for range 2 {
		select {
		case s := <-got:
			if strings.HasSuffix(s.path, "/sendMessage") {
				message = s
			} else {
				document = s
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was sent")
		}
	}
	if message.path != "/bot123:abc/sendMessage" || !strings.Contains(message.body, `"chat_id":"42"`) || !strings.Contains(message.body, "NOCOne network summary, last 7 days") || !strings.Contains(message.body, "• Devices monitored: ") {
		t.Fatalf("message %+v", message)
	}
	if document.path != "/bot123:abc/sendDocument" || !strings.HasPrefix(document.contentType, "multipart/form-data") ||
		!regexp.MustCompile(`filename="nocone-summary-\d{4}-\d{2}-\d{2}\.csv"`).MatchString(document.body) || !strings.Contains(document.body, "Section,What,Value") {
		t.Fatalf("document %+v", document)
	}
	_, list = call(t, http.MethodGet, base+"/report-schedules", "", admin)
	if !strings.Contains(list, `"last_error":""`) {
		t.Fatalf("list %s", list)
	}
}

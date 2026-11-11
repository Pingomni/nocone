package forward

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
)

type fixture struct {
	pool  *pgxpool.Pool
	store *Store
	work  *Worker
	user  auth.User
	other auth.User
}

func setup(t *testing.T) fixture {
	t.Helper()
	url := os.Getenv("NOCONE_TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("NOCONE_TEST_DATABASE_URL is not set; run `make dev-up` and `source .dev/env`")
	}
	ctx := context.Background()
	if err := db.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE sessions, login_failures, users CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM audit_forwarders`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.NewService(pool, box, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{pool: pool, store: NewStore(pool, box), work: NewWorker(pool, box)}
	for i, tenant := range []string{"Acme", "Other"} {
		name := "fwd-admin" + strconv.Itoa(i)
		if err := auth.CreateUser(ctx, pool, tenant, name, "", "admin", "correct horse battery"); err != nil {
			t.Fatal(err)
		}
		user, _, err := svc.Login(ctx, name, "correct horse battery", auth.Client{IP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			f.user = user
		} else {
			f.other = user
		}
	}
	return f
}

func (f fixture) audit(t *testing.T, user auth.User, action, target string) {
	t.Helper()
	if err := db.InTenant(context.Background(), f.pool, user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(context.Background(), tx, user.TenantID, user.ID, user.Username, action, target, "192.0.2.5", map[string]any{"why": "test \"quoted\"]"})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAuditLogIsForwardedInOrderAndCatchesUp(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var mu sync.Mutex
	var got []Record
	var signature string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Records []Record `json:"records"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		signature = r.Header.Get("X-NOCOne-Signature")
		got = append(got, body.Records...)
	}))
	defer srv.Close()
	actions := func() string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, r := range got {
			out = append(out, r.Action+":"+r.Target)
		}
		return strings.Join(out, " ")
	}

	var form auth.FormError
	for name, bad := range map[string]Forwarder{
		"no settings":      {Name: "x", Kind: "webhook"},
		"not a URL":        {Name: "x", Kind: "webhook", Config: &Config{URL: "siem"}},
		"splunk, no token": {Name: "x", Kind: "splunk", Config: &Config{URL: srv.URL}},
		"syslog, no host":  {Name: "x", Kind: "syslog", Config: &Config{Protocol: "tcp"}},
		"syslog over what": {Name: "x", Kind: "syslog", Config: &Config{Host: "192.0.2.9", Protocol: "smoke"}},
		"an unknown kind":  {Name: "x", Kind: "carrier-pigeon", Config: &Config{URL: srv.URL}},
	} {
		if _, err := f.store.Save(ctx, f.user, "", "", bad); !errors.As(err, &form) {
			t.Errorf("%s: %v", name, err)
		}
	}

	f.audit(t, f.user, "device.create", "before it existed")
	id, err := f.store.Save(ctx, f.user, "", "", Forwarder{Name: "SIEM", Kind: "webhook", Enabled: true, Config: &Config{URL: srv.URL + "/in?token=in-the-url", Secret: "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute) // past the settling time of everything written in this test
	work := func(at time.Time) {
		t.Helper()
		if err := f.work.Work(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	// A new destination starts from now: only its own creation, written after it, is sent.
	work(later)
	if got := actions(); got != "audit_forwarder.create:SIEM" {
		t.Fatalf("sent %q", got)
	}
	if !strings.HasPrefix(signature, "sha256=") {
		t.Fatalf("signature %q", signature)
	}
	// Another tenant's records are not this destination's.
	f.audit(t, f.other, "user.create", "theirs")
	f.audit(t, f.user, "device.update", "one")
	f.audit(t, f.user, "alert_rule.delete", "two")
	// A record just written waits until it has settled.
	work(time.Now())
	if got := actions(); got != "audit_forwarder.create:SIEM" {
		t.Fatalf("sent before settling: %q", got)
	}
	work(later)
	if got := actions(); got != "audit_forwarder.create:SIEM device.update:one alert_rule.delete:two" {
		t.Fatalf("sent %q", got)
	}

	// The destination goes down: nothing is lost, and what it missed arrives when it is back.
	mu.Lock()
	status = http.StatusBadGateway
	mu.Unlock()
	f.audit(t, f.user, "user.update", "three")
	work(later)
	list, err := f.store.List(ctx, f.user.TenantID)
	if err != nil || len(list) != 1 || list[0].LastError == "" || list[0].FailingSince == nil || list[0].Behind != 1 || list[0].Sent != 3 {
		t.Fatalf("while down: %+v %v", list, err)
	}
	// The listing never gives the secret back, nor the path of the URL as its target.
	if list[0].Config == nil || list[0].Config.Secret != "" || strings.Contains(list[0].Target, "token") || strings.Contains(list[0].LastError, "in-the-url") {
		t.Fatalf("listing %+v config %+v", list[0], list[0].Config)
	}
	f.audit(t, f.user, "user.delete", "four")
	mu.Lock()
	status = http.StatusOK
	mu.Unlock()
	// While failing it is tried less often; given time, it is tried again and catches up.
	work(later.Add(time.Second))
	work(later.Add(10 * time.Minute))
	if got := actions(); !strings.HasSuffix(got, "alert_rule.delete:two user.update:three user.delete:four") {
		t.Fatalf("after coming back: %q", got)
	}
	list, _ = f.store.List(ctx, f.user.TenantID)
	if list[0].LastError != "" || list[0].FailingSince != nil || list[0].Behind != 0 {
		t.Fatalf("after coming back: %+v", list[0])
	}

	// Changing it without typing the secret again keeps the secret.
	if _, err := f.store.Save(ctx, f.user, "", id, Forwarder{Name: "SIEM", Kind: "webhook", Enabled: false, Config: &Config{URL: srv.URL}}); err != nil {
		t.Fatal(err)
	}
	// Turned off, it is sent nothing.
	before := actions()
	f.audit(t, f.user, "device.delete", "five")
	work(later.Add(20 * time.Minute))
	if actions() != before {
		t.Fatalf("sent while off: %q", actions())
	}
	if err := f.store.Delete(ctx, f.other, "", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another tenant deleted it: %v", err)
	}
}

func TestSyslogForwarding(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	lines := make(chan string, 10)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					// Octet counting: the length, a space, then exactly that many bytes.
					size, err := r.ReadString(' ')
					if err != nil {
						return
					}
					n, err := strconv.Atoi(strings.TrimSpace(size))
					if err != nil {
						return
					}
					message := make([]byte, n)
					if _, err := io.ReadFull(r, message); err != nil {
						return
					}
					lines <- string(message)
				}
			}()
		}
	}()
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	if _, err := f.store.Save(ctx, f.user, "", "", Forwarder{Name: "Syslog", Kind: "syslog", Enabled: true, Config: &Config{Host: host, Port: port, Protocol: "tcp"}}); err != nil {
		t.Fatal(err)
	}
	f.audit(t, f.user, "device.update", `core "one"`)
	if err := f.work.Work(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var seen []string
	for range 2 {
		select {
		case line := <-lines:
			seen = append(seen, line)
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d messages arrived: %v", len(seen), seen)
		}
	}
	last := seen[1]
	// RFC 5424, with what the record says as structured data, its values escaped.
	if !strings.HasPrefix(last, "<133>1 ") || !strings.Contains(last, ` nocone - audit [nocone@32473 id="`) || !strings.Contains(last, `action="device.update" target="core \"one\"" ip="192.0.2.5"]`) ||
		!strings.Contains(last, `actor="fwd-admin0"`) || strings.ContainsAny(last, "\n\r") {
		t.Fatalf("message %q", last)
	}

	// The test button sends one record and says whether it arrived.
	if err := f.store.Test(ctx, f.user, "", Forwarder{Name: "Syslog", Kind: "syslog", Config: &Config{Host: host, Port: port, Protocol: "tcp"}}); err != nil {
		t.Fatal(err)
	}
	if line := <-lines; !strings.Contains(line, `action="audit_forwarder.test"`) {
		t.Fatalf("test message %q", line)
	}
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	_, closedPort, _ := net.SplitHostPort(closed.Addr().String())
	closed.Close()
	gone, _ := strconv.Atoi(closedPort)
	var form auth.FormError
	if err := f.store.Test(ctx, f.user, "", Forwarder{Name: "Gone", Kind: "syslog", Config: &Config{Host: host, Port: gone, Protocol: "tcp"}}); !errors.As(err, &form) || !strings.Contains(err.Error(), "connect") {
		t.Fatalf("a server that isn't there: %v", err)
	}
}

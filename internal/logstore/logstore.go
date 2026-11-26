// Package logstore keeps syslog in VictoriaLogs, for installations with more messages than
// PostgreSQL should hold. It is optional: without it, messages stay in PostgreSQL.
//
// Every message carries its tenant and device, and every search is built here from separate
// values, never from text a person typed as a query, so a search can't reach another tenant.
package logstore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Client talks to one VictoriaLogs.
type Client struct {
	base string
	http *http.Client
}

// New creates a client for the store at baseURL, such as http://127.0.0.1:9428.
func New(baseURL string) *Client {
	return &Client{base: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 30 * time.Second}}
}

// Entry is one message.
type Entry struct {
	TenantID string
	DeviceID string
	Facility int
	Severity int
	App      string
	Text     string
	At       time.Time
}

type line struct {
	Time     string `json:"_time"`
	Msg      string `json:"_msg"`
	Tenant   string `json:"tenant"`
	Device   string `json:"device"`
	App      string `json:"app"`
	Severity string `json:"severity"`
	Facility string `json:"facility"`
}

// Write stores messages. The store answers once it has them, and reports nothing about a line it
// couldn't read, so every line is made here and never passed through from outside.
func (c *Client) Write(ctx context.Context, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	for _, e := range entries {
		text := e.Text
		if text == "" {
			text = "-" // the store drops a message without text
		}
		if err := enc.Encode(line{Time: e.At.UTC().Format(time.RFC3339Nano), Msg: text, Tenant: e.TenantID, Device: e.DeviceID,
			App: e.App, Severity: strconv.Itoa(e.Severity), Facility: strconv.Itoa(e.Facility)}); err != nil {
			return err
		}
	}
	// A tenant's device is one stream, which is how the store groups and finds messages fastest.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/insert/jsonline?_stream_fields=tenant,device&_time_field=_time&_msg_field=_msg", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/stream+json")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("write logs: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("write logs: the log store answered %d: %s", res.StatusCode, bytes.TrimSpace(detail))
	}
	return nil
}

// Search says which messages are wanted.
type Search struct {
	TenantID string
	// DeviceID narrows to one device.
	DeviceID string
	// Devices, when not nil, are the only devices whose messages may be returned: what someone
	// with access to part of the network can see. Empty means none.
	Devices []string
	// Query is text to find anywhere in the message or the program's name, in any case.
	Query string
	// MaxSeverity keeps this severity and worse; 7 keeps everything.
	MaxSeverity int
	// From and To bound the time. From is needed: without it the store reads everything it holds.
	From time.Time
	To   time.Time
}

var identifier = regexp.MustCompile(`^[0-9a-fA-F-]{1,64}$`)

// filter writes the search in the store's query language. Identifiers are checked and text is
// quoted, so nothing from a request can change what the query means.
func (s Search) filter() (string, error) {
	if !identifier.MatchString(s.TenantID) {
		return "", errors.New("log search without a tenant")
	}
	stream := `{tenant="` + s.TenantID + `"`
	if s.DeviceID != "" {
		if !identifier.MatchString(s.DeviceID) {
			return "", errors.New("log search for a device that isn't an ID")
		}
		stream += `,device="` + s.DeviceID + `"`
	}
	q := stream + "}"
	if s.Devices != nil {
		quoted := make([]string, 0, len(s.Devices))
		for _, id := range s.Devices {
			if !identifier.MatchString(id) {
				return "", errors.New("log search for a device that isn't an ID")
			}
			quoted = append(quoted, `"`+id+`"`)
		}
		if len(quoted) == 0 {
			quoted = []string{`"none"`}
		}
		q += " device:in(" + strings.Join(quoted, ",") + ")"
	}
	if s.MaxSeverity >= 0 && s.MaxSeverity < 7 {
		q += " severity:<=" + strconv.Itoa(s.MaxSeverity)
	}
	if text := strings.TrimSpace(s.Query); text != "" {
		re := strconv.Quote("(?i)" + regexp.QuoteMeta(text))
		q += " (_msg:~" + re + " OR app:~" + re + ")"
	}
	return q, nil
}

func (c *Client) query(ctx context.Context, s Search, pipes string, each func(map[string]string) error) error {
	filter, err := s.filter()
	if err != nil {
		return err
	}
	if s.From.IsZero() {
		return errors.New("log search without a start time")
	}
	form := url.Values{"query": {filter + pipes}, "start": {s.From.UTC().Format(time.RFC3339Nano)}}
	if !s.To.IsZero() {
		form.Set("end", s.To.UTC().Format(time.RFC3339Nano))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/select/logsql/query", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("search logs: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("search logs: the log store answered %d: %s", res.StatusCode, bytes.TrimSpace(detail))
	}
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		row := map[string]string{}
		if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
			return fmt.Errorf("search logs: read the log store's answer: %w", err)
		}
		if err := each(row); err != nil {
			return err
		}
	}
	return lines.Err()
}

// Find returns a page of matching messages, newest first.
func (c *Client) Find(ctx context.Context, s Search, limit, offset int) ([]Entry, error) {
	out := []Entry{}
	// The further keys keep messages of the same instant in one order from page to page.
	pipes := fmt.Sprintf(" | sort by (_time desc, _stream_id, _msg) offset %d limit %d | fields _time, _msg, device, app, severity, facility", max(offset, 0), max(limit, 1))
	err := c.query(ctx, s, pipes, func(row map[string]string) error {
		at, err := time.Parse(time.RFC3339Nano, row["_time"])
		if err != nil {
			return fmt.Errorf("search logs: a message without a time: %w", err)
		}
		e := Entry{TenantID: s.TenantID, DeviceID: row["device"], App: row["app"], Text: row["_msg"], At: at}
		e.Severity, _ = strconv.Atoi(row["severity"])
		e.Facility, _ = strconv.Atoi(row["facility"])
		if e.Text == "-" {
			e.Text = ""
		}
		out = append(out, e)
		return nil
	})
	return out, err
}

// Count returns how many messages match.
func (c *Client) Count(ctx context.Context, s Search) (int, error) {
	total := 0
	err := c.query(ctx, s, " | stats count() as n", func(row map[string]string) error {
		n, err := strconv.Atoi(row["n"])
		total = n
		return err
	})
	return total, err
}

// DeleteTenant removes every message of a tenant. The store does it in the background, so this
// returns once it has accepted the task.
func (c *Client) DeleteTenant(ctx context.Context, tenantID string) error {
	if !identifier.MatchString(tenantID) {
		return errors.New("delete logs without a tenant")
	}
	form := url.Values{"filter": {`{tenant="` + tenantID + `"}`}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/delete/run_task", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("delete logs: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("delete logs: the log store answered %d: %s", res.StatusCode, bytes.TrimSpace(detail))
	}
	return nil
}

// Ping reports whether the store is there.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/health", nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("the log store answered %d", res.StatusCode)
	}
	return nil
}

package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/webpush"
)

const maxAttempts = 10

// ChannelConfig holds a channel's settings, including secrets. It is encrypted at rest.
type ChannelConfig struct {
	URL      string `json:"url,omitempty"`    // webhook, slack
	Secret   string `json:"secret,omitempty"` // webhook signing secret
	BotToken string `json:"bot_token,omitempty"`
	ChatID   string `json:"chat_id,omitempty"`
	SMTPHost string `json:"smtp_host,omitempty"`
	SMTPPort int    `json:"smtp_port,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	// RoutingKey is a PagerDuty Events API v2 integration key.
	RoutingKey string `json:"routing_key,omitempty"`
	// Project and IssueType say where Jira issues go.
	Project   string `json:"project,omitempty"`
	IssueType string `json:"issue_type,omitempty"`
	// Token is a Splunk HTTP Event Collector token.
	Token string `json:"token,omitempty"`
	// Brokers (host:port, comma-separated), Topic and UseTLS set up Kafka. SASL PLAIN uses Username and Password.
	Brokers string `json:"brokers,omitempty"`
	Topic   string `json:"topic,omitempty"`
	UseTLS  bool   `json:"use_tls,omitempty"`
	// Template replaces the default notification text, using Go text/template syntax.
	Template string `json:"template,omitempty"`
}

// Validate checks the settings for a kind of channel, with messages fit for a form.
func (c ChannelConfig) Validate(kind string) error {
	if c.Template != "" {
		if err := CheckTemplate(c.Template); err != nil {
			return err
		}
	}
	switch kind {
	case "pagerduty":
		if c.RoutingKey == "" {
			return errors.New("enter the PagerDuty routing key")
		}
	case "webhook", "slack", "ntfy", "servicenow", "jira", "splunk":
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("enter a full URL starting with https://")
		}
		if err := netguard.CheckHost(u.Hostname()); err != nil {
			return err
		}
		switch {
		case kind == "splunk" && c.Token == "":
			return errors.New("enter the HTTP Event Collector token")
		case (kind == "servicenow" || kind == "jira") && (c.Username == "" || c.Password == ""):
			return errors.New("enter the username and password or API token")
		case kind == "jira" && c.Project == "":
			return errors.New("enter the project key")
		}
	case "kafka":
		if c.Brokers == "" || c.Topic == "" {
			return errors.New("enter the brokers and topic")
		}
		for _, broker := range strings.Split(c.Brokers, ",") {
			host, _, err := net.SplitHostPort(strings.TrimSpace(broker))
			if err != nil {
				host = strings.TrimSpace(broker)
			}
			if err := netguard.CheckHost(host); err != nil {
				return err
			}
		}
		if c.Username != "" && !c.UseTLS {
			return errors.New("Kafka passwords need TLS turned on")
		}
	case "push":
		// Nothing to set: it goes to the app of everyone who turned notifications on.
	case "telegram":
		if c.BotToken == "" || c.ChatID == "" {
			return errors.New("enter the bot token and chat ID")
		}
	case "email":
		if c.SMTPHost == "" || c.From == "" || c.To == "" {
			return errors.New("enter the mail server, from and to addresses")
		}
		if err := netguard.CheckHost(c.SMTPHost); err != nil {
			return err
		}
		if c.SMTPPort < 0 || c.SMTPPort > 65535 {
			return errors.New("mail server port must be between 1 and 65535")
		}
		if strings.ContainsAny(c.From+c.To, "\r\n") {
			return errors.New("addresses can't contain line breaks")
		}
	default:
		return errors.New("choose a channel type")
	}
	return nil
}

// Target returns a label for the channel that is safe to display, with no secrets.
func (c ChannelConfig) Target(kind string) string {
	switch kind {
	case "pagerduty":
		return "PagerDuty service"
	case "webhook", "slack", "ntfy", "servicenow", "jira", "splunk":
		if u, err := url.Parse(c.URL); err == nil {
			return u.Host
		}
	case "kafka":
		return c.Topic
	case "push":
		return "Everyone's installed app"
	case "telegram":
		return "Chat " + c.ChatID
	case "email":
		return c.To
	}
	return ""
}

// Message is the content of one notification.
type Message struct {
	// Tenant is whose alert it is, for channels that deliver to the tenant's own people.
	Tenant   string `json:"-"`
	AlertID  string `json:"alert_id"`
	Event    string `json:"event"`
	Severity string `json:"severity"`
	Rule     string `json:"rule"`
	DeviceID string `json:"device_id"`
	Device   string `json:"device"`
	Text     string `json:"message"`
	// Host, Location and Fields (the tenant's own device fields, by name) are for templates.
	Host     string            `json:"host,omitempty"`
	Location string            `json:"location,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	// Affected names the customers or projects the device, or the port, belongs to.
	Affected   []string   `json:"affected,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FiredAt    *time.Time `json:"fired_at,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// escaped returns the message with every text that comes from a device or a user passed through
// escape, for channels that read markup. Syslog lines and device names are written by whoever can
// reach the device, so they mustn't become mentions or links in the tenant's chat or tickets. The
// tenant's own template stays as written.
func (m Message) escaped(escape func(string) string) Message {
	m.Rule, m.Device, m.Text, m.Host, m.Location = escape(m.Rule), escape(m.Device), escape(m.Text), escape(m.Host), escape(m.Location)
	if m.Fields != nil {
		fields := make(map[string]string, len(m.Fields))
		for k, v := range m.Fields {
			fields[k] = escape(v)
		}
		m.Fields = fields
	}
	if m.Affected != nil {
		affected := make([]string, len(m.Affected))
		for i, a := range m.Affected {
			affected[i] = escape(a)
		}
		m.Affected = affected
	}
	return m
}

// slackEscape escapes the three characters Slack reads as markup, so <!channel> and <url|label>
// arrive as text.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// jiraEscape escapes the wiki markup that makes links, macros, tables and images in Jira.
var jiraEscape = strings.NewReplacer("[", "\\[", "]", "\\]", "{", "\\{", "}", "\\}", "|", "\\|", "!", "\\!").Replace

func (m Message) subject() string {
	text := m.Text
	if len(m.Affected) > 0 {
		text += " (affects " + affectedList(m.Affected) + ")"
	}
	if m.Event == "resolved" {
		return "Resolved: " + text
	}
	if m.Event == "escalated" {
		return "Unacknowledged " + m.Severity + ": " + text
	}
	return strings.ToUpper(m.Severity[:1]) + m.Severity[1:] + ": " + text
}

// affectedList names up to three, then says how many more.
func affectedList(names []string) string {
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:3], ", ") + " and " + strconv.Itoa(len(names)-3) + " more"
}

// render uses a channel's template if it has one. A template failing at send time falls back to
// the default text, because a broken template must never lose an alert.
func (m Message) render(cfg ChannelConfig) string {
	if cfg.Template == "" {
		return m.subject()
	}
	tmpl, err := parseTemplate(cfg.Template)
	if err != nil {
		return m.subject()
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, m); err != nil || b.Len() == 0 {
		return m.subject()
	}
	return b.String()
}

// Sender delivers messages. Its URLs can be replaced in tests.
type Sender struct {
	HTTP         *http.Client
	TelegramAPI  string
	PagerDutyAPI string
	// Push delivers to people's installed apps. Nil where that isn't set up.
	Push *webpush.Service
}

// NewSender creates a Sender with a bounded timeout.
func NewSender() *Sender {
	return &Sender{HTTP: netguard.HTTPClient(10*time.Second, true), TelegramAPI: "https://api.telegram.org", PagerDutyAPI: "https://events.pagerduty.com"}
}

// Send delivers one message. Errors never include the URL, which can contain a secret token.
func (s *Sender) Send(ctx context.Context, kind string, cfg ChannelConfig, m Message) error {
	switch kind {
	case "push":
		if s.Push == nil || m.Tenant == "" {
			return errors.New("app notifications aren't available here")
		}
		path := "/alerts"
		if m.DeviceID != "" {
			path = "/devices/" + m.DeviceID
		}
		title := m.Device
		if title == "" {
			title = branding.Name()
		}
		return s.Push.SendToTenant(ctx, m.Tenant, m.DeviceID, webpush.Notification{
			Title: title, Body: m.subject(), Path: path, Tag: "alert-" + m.AlertID, Urgent: m.Severity == "critical" && m.Event != "resolved",
		})
	case "webhook":
		body, err := json.Marshal(m)
		if err != nil {
			return err
		}
		headers := map[string]string{}
		if cfg.Secret != "" {
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			mac.Write(body)
			headers["X-NOCOne-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return s.post(ctx, cfg.URL, body, headers)
	case "slack":
		body, err := json.Marshal(map[string]string{"text": m.escaped(slackEscape).render(cfg)})
		if err != nil {
			return err
		}
		return s.post(ctx, cfg.URL, body, nil)
	case "telegram":
		body, err := json.Marshal(map[string]string{"chat_id": cfg.ChatID, "text": branding.Name() + "\n" + m.render(cfg)})
		if err != nil {
			return err
		}
		return s.post(ctx, s.TelegramAPI+"/bot"+cfg.BotToken+"/sendMessage", body, nil)
	case "ntfy":
		priority := map[string]string{"critical": "urgent", "serious": "high", "warning": "default"}[m.Severity]
		if m.Event == "resolved" {
			priority = "low"
		}
		return s.post(ctx, cfg.URL, []byte(m.render(cfg)), map[string]string{"Title": sanitizeHeader(branding.Name() + ": " + m.Device), "Priority": priority, "Content-Type": "text/plain; charset=utf-8"})
	case "pagerduty":
		action := "trigger"
		if m.Event == "resolved" {
			action = "resolve"
		}
		severity := map[string]string{"critical": "critical", "serious": "error", "warning": "warning"}[m.Severity]
		if severity == "" {
			severity = "info"
		}
		body, err := json.Marshal(map[string]any{
			"routing_key":  cfg.RoutingKey,
			"event_action": action,
			"dedup_key":    "nocone-" + m.AlertID, // ties the resolve to its trigger
			"payload": map[string]string{
				"summary": m.render(cfg), "source": m.Device, "severity": severity, "component": m.Rule,
			},
		})
		if err != nil {
			return err
		}
		return s.post(ctx, s.PagerDutyAPI+"/v2/enqueue", body, nil)
	case "email":
		return sendEmail(ctx, cfg, m)
	case "servicenow":
		return s.sendServiceNow(ctx, cfg, m)
	case "jira":
		return s.sendJira(ctx, cfg, m)
	case "splunk":
		return s.sendSplunk(ctx, cfg, m)
	case "kafka":
		return sendKafka(ctx, cfg, m)
	}
	return fmt.Errorf("unknown channel type %q", kind)
}

func (s *Sender) post(ctx context.Context, target string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "NOCOne")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := s.HTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // drop the URL
		}
		return fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("the server answered with status %d", res.StatusCode)
	}
	return nil
}

func sendEmail(ctx context.Context, cfg ChannelConfig, m Message) error {
	port := cfg.SMTPPort
	if port == 0 {
		port = 587
	}
	addr := net.JoinHostPort(cfg.SMTPHost, strconv.Itoa(port))
	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)
	}
	recipients := strings.FieldsFunc(cfg.To, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
	body := fmt.Sprintf("Device: %s\nRule: %s\nStarted: %s\n\n%s\n", m.Device, m.Rule, m.StartedAt.UTC().Format(time.RFC1123), m.Text)
	msg := "From: " + cfg.From + "\r\nTo: " + strings.Join(recipients, ", ") +
		"\r\nSubject: " + mime.QEncoding.Encode("utf-8", sanitizeHeader(m.render(cfg))) +
		"\r\nDate: " + time.Now().UTC().Format(time.RFC1123Z) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		strings.ReplaceAll(body, "\n", "\r\n")
	return deliverMail(ctx, addr, auth, cfg.From, recipients, msg)
}

// SendReport mails a file, encoded so that its content can't break out of the message.
func SendReport(ctx context.Context, cfg ChannelConfig, subject, body, filename string, content []byte) error {
	port := cfg.SMTPPort
	if port == 0 {
		port = 587
	}
	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)
	}
	recipients := strings.FieldsFunc(cfg.To, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
	encoded := base64.StdEncoding.EncodeToString(content)
	var lines strings.Builder
	for len(encoded) > 76 {
		lines.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	lines.WriteString(encoded)
	const boundary = "nocone-report-boundary"
	kind := "text/csv"
	if strings.HasSuffix(filename, ".html") {
		kind = "text/html"
	}
	msg := "From: " + cfg.From + "\r\nTo: " + strings.Join(recipients, ", ") +
		"\r\nSubject: " + mime.QEncoding.Encode("utf-8", sanitizeHeader(subject)) +
		"\r\nDate: " + time.Now().UTC().Format(time.RFC1123Z) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=\"" + boundary + "\"\r\n\r\n" +
		"--" + boundary + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + strings.ReplaceAll(body, "\n", "\r\n") + "\r\n" +
		"--" + boundary + "\r\nContent-Type: " + kind + "; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: attachment; filename=\"" + sanitizeHeader(filename) + "\"\r\n\r\n" + lines.String() + "\r\n--" + boundary + "--\r\n"
	return deliverMail(ctx, net.JoinHostPort(cfg.SMTPHost, strconv.Itoa(port)), auth, cfg.From, recipients, msg)
}

func deliverMail(ctx context.Context, addr string, auth smtp.Auth, from string, recipients []string, msg string) error {
	// net/smtp has no context support, so cancellation is handled by running it aside.
	done := make(chan error, 1)
	go func() { done <- sendMail(addr, auth, from, recipients, []byte(msg)) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(30 * time.Second):
		return errors.New("the mail server didn't respond in time")
	}
}

// sendMail does what smtp.SendMail does, but connects through the guard, so a channel can't
// talk SMTP to a service on this server.
func sendMail(addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	conn, err := netguard.Dialer(15*time.Second).Dial("tcp", addr)
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if err := c.Hello("localhost"); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if auth != nil {
		if ok, _ := c.Extension("AUTH"); !ok {
			return errors.New("the mail server doesn't support sign-in")
		}
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// Notifier delivers the outbox.
type Notifier struct {
	pool   *pgxpool.Pool
	box    *secret.Box
	sender *Sender
}

// NewNotifier creates a Notifier.
func NewNotifier(pool *pgxpool.Pool, box *secret.Box, sender *Sender) *Notifier {
	return &Notifier{pool: pool, box: box, sender: sender}
}

// Run delivers due notifications every 5 seconds until ctx is cancelled.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := n.Deliver(ctx); err != nil && ctx.Err() == nil {
				slog.Error("deliver notifications", "error", err)
			}
		}
	}
}

type delivery struct {
	id                  int64
	tenantID, channelID string
	kind                string
	sealed              []byte
	template            *string
	attempts            int
	msg                 Message
}

// Deliver sends everything that is due. Each row is claimed by moving its next attempt into
// the future, so a crash mid-send means a later retry and never a lost message.
func (n *Notifier) Deliver(ctx context.Context) error {
	var items []delivery
	err := db.AsSystem(ctx, n.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM notifications
				WHERE sent_at IS NULL AND failed_at IS NULL AND next_attempt_at <= now() AND `+db.TenantActive+`
				ORDER BY next_attempt_at LIMIT 50 FOR UPDATE SKIP LOCKED
			), claimed AS (
				UPDATE notifications x SET next_attempt_at = now() + interval '2 minutes', attempts = x.attempts + 1
				FROM due WHERE x.id = due.id RETURNING x.*
			)
			SELECT c.id, c.tenant_id::text, c.channel_id::text, ch.kind, ch.config, ch.template, c.attempts, c.event, a.id::text,
			       a.severity, r.name, COALESCE(a.device_id::text, ''), COALESCE(`+deviceLabel+`, CASE r.kind WHEN 'collector_offline' THEN 'Collector' ELSE 'Service check' END), a.message, a.started_at, a.fired_at, a.resolved_at,
			       COALESCE(d.host, ''), COALESCE(d.sys_location, ''),
			       COALESCE((SELECT jsonb_object_agg(f.name, d.custom->>f.id::text) FROM device_fields f WHERE f.tenant_id = d.tenant_id AND d.custom ? f.id::text), '{}'),
			       COALESCE((SELECT array_agg(x.name) FROM clients_affected(a.device_id,
			           (SELECT p.id FROM ports p WHERE p.id = CASE WHEN a.entity_key ~ '^[0-9a-f-]{36}$' THEN a.entity_key::uuid END)) x), '{}')
			FROM claimed c
			JOIN notification_channels ch ON ch.id = c.channel_id
			JOIN alerts a ON a.id = c.alert_id
			JOIN alert_rules r ON r.id = a.rule_id
			LEFT JOIN devices d ON d.id = a.device_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d delivery
			if err := rows.Scan(&d.id, &d.tenantID, &d.channelID, &d.kind, &d.sealed, &d.template, &d.attempts, &d.msg.Event, &d.msg.AlertID,
				&d.msg.Severity, &d.msg.Rule, &d.msg.DeviceID, &d.msg.Device, &d.msg.Text, &d.msg.StartedAt, &d.msg.FiredAt, &d.msg.ResolvedAt,
				&d.msg.Host, &d.msg.Location, &d.msg.Fields, &d.msg.Affected); err != nil {
				return err
			}
			d.msg.Tenant = d.tenantID
			items = append(items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, d := range items {
		sendErr := n.sendOne(ctx, d)
		if err := n.record(ctx, d, sendErr); err != nil {
			slog.Error("record notification", "id", d.id, "error", err)
		}
	}
	return nil
}

func (n *Notifier) sendOne(ctx context.Context, d delivery) error {
	cfg, err := openChannelConfig(n.box, d.sealed, d.channelID)
	if err != nil {
		return errors.New("stored channel settings can't be read")
	}
	if d.template != nil {
		cfg.Template = *d.template
	}
	sendCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return n.sender.Send(sendCtx, d.kind, cfg, d.msg)
}

func (n *Notifier) record(ctx context.Context, d delivery, sendErr error) error {
	return db.InTenant(ctx, n.pool, d.tenantID, func(tx pgx.Tx) error {
		if sendErr == nil {
			if _, err := tx.Exec(ctx, `UPDATE notifications SET sent_at = now() WHERE id = $1`, d.id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE notification_channels SET last_sent_at = now(), last_error = '' WHERE id = $1`, d.channelID)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_channels SET last_error = $2 WHERE id = $1`, d.channelID, truncateError(sendErr.Error())); err != nil {
			return err
		}
		if d.attempts >= maxAttempts {
			_, err := tx.Exec(ctx, `UPDATE notifications SET failed_at = now() WHERE id = $1`, d.id)
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE notifications SET next_attempt_at = now() + $2 * interval '1 second' WHERE id = $1`, d.id, backoffSeconds(d.attempts))
		return err
	})
}

// backoffSeconds doubles from 30 seconds up to an hour.
func backoffSeconds(attempts int) int {
	seconds := 30
	for i := 1; i < attempts && seconds < 3600; i++ {
		seconds *= 2
	}
	return min(seconds, 3600)
}

func truncateError(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// ErrNotReportChannel means a channel can't carry a report: only email and Telegram can.
var ErrNotReportChannel = errors.New("reports go to an email or Telegram channel")

// ReportChannel reads a channel that can carry a report, which is an email or Telegram channel.
func (s *Store) ReportChannel(ctx context.Context, tenantID, id string) (string, ChannelConfig, error) {
	var kind string
	var sealed []byte
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, config FROM notification_channels WHERE id = $1`, id).Scan(&kind, &sealed)
	})
	if err != nil {
		return "", ChannelConfig{}, err
	}
	if kind != "email" && kind != "telegram" {
		return "", ChannelConfig{}, ErrNotReportChannel
	}
	cfg, err := openChannelConfig(s.box, sealed, id)
	return kind, cfg, err
}

// SendReport delivers a report: by email with the file attached, or to Telegram as a message
// followed by the file.
func (s *Store) SendReport(ctx context.Context, tenantID, channelID, subject, body, filename string, content []byte) error {
	kind, cfg, err := s.ReportChannel(ctx, tenantID, channelID)
	if err != nil {
		return fmt.Errorf("read channel: %w", err)
	}
	if kind == "email" {
		return SendReport(ctx, cfg, subject, body, filename, content)
	}
	return s.sender.TelegramReport(ctx, cfg, body, filename, content)
}

// Sender is what delivers this store's messages, so that tests can point it elsewhere.
func (s *Store) Sender() *Sender { return s.sender }

// telegramLimit is the most text one Telegram message holds.
const telegramLimit = 4096

// TelegramReport sends a message, then the file, to a Telegram chat.
func (s *Sender) TelegramReport(ctx context.Context, cfg ChannelConfig, text, filename string, content []byte) error {
	if len([]rune(text)) > telegramLimit {
		text = string([]rune(text)[:telegramLimit-20]) + "\n… (more in the file)"
	}
	body, err := json.Marshal(map[string]string{"chat_id": cfg.ChatID, "text": text})
	if err != nil {
		return err
	}
	if err := s.post(ctx, s.TelegramAPI+"/bot"+cfg.BotToken+"/sendMessage", body, nil); err != nil {
		return err
	}
	if len(content) == 0 {
		return nil
	}
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	if err := w.WriteField("chat_id", cfg.ChatID); err != nil {
		return err
	}
	part, err := w.CreateFormFile("document", filename)
	if err != nil {
		return err
	}
	if _, err := part.Write(content); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return s.post(ctx, s.TelegramAPI+"/bot"+cfg.BotToken+"/sendDocument", form.Bytes(), map[string]string{"Content-Type": w.FormDataContentType()})
}

func openChannelConfig(box *secret.Box, sealed []byte, channelID string) (ChannelConfig, error) {
	var cfg ChannelConfig
	plain, err := box.Open(sealed, "channel:"+channelID)
	if err != nil {
		return cfg, err
	}
	return cfg, json.Unmarshal(plain, &cfg)
}

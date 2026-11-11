package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/secret"
)

// A response action is a request sent to another system when an alert of chosen rules fires or
// clears: an automation tool that runs a playbook, a router's own API, a ticket system. It runs by
// itself, or waits for someone to approve it. Several things keep it from doing harm:
//
//   - It goes only to the host it was saved with: details of the alert can fill in the path and the
//     body, never the host.
//   - It runs once. A failed run isn't tried again, because the request may not be safe to repeat;
//     someone can run it again by hand.
//   - More runs in an hour than the action allows are skipped, so a flapping alert can't hammer
//     the other system.
//   - A silenced alert triggers nothing, and a run waiting for approval expires after a day or
//     when its alert clears.
//   - Every run is kept, with who approved it and what the other system answered.

const (
	maxActions        = 50
	maxActionBody     = 8000
	approvalLifetime  = 24 * time.Hour
	actionTimeout     = 20 * time.Second
	maxActionResponse = 300
)

// ErrActionState means a run isn't waiting for the decision someone tried to make.
var ErrActionState = errors.New("that run isn't waiting any more")

// ActionConfig is where an action goes and what it carries. It is stored sealed.
type ActionConfig struct {
	Method string `json:"method"`
	// URL may use details of the alert after the host, such as https://api.example.com/hosts/{{urlpath .Host}}.
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	// Body is a template. Empty sends the alert as JSON, as a webhook channel does.
	Body string `json:"body"`
	// Secret signs the body in X-NOCOne-Signature, as for webhook channels.
	Secret string `json:"secret"`
}

// Action is a response action as shown to people. Config is only filled in for those who manage them.
type Action struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Enabled    bool     `json:"enabled"`
	OnEvent    string   `json:"on_event"`
	RuleIDs    []string `json:"rule_ids"`
	Mode       string   `json:"mode"`
	MaxPerHour int      `json:"max_per_hour"`
	Target     string   `json:"target"`
	CreatedBy  string   `json:"created_by"`
	// Config is nil when saving keeps the stored one.
	Config *ActionConfig `json:"config,omitempty"`
}

// ActionRun is one time an action was asked for.
type ActionRun struct {
	ID          string     `json:"id"`
	ActionID    string     `json:"action_id"`
	Action      string     `json:"action"`
	AlertID     string     `json:"alert_id"`
	Event       string     `json:"event"`
	Summary     string     `json:"summary"`
	State       string     `json:"state"`
	Detail      string     `json:"detail"`
	StatusCode  *int       `json:"status_code"`
	RequestedAt time.Time  `json:"requested_at"`
	DecidedBy   string     `json:"decided_by"`
	DecidedAt   *time.Time `json:"decided_at"`
	RanAt       *time.Time `json:"ran_at"`
}

var actionFuncs = func() template.FuncMap {
	funcs := template.FuncMap{
		// json writes a value as JSON, quotes included, so a device's name can't break out of a body.
		"json": func(v any) (string, error) {
			b, err := json.Marshal(v)
			return string(b), err
		},
		// urlpath escapes a value for use inside a URL's path or query.
		"urlpath": url.PathEscape,
	}
	for k, v := range templateFuncs {
		funcs[k] = v
	}
	return funcs
}()

func renderAction(text string, m Message) (string, error) {
	tmpl, err := template.New("action").Option("missingkey=zero").Funcs(actionFuncs).Parse(text)
	if err != nil {
		return "", errors.New("the template isn't valid: " + strings.TrimPrefix(err.Error(), "template: action:"))
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, m); err != nil {
		if found := unknownField.FindStringSubmatch(err.Error()); found != nil {
			return "", fmt.Errorf("there's no detail called .%s; use one from the list", found[1])
		}
		return "", errors.New("the template can't be filled in: " + strings.TrimPrefix(err.Error(), "template: action:"))
	}
	return b.String(), nil
}

var actionMethods = []string{"POST", "PUT", "PATCH", "DELETE", "GET"}

// forbiddenHeaders are set by the request itself, or would let a header change where it goes.
var forbiddenHeaders = []string{"host", "content-length", "transfer-encoding", "connection", "x-nocone-signature"}

// fixedHost returns the scheme and host of an action's URL, which must come before any template.
func fixedHost(raw string) (*url.URL, error) {
	plain := raw
	if i := strings.Index(raw, "{{"); i >= 0 {
		plain = raw[:i]
	}
	u, err := url.Parse(plain)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, errors.New("enter a full URL starting with https://")
	}
	// The host has to end before the template starts: https://api.example.com/{{...}}, never https://{{...}}.
	rest := strings.TrimPrefix(plain, u.Scheme+"://")
	if !strings.ContainsAny(rest, "/?") && plain != raw {
		return nil, errors.New("details of the alert can go in the path, after the host and a /, not in the host")
	}
	return u, nil
}

// Validate checks an action's settings and tries its templates on a sample alert.
func (c *ActionConfig) Validate() error {
	c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
	c.URL = strings.TrimSpace(c.URL)
	if !slices.Contains(actionMethods, c.Method) {
		return errors.New("choose a method: POST, PUT, PATCH, DELETE or GET")
	}
	if len(c.URL) > 1000 {
		return errors.New("the URL is too long")
	}
	u, err := fixedHost(c.URL)
	if err != nil {
		return err
	}
	if err := netguard.CheckHost(u.Hostname()); err != nil {
		return err
	}
	if len(c.Body) > maxActionBody {
		return fmt.Errorf("the body must be at most %d characters", maxActionBody)
	}
	if len(c.Headers) > 20 {
		return errors.New("use at most 20 headers")
	}
	for name, value := range c.Headers {
		if name == "" || len(name) > 100 || len(value) > 2000 || strings.ContainsAny(name+value, "\r\n") || strings.ContainsAny(name, " :") {
			return errors.New("a header isn't valid: " + truncateText(name, 40))
		}
		if slices.Contains(forbiddenHeaders, strings.ToLower(name)) {
			return errors.New("the " + name + " header can't be set")
		}
	}
	if _, _, err := c.render(SampleMessage()); err != nil {
		return err
	}
	return nil
}

// render fills in the URL and body for an alert. The URL must still point at the saved host.
func (c ActionConfig) render(m Message) (string, []byte, error) {
	want, err := fixedHost(c.URL)
	if err != nil {
		return "", nil, err
	}
	target, err := renderAction(c.URL, m)
	if err != nil {
		return "", nil, err
	}
	got, err := url.Parse(target)
	if err != nil || got.Scheme != want.Scheme || got.Host != want.Host || got.User != nil {
		return "", nil, errors.New("the filled-in URL doesn't point at the saved host")
	}
	if c.Body == "" {
		body, err := json.Marshal(m)
		return target, body, err
	}
	body, err := renderAction(c.Body, m)
	if err != nil {
		return "", nil, err
	}
	return target, []byte(body), nil
}

func (a *Action) validate(ctx context.Context, tx pgx.Tx) error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" || len(a.Name) > 128 {
		return auth.FormError("Enter a name of up to 128 characters.")
	}
	if a.OnEvent != "firing" && a.OnEvent != "resolved" {
		return auth.FormError("Choose whether it runs when an alert fires or when it clears.")
	}
	if a.Mode != "auto" && a.Mode != "approval" {
		return auth.FormError("Choose whether it runs by itself or waits for approval.")
	}
	if a.MaxPerHour == 0 {
		a.MaxPerHour = 10
	}
	if a.MaxPerHour < 1 || a.MaxPerHour > 1000 {
		return auth.FormError("Runs in an hour must be between 1 and 1000.")
	}
	a.RuleIDs = slices.Compact(slices.Sorted(slices.Values(a.RuleIDs)))
	if len(a.RuleIDs) == 0 || len(a.RuleIDs) > 100 {
		return auth.FormError("Choose between 1 and 100 alert rules.")
	}
	for _, id := range a.RuleIDs {
		if !policyID.MatchString(id) {
			return auth.FormError("A rule doesn't exist.")
		}
	}
	var known int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM alert_rules WHERE id::text = ANY($1::text[])`, a.RuleIDs).Scan(&known); err != nil {
		return err
	}
	if known != len(a.RuleIDs) {
		return auth.FormError("A rule doesn't exist.")
	}
	if a.Config != nil {
		if err := a.Config.Validate(); err != nil {
			return auth.FormError(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
		}
		u, _ := fixedHost(a.Config.URL)
		a.Target = a.Config.Method + " " + u.Host
	}
	return nil
}

func sealAction(box *secret.Box, id string, c ActionConfig) ([]byte, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return box.Seal(plain, "action:"+id)
}

func openAction(box *secret.Box, id string, sealed []byte) (ActionConfig, error) {
	var c ActionConfig
	plain, err := box.Open(sealed, "action:"+id)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(plain, &c)
}

// Actions lists a tenant's response actions. Their settings are included only when withConfig is
// set, for people who manage them; a signing secret is never sent back.
func (s *Store) Actions(ctx context.Context, tenantID string, withConfig bool) ([]Action, error) {
	out := []Action{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, name, enabled, on_event, rule_ids::text[], mode, max_per_hour, target, created_by, config FROM response_actions ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a Action
			var sealed []byte
			if err := rows.Scan(&a.ID, &a.Name, &a.Enabled, &a.OnEvent, &a.RuleIDs, &a.Mode, &a.MaxPerHour, &a.Target, &a.CreatedBy, &sealed); err != nil {
				return err
			}
			if withConfig {
				if c, err := openAction(s.box, a.ID, sealed); err == nil {
					c.Secret = ""
					a.Config = &c
				}
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// SaveAction creates an action, or changes the one with id. Without a Config, a change keeps the
// stored one; with one but no Secret, it keeps the stored signing secret.
func (s *Store) SaveAction(ctx context.Context, user auth.User, ip, id string, a Action) (string, error) {
	err := db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		if err := a.validate(ctx, tx); err != nil {
			return err
		}
		verb := "response_action.update"
		if id == "" {
			verb = "response_action.create"
			if a.Config == nil {
				return auth.FormError("Enter where the action goes.")
			}
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM response_actions`).Scan(&count); err != nil {
				return err
			}
			if count >= maxActions {
				return auth.FormError(fmt.Sprintf("You can have at most %d response actions.", maxActions))
			}
			if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
				return err
			}
			sealed, err := sealAction(s.box, id, *a.Config)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO response_actions (id, tenant_id, name, enabled, on_event, rule_ids, mode, max_per_hour, target, config, created_by)
				VALUES ($1, $2, $3, $4, $5, $6::uuid[], $7, $8, $9, $10, $11)`,
				id, user.TenantID, a.Name, a.Enabled, a.OnEvent, a.RuleIDs, a.Mode, a.MaxPerHour, a.Target, sealed, user.Username)
			if err != nil {
				return err
			}
		} else {
			var sealed []byte
			var target string
			err := tx.QueryRow(ctx, `SELECT config, target FROM response_actions WHERE id = $1 FOR UPDATE`, id).Scan(&sealed, &target)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if a.Config != nil {
				if a.Config.Secret == "" {
					if old, err := openAction(s.box, id, sealed); err == nil {
						a.Config.Secret = old.Secret
					}
				}
				if sealed, err = sealAction(s.box, id, *a.Config); err != nil {
					return err
				}
				target = a.Target
			}
			if _, err := tx.Exec(ctx, `
				UPDATE response_actions SET name = $2, enabled = $3, on_event = $4, rule_ids = $5::uuid[], mode = $6, max_per_hour = $7, target = $8, config = $9 WHERE id = $1`,
				id, a.Name, a.Enabled, a.OnEvent, a.RuleIDs, a.Mode, a.MaxPerHour, target, sealed); err != nil {
				return err
			}
			a.Target = target
		}
		// The audit log says where it goes, never the path, headers or body, which can hold secrets.
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, a.Name, ip,
			map[string]any{"target": a.Target, "on_event": a.OnEvent, "mode": a.Mode, "rules": len(a.RuleIDs), "max_per_hour": a.MaxPerHour, "enabled": a.Enabled, "settings_changed": a.Config != nil})
	})
	if duplicateName(err) {
		return "", auth.FormError("Another action already has that name.")
	}
	return id, err
}

// DeleteAction removes an action and its history.
func (s *Store) DeleteAction(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM response_actions WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "response_action.delete", name, ip, nil)
	})
}

// ActionRuns lists runs: those waiting for approval first, then the latest.
func (s *Store) ActionRuns(ctx context.Context, tenantID string, limit int) ([]ActionRun, error) {
	out := []ActionRun{}
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT r.id::text, r.action_id::text, a.name, COALESCE(r.alert_id::text, ''), r.event, r.summary, r.state, r.detail, r.status_code,
				r.requested_at, r.decided_by, r.decided_at, r.ran_at
			FROM action_runs r JOIN response_actions a ON a.id = r.action_id
			ORDER BY r.state = 'awaiting' DESC, r.requested_at DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r ActionRun
			if err := rows.Scan(&r.ID, &r.ActionID, &r.Action, &r.AlertID, &r.Event, &r.Summary, &r.State, &r.Detail, &r.StatusCode, &r.RequestedAt, &r.DecidedBy, &r.DecidedAt, &r.RanAt); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// DecideRun approves or rejects a run that is waiting.
func (s *Store) DecideRun(ctx context.Context, user auth.User, ip, id string, approve bool) error {
	state, verb := "rejected", "response_action.reject"
	if approve {
		state, verb = "queued", "response_action.approve"
	}
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name, summary string
		err := tx.QueryRow(ctx, `
			UPDATE action_runs r SET state = $2, decided_by = $3, decided_at = now()
			FROM response_actions a WHERE r.id = $1 AND a.id = r.action_id AND r.state = 'awaiting' RETURNING a.name, r.summary`,
			id, state, user.Username).Scan(&name, &summary)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrActionState
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, verb, name, ip, map[string]any{"run": id, "alert": summary})
	})
}

// RunAgain queues a new run of a finished one, for the same alert, on someone's say-so.
func (s *Store) RunAgain(ctx context.Context, user auth.User, ip, id string) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var name, summary string
		err := tx.QueryRow(ctx, `
			INSERT INTO action_runs (tenant_id, action_id, alert_id, event, summary, state, decided_by, decided_at)
			SELECT r.tenant_id, r.action_id, r.alert_id, r.event, r.summary, 'queued', $2, now()
			FROM action_runs r JOIN response_actions a ON a.id = r.action_id
			WHERE r.id = $1 AND r.state IN ('done', 'failed', 'skipped', 'expired', 'rejected') AND r.alert_id IS NOT NULL AND a.enabled
			RETURNING (SELECT name FROM response_actions WHERE id = action_id), summary`, id, user.Username).Scan(&name, &summary)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrActionState
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "response_action.run_again", name, ip, map[string]any{"alert": summary})
	})
}

// requestActions asks for the actions of a rule when one of its alerts fires or clears.
func requestActions(ctx context.Context, tx pgx.Tx, r rule, alertID, event string) error {
	if event != "firing" && event != "resolved" {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO action_runs (tenant_id, action_id, alert_id, event, summary, state)
		SELECT a.tenant_id, a.id, $2::uuid, $3, (SELECT message FROM alerts WHERE id = $2::uuid),
			CASE a.mode WHEN 'auto' THEN 'queued' ELSE 'awaiting' END
		FROM response_actions a
		WHERE a.tenant_id = $1 AND a.enabled AND a.on_event = $3 AND $4::uuid = ANY(a.rule_ids)`,
		r.tenantID, alertID, event, r.id)
	return err
}

// ActionRunner carries out queued runs.
type ActionRunner struct {
	pool *pgxpool.Pool
	box  *secret.Box
	// HTTP never follows redirects: the request, with its credentials, goes where it was sent.
	HTTP *http.Client
}

// NewActionRunner creates a runner.
func NewActionRunner(pool *pgxpool.Pool, box *secret.Box) *ActionRunner {
	return &ActionRunner{pool: pool, box: box, HTTP: netguard.HTTPClient(actionTimeout, false)}
}

// Run carries out runs until ctx ends.
func (a *ActionRunner) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.Work(ctx); err != nil && ctx.Err() == nil {
				slog.Error("response actions", "error", err)
			}
		}
	}
}

type queuedRun struct {
	id, tenantID, actionID string
	sealed                 []byte
	maxPerHour             int
	msg                    Message
}

// Work expires stale approvals and carries out what is queued.
func (a *ActionRunner) Work(ctx context.Context) error {
	var items []queuedRun
	err := db.AsSystem(ctx, a.pool, func(tx pgx.Tx) error {
		// An approval nobody gave in a day, or for a problem that has since cleared, is no longer wanted.
		if _, err := tx.Exec(ctx, `
			UPDATE action_runs r SET state = 'expired', detail = 'Nobody approved it in time'
			WHERE r.state = 'awaiting' AND (r.requested_at < now() - $1::interval
				OR (r.event = 'firing' AND NOT EXISTS (SELECT 1 FROM alerts x WHERE x.id = r.alert_id AND x.state = 'firing')))`,
			approvalLifetime.String()); err != nil {
			return err
		}
		// A run left running by a server that stopped is not repeated: nobody knows if it got through.
		if _, err := tx.Exec(ctx, `UPDATE action_runs SET state = 'failed', detail = 'The server stopped while it ran; whether it got through isn''t known' WHERE state = 'running' AND ran_at < now() - interval '5 minutes'`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT r.id FROM action_runs r WHERE r.state = 'queued' AND r.`+db.TenantActive+`
				ORDER BY r.requested_at LIMIT 20 FOR UPDATE SKIP LOCKED
			), claimed AS (
				UPDATE action_runs x SET state = 'running', ran_at = now() FROM due WHERE x.id = due.id RETURNING x.*
			)
			SELECT c.id::text, c.tenant_id::text, c.action_id::text, act.config, act.max_per_hour, c.event, COALESCE(al.id::text, ''),
				COALESCE(al.severity, ''), COALESCE(ru.name, ''), COALESCE(al.device_id::text, ''), COALESCE(`+deviceLabel+`, ''), COALESCE(al.message, c.summary),
				COALESCE(al.started_at, c.requested_at), al.fired_at, al.resolved_at, COALESCE(d.host, ''), COALESCE(d.sys_location, ''),
				COALESCE((SELECT jsonb_object_agg(f.name, d.custom->>f.id::text) FROM device_fields f WHERE f.tenant_id = d.tenant_id AND d.custom ? f.id::text), '{}')
			FROM claimed c
			JOIN response_actions act ON act.id = c.action_id
			LEFT JOIN alerts al ON al.id = c.alert_id
			LEFT JOIN alert_rules ru ON ru.id = al.rule_id
			LEFT JOIN devices d ON d.id = al.device_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var q queuedRun
			if err := rows.Scan(&q.id, &q.tenantID, &q.actionID, &q.sealed, &q.maxPerHour, &q.msg.Event, &q.msg.AlertID,
				&q.msg.Severity, &q.msg.Rule, &q.msg.DeviceID, &q.msg.Device, &q.msg.Text, &q.msg.StartedAt, &q.msg.FiredAt, &q.msg.ResolvedAt,
				&q.msg.Host, &q.msg.Location, &q.msg.Fields); err != nil {
				return err
			}
			items = append(items, q)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, q := range items {
		state, detail, code := a.carryOut(ctx, q)
		err := db.InTenant(ctx, a.pool, q.tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE action_runs SET state = $2, detail = $3, status_code = $4 WHERE id = $1`, q.id, state, detail, code)
			return err
		})
		if err != nil {
			slog.Error("record response action", "run", q.id, "error", err)
		}
	}
	return nil
}

func (a *ActionRunner) carryOut(ctx context.Context, q queuedRun) (state, detail string, code *int) {
	var recent int
	err := db.InTenant(ctx, a.pool, q.tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM action_runs WHERE action_id = $1 AND state IN ('done', 'failed') AND ran_at > now() - interval '1 hour'`, q.actionID).Scan(&recent)
	})
	if err != nil {
		return "failed", "Couldn't check how often it has run", nil
	}
	if recent >= q.maxPerHour {
		return "skipped", fmt.Sprintf("It had already run %d times in the last hour, its limit", recent), nil
	}
	cfg, err := openAction(a.box, q.actionID, q.sealed)
	if err != nil {
		return "failed", "Its stored settings can't be read", nil
	}
	return a.request(ctx, cfg, q.msg)
}

// request fills in an action for an alert and sends it, once.
func (a *ActionRunner) request(ctx context.Context, cfg ActionConfig, m Message) (state, detail string, code *int) {
	target, body, err := cfg.render(m)
	if err != nil {
		return "failed", sentenceOf(err), nil
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	var reader io.Reader
	if cfg.Method != http.MethodGet {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, cfg.Method, target, reader)
	if err != nil {
		return "failed", "The URL isn't valid", nil
	}
	req.Header.Set("User-Agent", "NOCOne")
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
		if cfg.Secret != "" {
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			mac.Write(body)
			req.Header.Set("X-NOCOne-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
	}
	for name, value := range cfg.Headers {
		req.Header.Set(name, value)
	}
	res, err := a.HTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // drop the URL, which can hold a secret
		}
		return "failed", "The request failed: " + truncateText(err.Error(), 200), nil
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, maxActionResponse))
	status := res.StatusCode
	text := strings.ToValidUTF8(strings.TrimSpace(string(answer)), "")
	if status/100 != 2 {
		return "failed", fmt.Sprintf("The other system answered with status %d. %s", status, text), &status
	}
	return "done", text, &status
}

func sentenceOf(err error) string {
	text := err.Error()
	if text == "" {
		return "It failed"
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// TestAction sends an action's request once with a sample alert, for the form's test button.
func (a *ActionRunner) TestAction(ctx context.Context, cfg ActionConfig) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	state, detail, code := a.request(ctx, cfg, SampleMessage())
	if state != "done" {
		return "", errors.New(detail)
	}
	return fmt.Sprintf("The other system answered with status %d.", *code), nil
}

// TestAction tries an action's settings once on a sample alert.
func (s *Store) TestAction(ctx context.Context, cfg ActionConfig) (string, error) {
	return NewActionRunner(s.pool, s.box).TestAction(ctx, cfg)
}

// StoredConfig returns an action's full settings, signing secret included, to test it as saved.
func (s *Store) StoredConfig(ctx context.Context, tenantID, id string) (ActionConfig, error) {
	var sealed []byte
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT config FROM response_actions WHERE id = $1`, id).Scan(&sealed)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ActionConfig{}, ErrNotFound
	}
	if err != nil {
		return ActionConfig{}, err
	}
	return openAction(s.box, id, sealed)
}

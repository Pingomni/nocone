package alert

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/netguard"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl/plain"
)

// Tickets and events are found again by this mark, so a retry doesn't open a duplicate, and a
// resolved alert closes the ticket its firing opened.
func correlation(m Message) string { return "nocone-" + m.AlertID }

func basicAuth(cfg ChannelConfig) map[string]string {
	token := base64.StdEncoding.EncodeToString([]byte(cfg.Username + ":" + cfg.Password))
	return map[string]string{"Authorization": "Basic " + token, "Accept": "application/json"}
}

func (s *Sender) requestJSON(ctx context.Context, method, target string, body any, headers map[string]string, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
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
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
	}
	return nil
}

func (s *Sender) sendServiceNow(ctx context.Context, cfg ChannelConfig, m Message) error {
	base := strings.TrimRight(cfg.URL, "/") + "/api/now/table/incident"
	headers := basicAuth(cfg)
	query := url.Values{"sysparm_query": {"correlation_id=" + correlation(m)}, "sysparm_fields": {"sys_id"}, "sysparm_limit": {"1"}}
	var found struct {
		Result []struct {
			SysID string `json:"sys_id"`
		} `json:"result"`
	}
	if err := s.requestJSON(ctx, http.MethodGet, base+"?"+query.Encode(), nil, headers, &found); err != nil {
		return err
	}
	if m.Event == "resolved" {
		if len(found.Result) == 0 {
			return nil // never opened, so nothing to close
		}
		return s.requestJSON(ctx, http.MethodPatch, base+"/"+url.PathEscape(found.Result[0].SysID),
			map[string]string{"state": "6", "close_code": "Resolved by caller", "close_notes": branding.Name() + ": " + m.render(cfg)}, headers, nil)
	}
	if len(found.Result) > 0 {
		return s.requestJSON(ctx, http.MethodPatch, base+"/"+url.PathEscape(found.Result[0].SysID), map[string]string{"work_notes": branding.Name() + ": " + m.render(cfg)}, headers, nil)
	}
	urgency := map[string]string{"critical": "1", "serious": "2"}[m.Severity]
	if urgency == "" {
		urgency = "3"
	}
	return s.requestJSON(ctx, http.MethodPost, base, map[string]string{
		"short_description": truncateText(m.render(cfg), 160), "description": m.render(cfg), "urgency": urgency, "impact": urgency,
		"correlation_id": correlation(m), "correlation_display": branding.Name(),
	}, headers, nil)
}

func (s *Sender) sendJira(ctx context.Context, cfg ChannelConfig, m Message) error {
	base := strings.TrimRight(cfg.URL, "/") + "/rest/api/2"
	headers := basicAuth(cfg)
	query := url.Values{"jql": {fmt.Sprintf(`labels = "%s"`, correlation(m))}, "fields": {"id"}, "maxResults": {"1"}}
	var found struct {
		Issues []struct {
			ID string `json:"id"`
		} `json:"issues"`
	}
	if err := s.requestJSON(ctx, http.MethodGet, base+"/search?"+query.Encode(), nil, headers, &found); err != nil {
		return err
	}
	// Closing needs a workflow's own transition numbers, so a resolved alert only leaves a comment.
	if len(found.Issues) > 0 {
		return s.requestJSON(ctx, http.MethodPost, base+"/issue/"+url.PathEscape(found.Issues[0].ID)+"/comment", map[string]string{"body": branding.Name() + ": " + m.escaped(jiraEscape).render(cfg)}, headers, nil)
	}
	if m.Event == "resolved" {
		return nil
	}
	issueType := cfg.IssueType
	if issueType == "" {
		issueType = "Task"
	}
	return s.requestJSON(ctx, http.MethodPost, base+"/issue", map[string]any{"fields": map[string]any{
		"project": map[string]string{"key": cfg.Project}, "issuetype": map[string]string{"name": issueType},
		"summary": truncateText(m.render(cfg), 240), "description": m.escaped(jiraEscape).render(cfg), "labels": []string{correlation(m)},
	}}, headers, nil)
}

func (s *Sender) sendSplunk(ctx context.Context, cfg ChannelConfig, m Message) error {
	return s.requestJSON(ctx, http.MethodPost, strings.TrimRight(cfg.URL, "/")+"/services/collector/event", map[string]any{
		"time": time.Now().Unix(), "host": m.Device, "source": "nocone", "sourcetype": "nocone:alert", "event": m,
	}, map[string]string{"Authorization": "Splunk " + cfg.Token}, nil)
}

func sendKafka(ctx context.Context, cfg ChannelConfig, m Message) error {
	value, err := json.Marshal(m)
	if err != nil {
		return err
	}
	options := []kgo.Opt{kgo.SeedBrokers(strings.Split(cfg.Brokers, ",")...), kgo.ProducerLinger(0), kgo.RecordDeliveryTimeout(8 * time.Second), kgo.DialTimeout(5 * time.Second)}
	// Brokers are dialled through the guard, so a channel can't reach a service on this server.
	if cfg.UseTLS {
		dialer := netguard.TLSDialer(&tls.Config{MinVersion: tls.VersionTLS12})
		options = append(options, kgo.Dialer(func(ctx context.Context, network, host string) (net.Conn, error) {
			if h, _, err := net.SplitHostPort(host); err == nil {
				d := *dialer
				d.Config = dialer.Config.Clone()
				d.Config.ServerName = h
				return d.DialContext(ctx, network, host)
			}
			return dialer.DialContext(ctx, network, host)
		}))
	} else {
		options = append(options, kgo.Dialer(netguard.Dialer(5*time.Second).DialContext))
	}
	if cfg.Username != "" {
		options = append(options, kgo.SASL(plain.Auth{User: cfg.Username, Pass: cfg.Password}.AsMechanism()))
	}
	client, err := kgo.NewClient(options...)
	if err != nil {
		return fmt.Errorf("set up Kafka: %w", err)
	}
	defer client.Close()
	return client.ProduceSync(ctx, &kgo.Record{Topic: cfg.Topic, Key: []byte(m.AlertID), Value: value}).FirstErr()
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

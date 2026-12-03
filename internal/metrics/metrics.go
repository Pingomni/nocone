// Package metrics writes samples to and queries them from VictoriaMetrics.
package metrics

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Sample is one data point.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
	At     time.Time
}

// Client talks to a VictoriaMetrics server.
type Client struct {
	base string
	http *http.Client
}

// New creates a Client for the given base URL.
func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 15 * time.Second}}
}

// Write sends a batch of samples in Prometheus text format.
func (c *Client) Write(ctx context.Context, samples []Sample) error {
	if len(samples) == 0 {
		return nil
	}
	var b bytes.Buffer
	for _, s := range samples {
		encodeSample(&b, s)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/import/prometheus", &b)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("write metrics: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("write metrics: status %d: %s", res.StatusCode, body)
	}
	return nil
}

func encodeSample(b *bytes.Buffer, s Sample) {
	b.WriteString(s.Name)
	if len(s.Labels) > 0 {
		keys := make([]string, 0, len(s.Labels))
		for k := range s.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(k)
			b.WriteString(`="`)
			b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s.Labels[k]))
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	fmt.Fprintf(b, " %s %d\n", strconv.FormatFloat(s.Value, 'f', -1, 64), s.At.UnixMilli())
}

// Series is one aligned line of a range query. A nil value means no data at that time.
type Series struct {
	Name   string     `json:"name"`
	Values []*float64 `json:"values"`
}

// RangeResult holds series aligned to a shared time axis in Unix seconds.
type RangeResult struct {
	Times  []int64  `json:"times"`
	Series []Series `json:"series"`
}

// FreeDisk says how much disk the metric store has left, and the point at which it stops recording.
// It asks the store itself, because the store can run on a different machine.
func (c *Client) FreeDisk(ctx context.Context) (free, limit int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/metrics", nil)
	if err != nil {
		return 0, 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("metric store: %s", resp.Status)
	}
	found := 0
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		name, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		var into *int64
		switch {
		case strings.HasPrefix(name, "vm_free_disk_space_bytes{"):
			into = &free
		case strings.HasPrefix(name, "vm_free_disk_space_limit_bytes{"):
			into = &limit
		default:
			continue
		}
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return 0, 0, err
		}
		*into = int64(parsed)
		found++
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, err
	}
	if found < 2 {
		return 0, 0, errors.New("metric store doesn't report its disk space")
	}
	return free, limit, nil
}

// NamedQuery pairs a label with a MetricsQL expression.
type NamedQuery struct {
	Name  string
	Query string
}

// QueryRange runs each query over a shared time axis.
func (c *Client) QueryRange(ctx context.Context, queries []NamedQuery, start, end time.Time, step time.Duration) (RangeResult, error) {
	stepSec := int64(step.Seconds())
	if stepSec < 1 {
		stepSec = 1
	}
	first := start.Unix() - start.Unix()%stepSec
	var times []int64
	for t := first; t <= end.Unix(); t += stepSec {
		times = append(times, t)
	}
	result := RangeResult{Times: times}
	for _, q := range queries {
		values, err := c.queryOne(ctx, q.Query, first, end.Unix(), stepSec, len(times))
		if err != nil {
			return RangeResult{}, err
		}
		result.Series = append(result.Series, Series{Name: q.Name, Values: values})
	}
	return trimEmpty(result), nil
}

// trimEmpty drops points with no data at either end, so a chart spans the data it has.
// Gaps in the middle stay, because they show real outages.
func trimEmpty(r RangeResult) RangeResult {
	hasData := func(i int) bool {
		for _, s := range r.Series {
			if s.Values[i] != nil {
				return true
			}
		}
		return false
	}
	first, last := 0, len(r.Times)-1
	for first <= last && !hasData(first) {
		first++
	}
	for last >= first && !hasData(last) {
		last--
	}
	r.Times = r.Times[first : last+1]
	for i := range r.Series {
		r.Series[i].Values = r.Series[i].Values[first : last+1]
	}
	return r
}

func (c *Client) queryOne(ctx context.Context, query string, start, end, step int64, points int) ([]*float64, error) {
	form := url.Values{
		"query": {query},
		"start": {strconv.FormatInt(start, 10)},
		"end":   {strconv.FormatInt(end, 10)},
		"step":  {strconv.FormatInt(step, 10)},
		// Show the newest samples rather than the default 30 seconds behind.
		"latency_offset": {"1s"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/query_range", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query metrics: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("query metrics: status %d: %s", res.StatusCode, truncate(body))
	}
	return decodeMatrix(body, start, step, points)
}

// QueryGrouped runs a range query that returns many series, keyed by one of their labels.
func (c *Client) QueryGrouped(ctx context.Context, query, label string, start, end time.Time, step time.Duration) ([]int64, map[string][]*float64, error) {
	stepSec := max(int64(step.Seconds()), 1)
	first := start.Unix() - start.Unix()%stepSec
	var times []int64
	for t := first; t <= end.Unix(); t += stepSec {
		times = append(times, t)
	}
	form := url.Values{"query": {query}, "start": {strconv.FormatInt(first, 10)}, "end": {strconv.FormatInt(end.Unix(), 10)}, "step": {strconv.FormatInt(stepSec, 10)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/query_range", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("query metrics: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("read metrics: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("query metrics: status %d: %s", res.StatusCode, truncate(body))
	}
	var parsed struct {
		Data struct {
			Result []struct {
				Metric map[string]string    `json:"metric"`
				Values [][2]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, nil, fmt.Errorf("decode metrics: %w", err)
	}
	out := make(map[string][]*float64, len(parsed.Data.Result))
	for _, series := range parsed.Data.Result {
		values := make([]*float64, len(times))
		for _, pair := range series.Values {
			var at float64
			var text string
			if json.Unmarshal(pair[0], &at) != nil || json.Unmarshal(pair[1], &text) != nil {
				continue
			}
			value, err := strconv.ParseFloat(text, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			if index := (int64(at) - first) / stepSec; index >= 0 && index < int64(len(values)) {
				values[index] = &value
			}
		}
		// Two series can carry the same label, as when a query falls back from one metric to an
		// older one with "or". They are one line: the first to say something about a moment is
		// kept, and the other fills what it left empty.
		key := series.Metric[label]
		if earlier, ok := out[key]; ok {
			for i, v := range earlier {
				if v != nil {
					values[i] = v
				}
			}
		}
		out[key] = values
	}
	return times, out, nil
}

// DeleteTenant removes every series belonging to a deleted tenant.
func (c *Client) DeleteTenant(ctx context.Context, tenantID string) error {
	form := url.Values{"match[]": {fmt.Sprintf(`{tenant=%q}`, tenantID)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/admin/tsdb/delete_series", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("delete metrics: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode >= 300 {
		return fmt.Errorf("delete metrics: status %d: %s", res.StatusCode, truncate(body))
	}
	return nil
}

// QueryVector runs an instant query and returns each result's value keyed by one of its labels.
func (c *Client) QueryVector(ctx context.Context, query, label string) (map[string]float64, error) {
	return c.QueryVectorAt(ctx, query, label, time.Time{})
}

// QueryVectorAt is QueryVector as it stood at a moment in the past. A zero time means now.
func (c *Client) QueryVectorAt(ctx context.Context, query, label string, at time.Time) (map[string]float64, error) {
	form := url.Values{"query": {query}, "latency_offset": {"1s"}}
	if !at.IsZero() {
		form.Set("time", strconv.FormatInt(at.Unix(), 10))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/query", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query metrics: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("query metrics: status %d: %s", res.StatusCode, truncate(body))
	}
	return decodeVector(body, label)
}

func decodeVector(body []byte, label string) (map[string]float64, error) {
	var parsed struct {
		Data struct {
			Result []struct {
				Metric map[string]string  `json:"metric"`
				Value  [2]json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode metrics: %w", err)
	}
	out := make(map[string]float64, len(parsed.Data.Result))
	for _, item := range parsed.Data.Result {
		var text string
		if err := json.Unmarshal(item.Value[1], &text); err != nil {
			return nil, fmt.Errorf("decode metric value: %w", err)
		}
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if key := item.Metric[label]; key != "" {
			out[key] = value
		}
	}
	return out, nil
}

func decodeMatrix(body []byte, start, step int64, points int) ([]*float64, error) {
	var parsed struct {
		Data struct {
			Result []struct {
				Values [][2]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode metrics: %w", err)
	}
	out := make([]*float64, points)
	if len(parsed.Data.Result) == 0 {
		return out, nil
	}
	for _, pair := range parsed.Data.Result[0].Values {
		var at float64
		var text string
		if err := json.Unmarshal(pair[0], &at); err != nil {
			return nil, fmt.Errorf("decode metric time: %w", err)
		}
		if err := json.Unmarshal(pair[1], &text); err != nil {
			return nil, fmt.Errorf("decode metric value: %w", err)
		}
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		index := (int64(at) - start) / step
		if index >= 0 && index < int64(points) {
			out[index] = &value
		}
	}
	return out, nil
}

func truncate(b []byte) string {
	if len(b) > 300 {
		b = b[:300]
	}
	return string(b)
}

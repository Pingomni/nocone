// Package sources reads measures from places other than SNMP: a web API answering in JSON, or a
// Prometheus endpoint. Each source belongs to a device, and what it reads becomes that device's
// own measures, with graphs, history and alert rules like any other.
package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Reading is one value a source read.
type Reading struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
	// Text is what was read when it isn't a number, such as "running".
	Text string `json:"text,omitempty"`
	Unit string `json:"unit,omitempty"`
}

// JSONItem is one value read from a JSON answer.
type JSONItem struct {
	Name string `json:"name"`
	// Path is where the value is, as dots and brackets: data.items[0].temperature. A leading "$."
	// is allowed, as JSONPath writes it.
	Path  string  `json:"path"`
	Unit  string  `json:"unit,omitempty"`
	Scale float64 `json:"scale,omitempty"`
}

// PromSpec says which series to keep from a Prometheus endpoint.
type PromSpec struct {
	// Metrics are names to keep, where * stands for anything: node_load*, up.
	Metrics []string `json:"metrics"`
	// Labels must all match: job=node, mode!=idle.
	Labels []string `json:"labels,omitempty"`
}

const (
	maxItems  = 50
	maxSeries = 200
)

var segment = regexp.MustCompile(`^([^\[\]]*)((?:\[\d+\])*)$`)

// lookup follows a path into decoded JSON.
func lookup(doc any, p string) (any, error) {
	p = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(p), "$"), ".")
	if p == "" {
		return doc, nil
	}
	current := doc
	for _, part := range strings.Split(p, ".") {
		m := segment.FindStringSubmatch(part)
		if m == nil {
			return nil, fmt.Errorf("%q can't be read as part of a path", part)
		}
		if m[1] != "" {
			obj, ok := current.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%q isn't inside an object", m[1])
			}
			if current, ok = obj[m[1]]; !ok {
				return nil, fmt.Errorf("there is no %q", m[1])
			}
		}
		for _, index := range regexp.MustCompile(`\d+`).FindAllString(m[2], -1) {
			n, _ := strconv.Atoi(index)
			list, ok := current.([]any)
			if !ok || n >= len(list) {
				return nil, fmt.Errorf("there is no item %d", n)
			}
			current = list[n]
		}
	}
	return current, nil
}

// number reads a value as a number where it is one, including numbers in text and true or false.
func number(v any) (*float64, string) {
	switch x := v.(type) {
	case float64:
		return &x, ""
	case bool:
		f := 0.0
		if x {
			f = 1
		}
		return &f, ""
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f, ""
		}
		return nil, x
	case nil:
		return nil, ""
	}
	raw, _ := json.Marshal(v)
	return nil, string(raw)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ParseJSON reads the configured values out of a JSON answer. A value that can't be found is
// reported, and the rest are still read.
func ParseJSON(body []byte, items []JSONItem) ([]Reading, []string) {
	var doc any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, []string{"The answer isn't JSON."}
	}
	doc = plainNumbers(doc)
	var out []Reading
	var problems []string
	for _, item := range items {
		v, err := lookup(doc, item.Path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s.", item.Name, err.Error()))
			continue
		}
		value, text := number(v)
		if value != nil && item.Scale != 0 {
			scaled := *value * item.Scale
			value = &scaled
		}
		out = append(out, Reading{Key: keyOf(item.Name), Name: item.Name, Value: value, Text: clip(text, 200), Unit: item.Unit})
	}
	return out, problems
}

func plainNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return f
	case map[string]any:
		for k, item := range x {
			x[k] = plainNumbers(item)
		}
	case []any:
		for i, item := range x {
			x[i] = plainNumbers(item)
		}
	}
	return v
}

var keyChars = regexp.MustCompile(`[^a-z0-9_.:{}=,"-]+`)

func keyOf(name string) string {
	return clip(keyChars.ReplaceAllString(strings.ToLower(name), "_"), 160)
}

// labelTest is one "name=value" or "name!=value" filter.
type labelTest struct {
	name, value string
	not         bool
}

func parseLabelTests(list []string) ([]labelTest, error) {
	var out []labelTest
	for _, raw := range list {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		not := strings.Contains(raw, "!=")
		name, value, ok := strings.Cut(strings.Replace(raw, "!=", "=", 1), "=")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%q isn't a label filter such as job=node", raw)
		}
		out = append(out, labelTest{strings.TrimSpace(name), strings.Trim(strings.TrimSpace(value), `"`), not})
	}
	return out, nil
}

// ParseProm reads the series a spec keeps from a Prometheus text answer.
func ParseProm(body []byte, spec PromSpec) ([]Reading, []string) {
	tests, err := parseLabelTests(spec.Labels)
	if err != nil {
		return nil, []string{err.Error()}
	}
	var out []Reading
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	more := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, value, ok := promLine(line)
		if !ok || !anyGlob(spec.Metrics, name) || !labelsPass(labels, tests) {
			continue
		}
		if len(out) >= maxSeries {
			more++
			continue
		}
		full := name
		if len(labels) > 0 {
			keys := make([]string, 0, len(labels))
			for k := range labels {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, len(keys))
			for i, k := range keys {
				parts[i] = fmt.Sprintf(`%s="%s"`, k, labels[k])
			}
			full += "{" + strings.Join(parts, ",") + "}"
		}
		v := value
		out = append(out, Reading{Key: keyOf(full), Name: clip(full, 200), Value: &v})
	}
	var problems []string
	if more > 0 {
		problems = append(problems, fmt.Sprintf("%d more series matched and were left out: narrow the names or labels. At most %d are kept.", more, maxSeries))
	}
	if len(out) == 0 && more == 0 {
		problems = append(problems, "No series matched those names and labels.")
	}
	return out, problems
}

func anyGlob(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(strings.TrimSpace(p), name); ok {
			return true
		}
	}
	return false
}

func labelsPass(labels map[string]string, tests []labelTest) bool {
	for _, t := range tests {
		if (labels[t.name] == t.value) == t.not {
			return false
		}
	}
	return true
}

// promLine reads one sample line: name{labels} value [timestamp].
func promLine(line string) (string, map[string]string, float64, bool) {
	labels := map[string]string{}
	name := line
	rest := ""
	if i := strings.IndexByte(line, '{'); i >= 0 {
		end := strings.LastIndexByte(line, '}')
		if end < i {
			return "", nil, 0, false
		}
		name, rest = line[:i], strings.TrimSpace(line[end+1:])
		if !readLabels(line[i+1:end], labels) {
			return "", nil, 0, false
		}
	} else {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", nil, 0, false
		}
		name, rest = fields[0], strings.Join(fields[1:], " ")
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return "", nil, 0, false
	}
	return strings.TrimSpace(name), labels, v, true
}

func readLabels(s string, into map[string]string) bool {
	for len(strings.TrimSpace(s)) > 0 {
		s = strings.TrimLeft(s, " ,")
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return s == ""
		}
		key := strings.TrimSpace(s[:eq])
		s = strings.TrimSpace(s[eq+1:])
		if !strings.HasPrefix(s, `"`) {
			return false
		}
		var b strings.Builder
		i := 1
		for ; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte(s[i])
				}
				continue
			}
			if s[i] == '"' {
				break
			}
			b.WriteByte(s[i])
		}
		if i >= len(s) {
			return false
		}
		into[key] = b.String()
		s = s[i+1:]
	}
	return true
}

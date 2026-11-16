package alert

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

// Conditions can look back over a period instead of only at the latest reading: the average, the
// lowest or highest, how much it changed, or whether anything arrived at all. They are written as
// a function of a metric and a period, such as avg(value,5m), and read from graph history when a
// rule is checked.

// HistoryReader answers a query against graph history with one number for each value of a label.
type HistoryReader interface {
	QueryVector(ctx context.Context, query, label string) (map[string]float64, error)
}

// History is where conditions over time are read from. Main sets it; without it they never hold.
var History HistoryReader

var functionPattern = regexp.MustCompile(`^(avg|min|max|delta|nodata)\(\s*([a-z_]+)\s*,\s*([0-9]{1,4})\s*([mhd])\s*\)$`)

// function is a condition's metric read over a period.
type function struct {
	name, metric string
	window       time.Duration
}

func parseFunction(text string) (function, bool) {
	m := functionPattern.FindStringSubmatch(strings.ToLower(strings.ReplaceAll(text, " ", "")))
	if m == nil {
		return function{}, false
	}
	n, _ := strconv.Atoi(m[3])
	unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[m[4]]
	return function{name: m[1], metric: m[2], window: time.Duration(n) * unit}, true
}

func (f function) String() string {
	w := f.window
	switch {
	case w%(24*time.Hour) == 0:
		return fmt.Sprintf("%s(%s,%dd)", f.name, f.metric, int(w/(24*time.Hour)))
	case w%time.Hour == 0:
		return fmt.Sprintf("%s(%s,%dh)", f.name, f.metric, int(w/time.Hour))
	}
	return fmt.Sprintf("%s(%s,%dm)", f.name, f.metric, int(w/time.Minute))
}

// historySource says how a metric's past is read: the series, which label names the thing it is
// about, and whether it is a running total read as a rate.
type historySource struct {
	series, label string
	rate          bool
	scale         float64
	// perSpeed turns a rate into a share of the port's speed.
	perSpeed bool
}

var historySources = map[string]historySource{
	"value":           {series: "nocone_entity_value", label: "entity"},
	"latency_ms":      {series: "nocone_device_latency_ms", label: "device"},
	"cpu_percent":     {series: "nocone_device_cpu_percent", label: "device"},
	"up":              {series: "nocone_device_reachable", label: "device"},
	"in_bps":          {series: "nocone_port_in_octets_total", label: "port", rate: true, scale: 8},
	"out_bps":         {series: "nocone_port_out_octets_total", label: "port", rate: true, scale: 8},
	"in_use_percent":  {series: "nocone_port_in_octets_total", label: "port", rate: true, scale: 8, perSpeed: true},
	"out_use_percent": {series: "nocone_port_out_octets_total", label: "port", rate: true, scale: 8, perSpeed: true},
	"in_errors_rate":  {series: "nocone_port_in_errors_total", label: "port", rate: true, scale: 1},
	"out_errors_rate": {series: "nocone_port_out_errors_total", label: "port", rate: true, scale: 1},
}

// HasHistory reports whether a metric can be read over a period.
func HasHistory(metric string) bool {
	_, ok := historySources[metric]
	return ok
}

// checkFunction settles a condition's metric written as a function, or says what is wrong with it.
func checkFunction(text string, metrics []Metric) (string, bool, error) {
	if !strings.Contains(text, "(") {
		return text, false, nil
	}
	f, ok := parseFunction(text)
	if !ok {
		return "", true, auth.FormError(fmt.Sprintf("%q isn't a function this knows. Write it like avg(value,5m): avg, min, max, delta or nodata, a measure, and a period in m, h or d.", text))
	}
	f.metric = plainName(f.metric)
	source, known := historySources[f.metric]
	if !knownMetric(metrics, f.metric) || !known {
		return "", true, auth.FormError(fmt.Sprintf("%s has no history to look back over.", f.metric))
	}
	least := time.Minute
	if source.rate {
		least = 5 * time.Minute
	}
	if f.window < least || f.window > 7*24*time.Hour {
		return "", true, auth.FormError(fmt.Sprintf("Look back between %s and 7 days for %s.", map[bool]string{true: "5 minutes", false: "1 minute"}[source.rate], f.metric))
	}
	if f.name == "delta" && source.rate {
		return "", true, auth.FormError("Change over a period works on readings, not on traffic. Compare traffic with its average instead.")
	}
	return f.String(), true, nil
}

func (f function) query(tenantID string) (string, string) {
	source := historySources[f.metric]
	selector := fmt.Sprintf(`%s{tenant=%q}`, source.series, tenantID)
	window := int(f.window.Seconds())
	if f.name == "nodata" {
		return fmt.Sprintf(`count_over_time(%s[%ds])`, selector, window), source.label
	}
	if source.rate {
		scaled := fmt.Sprintf(`rate(%s[%%s]) * %g`, selector, source.scale)
		switch f.name {
		case "avg":
			return fmt.Sprintf(scaled, fmt.Sprintf("%ds", window)), source.label
		default:
			// The busiest or quietest 5 minutes in the period.
			return fmt.Sprintf(`%s_over_time((%s)[%ds:1m])`, f.name, fmt.Sprintf(scaled, "5m"), window), source.label
		}
	}
	if f.name == "delta" {
		return fmt.Sprintf(`delta(%s[%ds])`, selector, window), source.label
	}
	return fmt.Sprintf(`%s_over_time(%s[%ds])`, f.name, selector, window), source.label
}

// usedFunctions are the functions a rule's conditions read, as metrics or as values compared with.
func usedFunctions(conditions []Condition) []function {
	seen := map[string]bool{}
	var out []function
	for _, c := range conditions {
		for _, text := range []string{c.Metric, strings.TrimPrefix(c.Value, "@")} {
			if f, ok := parseFunction(text); ok && !seen[f.String()] {
				seen[f.String()] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// withHistory reads each function a rule uses and adds its answer to every target's values. A target
// the history knows nothing about gets no value, so a condition on it doesn't hold, except "no data",
// which is exactly that.
func withHistory(ctx context.Context, tenantID string, conditions []Condition, targets []target) {
	functions := usedFunctions(conditions)
	if len(functions) == 0 || len(targets) == 0 {
		return
	}
	for _, f := range functions {
		key := f.String()
		var answers map[string]float64
		if History != nil {
			query, label := f.query(tenantID)
			var err error
			if answers, err = History.QueryVector(ctx, query, label); err != nil {
				slog.Warn("read history for an alert rule", "function", key, "error", err)
				continue
			}
		}
		for i := range targets {
			t := &targets[i]
			v, ok := answers[t.key]
			if f.name == "nodata" {
				// Without history to ask, nothing can be said either way.
				if History != nil {
					t.values[key] = map[bool]string{true: "0", false: "1"}[ok && v > 0]
				}
				continue
			}
			if !ok {
				continue
			}
			if historySources[f.metric].perSpeed {
				speed, err := strconv.ParseFloat(t.values["speed_bps"], 64)
				if err != nil || speed <= 0 {
					continue
				}
				v = v / speed * 100
			}
			t.values[key] = text(v)
		}
	}
}

// Variables let one rule use a different limit on each device. A value written as {$NAME} is the
// device's own field of that name if it has one, or else the default set for the organization.

var variablePattern = regexp.MustCompile(`^\{\$([A-Za-z][A-Za-z0-9_.]{0,39})\}$`)

const variableKey = "var:"

func variableName(value string) (string, bool) {
	m := variablePattern.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1]), true
}

func usesVariables(conditions []Condition) bool {
	for _, c := range conditions {
		if _, ok := variableName(c.Value); ok {
			return true
		}
	}
	return false
}

// withVariables adds each variable a rule uses to every target: the device's field, or the default.
func withVariables(ctx context.Context, tx pgx.Tx, conditions []Condition, targets []target) error {
	if !usesVariables(conditions) || len(targets) == 0 {
		return nil
	}
	defaults := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT lower(name), value FROM alert_variables`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			rows.Close()
			return err
		}
		defaults[name] = value
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A template's value comes between the device's own and the organization's default. With
	// several templates, the first by name gives it.
	fromTemplates := map[string]string{}
	rows, err = tx.Query(ctx, `SELECT DISTINCT ON (t.device_id, lower(v.name)) t.device_id::text, lower(v.name), v.value
		FROM template_variables v JOIN template_devices t ON t.template_id = v.template_id JOIN templates p ON p.id = v.template_id
		ORDER BY t.device_id, lower(v.name), lower(p.name)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var device, name, value string
		if err := rows.Scan(&device, &name, &value); err != nil {
			rows.Close()
			return err
		}
		fromTemplates[device+"\x00"+name] = value
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range targets {
		t := &targets[i]
		for _, c := range conditions {
			name, ok := variableName(c.Value)
			if !ok {
				continue
			}
			if own := strings.TrimSpace(t.fields[name]); own != "" {
				t.values[variableKey+name] = own
			} else if value, ok := fromTemplates[t.deviceID+"\x00"+name]; ok {
				t.values[variableKey+name] = value
			} else if value, ok := defaults[name]; ok {
				t.values[variableKey+name] = value
			}
		}
	}
	return nil
}

// onlyTemplate keeps the targets on a template's devices, for a rule that belongs to a template.
func onlyTemplate(ctx context.Context, tx pgx.Tx, templateID string, targets []target) ([]target, error) {
	if templateID == "" {
		return targets, nil
	}
	rows, err := tx.Query(ctx, `SELECT device_id::text FROM template_devices WHERE template_id = $1`, templateID)
	if err != nil {
		return nil, err
	}
	devices := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		devices[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	kept := targets[:0]
	for _, t := range targets {
		if devices[t.deviceID] {
			kept = append(kept, t)
		}
	}
	return kept, nil
}

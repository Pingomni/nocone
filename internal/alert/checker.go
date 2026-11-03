package alert

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
)

// Condition is one test of a metric, such as "in_use_percent gt 90". A value starting with @ names
// another metric of the same thing, such as "@limit_high".
type Condition struct {
	Metric string `json:"metric"`
	Op     string `json:"op"`
	Value  string `json:"value"`
}

// Association narrows what a checker looks at. Everything in one association must match. A checker
// with none looks at everything of its type, and with several, at what any of them matches.
type Association struct {
	Device []Condition `json:"device"`
	Entity []Condition `json:"entity"`
}

// Metric is something a condition can test.
type Metric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Unit  string `json:"unit,omitempty"`
	Text  bool   `json:"text,omitempty"`
}

// EntityType is a kind of thing a checker can watch.
type EntityType struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Metrics []Metric `json:"metrics"`
}

// Failed says which condition was broken and by what.
type Failed struct {
	Metric string `json:"metric"`
	Op     string `json:"op"`
	Value  string `json:"value"`
	Actual string `json:"actual"`
}

var deviceMetrics = []Metric{
	{Key: "name", Label: "Name", Text: true},
	{Key: "host", Label: "Address", Text: true},
	{Key: "sys_name", Label: "System name", Text: true},
	{Key: "sys_descr", Label: "System description", Text: true},
	{Key: "location", Label: "Location", Text: true},
	{Key: "vendor", Label: "Vendor", Text: true},
	{Key: "type", Label: "Type", Text: true},
	{Key: "profile", Label: "Profile", Text: true},
	{Key: "site", Label: "Remote site", Text: true},
	{Key: "group", Label: "Group", Text: true},
}

var clockMetrics = []Metric{
	{Key: "time", Label: "Time of day, as HHMM in UTC"},
	{Key: "weekday", Label: "Weekday, 1 is Monday"},
}

var deviceChecks = []Metric{
	{Key: "status", Label: "Status", Text: true},
	{Key: "cpu_percent", Label: "Processor use", Unit: "%"},
	{Key: "latency_ms", Label: "Latency", Unit: "ms"},
	{Key: "uptime_s", Label: "Uptime", Unit: "s"},
	{Key: "poll_ms", Label: "Time to poll", Unit: "ms"},
	{Key: "ports_down", Label: "Ports down"},
}

var portMetrics = []Metric{
	{Key: "name", Label: "Name", Text: true},
	{Key: "alias", Label: "Description", Text: true},
	{Key: "oper_status", Label: "Link status", Text: true},
	{Key: "admin_status", Label: "Admin status", Text: true},
	{Key: "in_bps", Label: "Traffic in", Unit: "bps"},
	{Key: "out_bps", Label: "Traffic out", Unit: "bps"},
	{Key: "in_use_percent", Label: "Use in", Unit: "%"},
	{Key: "out_use_percent", Label: "Use out", Unit: "%"},
	{Key: "in_pps", Label: "Packets in", Unit: "pps"},
	{Key: "out_pps", Label: "Packets out", Unit: "pps"},
	{Key: "in_errors_rate", Label: "Errors in", Unit: "/s"},
	{Key: "out_errors_rate", Label: "Errors out", Unit: "/s"},
	{Key: "in_discards_rate", Label: "Discards in", Unit: "/s"},
	{Key: "out_discards_rate", Label: "Discards out", Unit: "/s"},
	{Key: "speed_bps", Label: "Speed", Unit: "bps"},
	{Key: "mtu", Label: "MTU"},
	{Key: "duplex", Label: "Duplex", Text: true},
	{Key: "vlan", Label: "Native VLAN"},
	{Key: "trunk", Label: "Trunk", Text: true},
	{Key: "if_type", Label: "Interface type number"},
}

var entityMetrics = []Metric{
	{Key: "name", Label: "Name", Text: true},
	{Key: "value", Label: "Value"},
	{Key: "state", Label: "State", Text: true},
	{Key: "state_text", Label: "State as reported", Text: true},
	{Key: "unit", Label: "Unit", Text: true},
	{Key: "limit_low", Label: "Low limit you set"},
	{Key: "limit_high", Label: "High limit you set"},
}

var entityTypeLabels = map[string]string{
	"sensor": "Sensors", "status": "Status items", "processor": "Processors", "memory": "Memory", "storage": "Storage",
	"power": "Power", "bgp_peer": "BGP peers", "ospf_neighbour": "OSPF neighbours", "eigrp_peer": "EIGRP peers", "sla": "SLA probes",
	"bfd": "BFD sessions", "vpn_tunnel": "VPN tunnels", "pseudowire": "Pseudowires", "wireless_ap": "Access points", "service": "Services",
	"process": "Processes", "printer_supply": "Printer supplies",
}

// Catalog lists what checkers can watch and test.
func Catalog() []EntityType {
	out := []EntityType{
		{Key: "device", Label: "Devices", Metrics: append(append([]Metric{}, deviceChecks...), append(deviceMetrics, clockMetrics...)...)},
		{Key: "port", Label: "Ports", Metrics: append(append([]Metric{}, portMetrics...), clockMetrics...)},
	}
	keys := make([]string, 0, len(entityTypeLabels))
	for key := range entityTypeLabels {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return entityTypeLabels[keys[i]] < entityTypeLabels[keys[j]] })
	for _, key := range keys {
		out = append(out, EntityType{Key: key, Label: entityTypeLabels[key], Metrics: append(append([]Metric{}, entityMetrics...), clockMetrics...)})
	}
	return out
}

// DeviceMatchFields are what an association can match a device on.
func DeviceMatchFields() []Metric { return deviceMetrics }

var attrKey = regexp.MustCompile(`^attr\.[A-Za-z0-9_]{1,40}$`)

func knownMetric(metrics []Metric, key string) bool {
	for _, m := range metrics {
		if m.Key == key {
			return true
		}
	}
	return false
}

func metricsFor(entityType string) []Metric {
	for _, t := range Catalog() {
		if t.Key == entityType {
			return t.Metrics
		}
	}
	return nil
}

func validateCondition(c Condition, metrics []Metric, allowAttrs bool) error {
	if !knownMetric(metrics, c.Metric) && !(allowAttrs && attrKey.MatchString(c.Metric)) {
		return auth.FormError(fmt.Sprintf("Choose what to test: %q isn't known.", c.Metric))
	}
	if len(c.Value) > 200 {
		return auth.FormError("A value can be up to 200 characters.")
	}
	reference := strings.HasPrefix(c.Value, "@")
	if reference && !knownMetric(metrics, c.Value[1:]) && !(allowAttrs && attrKey.MatchString(c.Value[1:])) {
		return auth.FormError(fmt.Sprintf("%s isn't something this can compare with.", c.Value))
	}
	switch c.Op {
	case "null", "notnull":
	case "eq", "ne", "match", "notmatch":
		if c.Value == "" {
			return auth.FormError("Enter a value to compare with.")
		}
	case "gt", "ge", "lt", "le":
		if _, err := strconv.ParseFloat(c.Value, 64); err != nil && !reference {
			return auth.FormError(fmt.Sprintf("%s needs a number to compare with.", c.Metric))
		}
	case "regex", "notregex":
		if _, err := regexp.Compile(c.Value); err != nil || c.Value == "" {
			return auth.FormError("That regular expression isn't valid.")
		}
	default:
		return auth.FormError("Choose how to compare.")
	}
	return nil
}

var channelID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// validateChecker applies the rules for a custom checker.
func (r *Rule) validateChecker() error {
	metrics := metricsFor(r.EntityType)
	if metrics == nil {
		return auth.FormError("Choose what to watch.")
	}
	allowAttrs := r.EntityType != "device" && r.EntityType != "port"
	if len(r.Conditions) == 0 || len(r.Conditions) > 20 {
		return auth.FormError("Add between 1 and 20 conditions.")
	}
	for _, c := range r.Conditions {
		if err := validateCondition(c, metrics, allowAttrs); err != nil {
			return err
		}
	}
	if len(r.Associations) > 20 {
		return auth.FormError("Add up to 20 associations.")
	}
	for _, a := range r.Associations {
		if len(a.Device)+len(a.Entity) == 0 || len(a.Device) > 20 || len(a.Entity) > 20 {
			return auth.FormError("Each association needs between 1 and 20 tests.")
		}
		for _, c := range a.Device {
			if err := validateCondition(c, deviceMetrics, false); err != nil {
				return err
			}
		}
		for _, c := range a.Entity {
			if err := validateCondition(c, metrics, allowAttrs); err != nil {
				return err
			}
		}
	}
	if len(r.Message) > 500 {
		return auth.FormError("The message can be up to 500 characters.")
	}
	if len(r.ChannelIDs) > 50 {
		return auth.FormError("Choose up to 50 channels.")
	}
	for _, id := range r.ChannelIDs {
		if !channelID.MatchString(id) {
			return auth.FormError("Choose a channel from the list.")
		}
	}
	return nil
}

// compiled remembers regular expressions for one evaluation.
type compiled map[string]*regexp.Regexp

func (m compiled) of(pattern string) *regexp.Regexp {
	if re, ok := m[pattern]; ok {
		return re
	}
	re, err := regexp.Compile(pattern) // linear time, so a pattern can't hang the evaluator
	if err != nil {
		re = nil
	}
	m[pattern] = re
	return re
}

// test says whether a condition holds. A metric that's missing never holds, except for "null", so
// a port without a speed or a reading without a limit can't raise anything.
func (c Condition) test(values map[string]string, res compiled) (bool, string) {
	actual, present := values[c.Metric]
	present = present && actual != ""
	switch c.Op {
	case "null":
		return !present, actual
	case "notnull":
		return present, actual
	}
	if !present {
		return false, ""
	}
	want := c.Value
	if strings.HasPrefix(want, "@") {
		var ok bool
		if want, ok = values[want[1:]]; !ok || want == "" {
			return false, actual
		}
	}
	a, aErr := strconv.ParseFloat(actual, 64)
	b, bErr := strconv.ParseFloat(want, 64)
	numeric := aErr == nil && bErr == nil
	switch c.Op {
	case "gt":
		return numeric && a > b, actual
	case "ge":
		return numeric && a >= b, actual
	case "lt":
		return numeric && a < b, actual
	case "le":
		return numeric && a <= b, actual
	case "eq":
		if numeric {
			return a == b, actual
		}
		return strings.EqualFold(actual, want), actual
	case "ne":
		if numeric {
			return a != b, actual
		}
		return !strings.EqualFold(actual, want), actual
	case "match", "notmatch":
		matched, err := path.Match(strings.ToLower(want), strings.ToLower(actual))
		return err == nil && matched == (c.Op == "match"), actual
	case "regex", "notregex":
		re := res.of(want)
		return re != nil && re.MatchString(actual) == (c.Op == "regex"), actual
	}
	return false, actual
}

// target is one thing a checker looks at.
type target struct {
	key, deviceID, device, entity string
	deviceValues, values          map[string]string
	groups                        []string
}

func allHold(conditions []Condition, values map[string]string, res compiled) bool {
	for _, c := range conditions {
		if ok, _ := c.test(values, res); !ok {
			return false
		}
	}
	return true
}

// testGroups tests a device's groups: one match is enough for "is in", and none may match for "isn't in".
func testGroups(c Condition, groups []string, res compiled) bool {
	switch c.Op {
	case "null":
		return len(groups) == 0
	case "notnull":
		return len(groups) > 0
	case "ne", "notmatch", "notregex":
		for _, group := range groups {
			if ok, _ := c.test(map[string]string{"group": group}, res); !ok {
				return false
			}
		}
		return true
	}
	for _, group := range groups {
		if ok, _ := c.test(map[string]string{"group": group}, res); ok {
			return true
		}
	}
	return false
}

func deviceMatches(conditions []Condition, t target, res compiled) bool {
	for _, c := range conditions {
		var ok bool
		if c.Metric == "group" {
			ok = testGroups(c, t.groups, res)
		} else {
			ok, _ = c.test(t.deviceValues, res)
		}
		if !ok {
			return false
		}
	}
	return true
}

func associated(associations []Association, t target, res compiled) bool {
	if len(associations) == 0 {
		return true
	}
	for _, a := range associations {
		if deviceMatches(a.Device, t, res) && allHold(a.Entity, t.values, res) {
			return true
		}
	}
	return false
}

// failures says what's broken. With match all, every condition has to fail for it to count.
func failures(conditions []Condition, matchAll bool, values map[string]string, res compiled) []Failed {
	var failed []Failed
	for _, c := range conditions {
		holds, actual := c.test(values, res)
		if holds {
			failed = append(failed, Failed{Metric: c.Metric, Op: c.Op, Value: c.Value, Actual: actual})
		} else if matchAll {
			return nil
		}
	}
	return failed
}

var opWords = map[string]string{"gt": ">", "ge": "≥", "lt": "<", "le": "≤", "eq": "is", "ne": "isn't", "match": "matches", "notmatch": "doesn't match", "regex": "matches", "notregex": "doesn't match", "null": "is empty", "notnull": "isn't empty"}

func failedText(failed []Failed, values map[string]string) string {
	parts := make([]string, 0, len(failed))
	for _, f := range failed {
		want := f.Value
		if strings.HasPrefix(want, "@") {
			want = values[want[1:]]
		}
		switch f.Op {
		case "null", "notnull":
			parts = append(parts, f.Metric+" "+opWords[f.Op])
		default:
			parts = append(parts, fmt.Sprintf("%s is %s (%s %s)", f.Metric, f.Actual, opWords[f.Op], want))
		}
	}
	return strings.Join(parts, ", ")
}

// renderMessage fills in a checker's message. {device}, {entity} and {failed} are always known,
// and {any_metric} is that metric's value.
func renderMessage(template string, t target, failed []Failed) string {
	text := failedText(failed, t.values)
	subject := t.device
	if t.entity != "" {
		subject += " " + t.entity
	}
	if template == "" {
		return subject + ": " + text
	}
	pairs := []string{"{device}", t.device, "{entity}", t.entity, "{failed}", text}
	for key, value := range t.values {
		pairs = append(pairs, "{"+key+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(template)
}

const deviceBase = `d.id::text, ` + deviceLabel + `, d.host, d.sys_name, d.sys_descr, d.sys_location, d.vendor, d.device_type, d.profile_id, d.collector_site,
	(SELECT COALESCE(array_agg(g.name), '{}') FROM device_group_members m JOIN device_groups g ON g.id = m.group_id WHERE m.device_id = d.id)`

// usable leaves out what shouldn't raise anything: maintenance, and devices that are down because
// something they depend on failed.
const usable = `(d.maintenance_until IS NULL OR d.maintenance_until <= $1) AND NOT ` + behindFailure

// text keeps three decimal places, which is finer than any of these readings mean.
func text(v float64) string { return strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64) }

func clock(values map[string]string, now time.Time) {
	utc := now.UTC()
	values["time"] = utc.Format("1504")
	weekday := int(utc.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	values["weekday"] = strconv.Itoa(weekday)
}

// loadTargets reads everything of a type, ready to test. Data from a device that isn't up is stale,
// so only a check of the device itself looks at those.
func loadTargets(ctx context.Context, tx pgx.Tx, entityType string, now time.Time) ([]target, error) {
	var query string
	switch entityType {
	case "device":
		query = `SELECT ` + deviceBase + `, d.status, d.cpu_percent, d.latency_ms, d.uptime_s, d.last_poll_ms,
			(SELECT count(*) FROM ports p WHERE p.device_id = d.id AND p.admin_up AND NOT p.oper_up)
			FROM devices d WHERE ` + usable
	case "port":
		query = `SELECT ` + deviceBase + `, p.id::text, p.name, p.alias, p.oper_up, p.admin_up, p.in_bps, p.out_bps, p.in_pps, p.out_pps,
			p.in_errors_rate, p.out_errors_rate, p.in_discards_rate, p.out_discards_rate, p.speed_bps, p.mtu, p.duplex, p.pvid, p.trunk, COALESCE(p.if_type, 0)
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND NOT p.ignored AND ` + usable
	default:
		query = `SELECT ` + deviceBase + `, e.id::text, e.name, e.value, e.state, e.state_text, e.unit, e.limit_low, e.limit_high, e.attrs
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE d.status = 'up' AND NOT e.ignored AND e.kind = $2 AND ` + usable
	}
	args := []any{now}
	if entityType != "device" && entityType != "port" {
		args = append(args, entityType)
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []target
	for rows.Next() {
		var t target
		var host, sysName, sysDescr, location, vendor, deviceType, profile, site string
		base := []any{&t.deviceID, &t.device, &host, &sysName, &sysDescr, &location, &vendor, &deviceType, &profile, &site, &t.groups}
		t.values = map[string]string{}
		switch entityType {
		case "device":
			var status string
			var cpu *float64
			var latency *float64
			var uptime, pollMs, down int64
			if err := rows.Scan(append(base, &status, &cpu, &latency, &uptime, &pollMs, &down)...); err != nil {
				return nil, err
			}
			t.key = t.deviceID
			t.values["status"] = status
			if cpu != nil {
				t.values["cpu_percent"] = text(*cpu)
			}
			if latency != nil {
				t.values["latency_ms"] = text(*latency)
			}
			t.values["uptime_s"] = strconv.FormatInt(uptime, 10)
			t.values["poll_ms"] = strconv.FormatInt(pollMs, 10)
			t.values["ports_down"] = strconv.FormatInt(down, 10)
		case "port":
			var id, name, alias, duplex string
			var oper, admin, trunk bool
			var inBps, outBps, inPps, outPps, inErr, outErr, inDisc, outDisc float64
			var speed int64
			var mtu, pvid, ifType int
			if err := rows.Scan(append(base, &id, &name, &alias, &oper, &admin, &inBps, &outBps, &inPps, &outPps, &inErr, &outErr, &inDisc, &outDisc, &speed, &mtu, &duplex, &pvid, &trunk, &ifType)...); err != nil {
				return nil, err
			}
			t.key, t.entity = id, "port "+name
			updown := map[bool]string{true: "up", false: "down"}
			t.values = map[string]string{"name": name, "alias": alias, "oper_status": updown[oper], "admin_status": updown[admin],
				"in_bps": text(inBps), "out_bps": text(outBps), "in_pps": text(inPps), "out_pps": text(outPps),
				"in_errors_rate": text(inErr), "out_errors_rate": text(outErr), "in_discards_rate": text(inDisc), "out_discards_rate": text(outDisc),
				"duplex": duplex, "trunk": map[bool]string{true: "yes", false: "no"}[trunk], "if_type": strconv.Itoa(ifType)}
			if speed > 0 {
				t.values["speed_bps"] = strconv.FormatInt(speed, 10)
				t.values["in_use_percent"] = text(inBps / float64(speed) * 100)
				t.values["out_use_percent"] = text(outBps / float64(speed) * 100)
			}
			if mtu > 0 {
				t.values["mtu"] = strconv.Itoa(mtu)
			}
			if pvid > 0 {
				t.values["vlan"] = strconv.Itoa(pvid)
			}
		default:
			var id, name, state, stateText, unit string
			var value, low, high *float64
			var attrs map[string]string
			if err := rows.Scan(append(base, &id, &name, &value, &state, &stateText, &unit, &low, &high, &attrs)...); err != nil {
				return nil, err
			}
			t.key, t.entity = id, name
			t.values = map[string]string{"name": name, "state": state, "state_text": stateText, "unit": unit}
			if value != nil {
				t.values["value"] = text(*value)
			}
			if low != nil {
				t.values["limit_low"] = text(*low)
			}
			if high != nil {
				t.values["limit_high"] = text(*high)
			}
			for key, v := range attrs {
				t.values["attr."+key] = v
			}
		}
		clock(t.values, now)
		t.deviceValues = map[string]string{"name": t.device, "host": host, "sys_name": sysName, "sys_descr": sysDescr, "location": location, "vendor": vendor, "type": deviceType, "profile": profile, "site": site}
		if entityType == "device" {
			for key, v := range t.deviceValues {
				t.values[key] = v
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func checkerViolations(ctx context.Context, tx pgx.Tx, r rule, now time.Time) ([]violation, error) {
	targets, err := loadTargets(ctx, tx, r.entityType, now)
	if err != nil {
		return nil, err
	}
	res := compiled{}
	var out []violation
	for _, t := range targets {
		if !associated(r.associations, t, res) {
			continue
		}
		if failed := failures(r.conditions, r.matchAll, t.values, res); len(failed) > 0 {
			out = append(out, violation{key: t.key, deviceID: t.deviceID, message: renderMessage(r.message, t, failed), failed: failed})
		}
	}
	return out, nil
}

// Entry is one thing a checker looks at, and how it stands now.
type Entry struct {
	Key      string            `json:"key"`
	DeviceID string            `json:"device_id"`
	Device   string            `json:"device"`
	Entity   string            `json:"entity"`
	Status   string            `json:"status"` // ok, failing, pending, firing or ignored
	AlertID  string            `json:"alert_id,omitempty"`
	Since    *time.Time        `json:"since,omitempty"`
	Values   map[string]string `json:"values"`
	Failed   []Failed          `json:"failed,omitempty"`
}

// Tested is the answer to trying a checker out.
type Tested struct {
	Matched int     `json:"matched"`
	Failing int     `json:"failing"`
	Entries []Entry `json:"entries"`
}

const maxEntries = 1000

// checkerEntries tests everything a checker covers, showing problems first.
func checkerEntries(ctx context.Context, tx pgx.Tx, r Rule, open map[string]Entry, now time.Time) (Tested, error) {
	targets, err := loadTargets(ctx, tx, r.EntityType, now)
	if err != nil {
		return Tested{}, err
	}
	used := map[string]bool{}
	for _, c := range r.Conditions {
		used[c.Metric] = true
		if strings.HasPrefix(c.Value, "@") {
			used[c.Value[1:]] = true
		}
	}
	res := compiled{}
	result := Tested{Entries: []Entry{}}
	for _, t := range targets {
		if !associated(r.Associations, t, res) {
			continue
		}
		result.Matched++
		entry := Entry{Key: t.key, DeviceID: t.deviceID, Device: t.device, Entity: t.entity, Status: "ok", Values: map[string]string{}}
		for key := range used {
			entry.Values[key] = t.values[key]
		}
		entry.Failed = failures(r.Conditions, r.MatchAll, t.values, res)
		if len(entry.Failed) > 0 {
			result.Failing++
			entry.Status = "failing"
		}
		if known, ok := open[t.key]; ok {
			entry.Status, entry.AlertID, entry.Since = known.Status, known.AlertID, known.Since
		}
		result.Entries = append(result.Entries, entry)
	}
	rank := map[string]int{"firing": 0, "pending": 1, "ignored": 2, "failing": 3, "ok": 4}
	sort.SliceStable(result.Entries, func(i, j int) bool {
		a, b := result.Entries[i], result.Entries[j]
		if rank[a.Status] != rank[b.Status] {
			return rank[a.Status] < rank[b.Status]
		}
		if a.Device != b.Device {
			return a.Device < b.Device
		}
		return naturalLess(a.Entity, b.Entity)
	})
	if len(result.Entries) > maxEntries {
		result.Entries = result.Entries[:maxEntries]
	}
	return result, nil
}

// naturalLess sorts numbers within names by value, so that ether2 comes before ether10.
func naturalLess(a, b string) bool {
	for a != "" && b != "" {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			i, j := 0, 0
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
			a, b = a[i:], b[j:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

// TestChecker tries a checker without saving it or raising anything.
func (s *Store) TestChecker(ctx context.Context, tenantID string, r Rule) (Tested, error) {
	var out Tested
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) (err error) {
		out, err = checkerEntries(ctx, tx, r, nil, time.Now())
		return err
	})
	return out, err
}

// Entries shows how everything a saved checker covers stands now.
func (s *Store) Entries(ctx context.Context, tenantID, id string) (Rule, Tested, error) {
	var out Tested
	var r Rule
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM alert_rules r WHERE r.id = $1`, id)
		if err != nil {
			return err
		}
		found, err := scanRules(rows)
		if err != nil {
			return err
		}
		if len(found) == 0 || found[0].Kind != "checker" {
			return ErrNotFound
		}
		r = found[0]
		alerts, err := tx.Query(ctx, `SELECT id::text, entity_key, state, COALESCE(fired_at, started_at), ignored_until_ok OR COALESCE(ignored_until > now(), false)
			FROM alerts WHERE rule_id = $1 AND state <> 'resolved'`, id)
		if err != nil {
			return err
		}
		open := map[string]Entry{}
		for alerts.Next() {
			var e Entry
			var key string
			var since time.Time
			var ignored bool
			if err := alerts.Scan(&e.AlertID, &key, &e.Status, &since, &ignored); err != nil {
				alerts.Close()
				return err
			}
			if ignored {
				e.Status = "ignored"
			}
			e.Since = &since
			open[key] = e
		}
		alerts.Close()
		if err := alerts.Err(); err != nil {
			return err
		}
		out, err = checkerEntries(ctx, tx, r, open, time.Now())
		return err
	})
	return r, out, err
}

// IgnoreAlert stops notifications about an alert for a while, or until the problem clears. It
// stays visible. Passing neither turns notifications back on.
func (s *Store) IgnoreAlert(ctx context.Context, user auth.User, ip, id string, until *time.Time, untilOK bool) error {
	return db.InTenant(ctx, s.pool, user.TenantID, func(tx pgx.Tx) error {
		var message string
		err := tx.QueryRow(ctx, `UPDATE alerts SET ignored_until = $2, ignored_until_ok = $3 WHERE id = $1 AND state <> 'resolved' RETURNING message`, id, until, untilOK).Scan(&message)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(ctx, tx, user.TenantID, user.ID, user.Username, "alert.ignore", message, ip, map[string]any{"until": until, "until_ok": untilOK})
	})
}

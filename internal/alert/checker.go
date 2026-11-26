package alert

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
)

// Condition is one test of a metric, such as "in_use_percent gt 90". A value starting with @ names
// another metric of the same thing, such as "@limit_high".
type Condition struct {
	Metric string `json:"metric"`
	Op     string `json:"op"`
	Value  string `json:"value"`
}

// Ruleset narrows what a checker looks at. It's either a group of AND or OR rules, which can hold
// groups of their own, or one test of a device or of the item itself. An empty group matches everything.
type Ruleset struct {
	Condition string    `json:"condition,omitempty"`
	Rules     []Ruleset `json:"rules,omitempty"`
	Scope     string    `json:"scope,omitempty"` // device or entity
	Metric    string    `json:"metric,omitempty"`
	Op        string    `json:"op,omitempty"`
	Value     string    `json:"value,omitempty"`
}

func (r Ruleset) isGroup() bool { return r.Condition != "" || r.Metric == "" }

// Metric is something a condition can test.
type Metric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Unit  string `json:"unit,omitempty"`
	Text  bool   `json:"text,omitempty"`
	// Also is another name this commonly goes by, which works too.
	Also string `json:"also,omitempty"`
	// History is true for a measure that can be read over a period: its average, lowest, highest,
	// change, or whether anything arrived.
	History bool `json:"history,omitempty"`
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
	{Key: "host", Label: "Address", Text: true, Also: "hostname"},
	{Key: "sys_name", Label: "System name", Text: true, Also: "sysName"},
	{Key: "sys_descr", Label: "System description", Text: true, Also: "sysDescr"},
	{Key: "sys_contact", Label: "Contact", Text: true, Also: "sysContact"},
	{Key: "location", Label: "Location", Text: true},
	{Key: "vendor", Label: "Vendor", Text: true},
	{Key: "type", Label: "Type", Text: true},
	{Key: "profile", Label: "Profile", Text: true, Also: "os"},
	{Key: "site", Label: "Remote site", Text: true},
	{Key: "group", Label: "Group", Text: true},
}

var clockMetrics = []Metric{
	{Key: "time", Label: "Time of day, as HHMM in UTC, like 1630"},
	{Key: "weekday", Label: "Weekday, from Monday as 1 to Sunday as 7"},
}

var deviceChecks = []Metric{
	{Key: "status", Label: "Status: up, down or snmp_down", Text: true},
	{Key: "up", Label: "Up, as 1, or down, as 0", Also: "device_status"},
	{Key: "rebooted", Label: "Restarted in the last 10 minutes, as 1 or 0", Also: "device_rebooted"},
	{Key: "cpu_percent", Label: "Processor use", Unit: "%"},
	{Key: "latency_ms", Label: "Latency", Unit: "ms", Also: "device_ping"},
	{Key: "uptime_s", Label: "Uptime", Unit: "s", Also: "device_uptime"},
	{Key: "poll_s", Label: "Time to poll", Unit: "s", Also: "device_duration_poll"},
	{Key: "ports_down", Label: "Ports down"},
}

var portMetrics = []Metric{
	{Key: "in_bps", Label: "Traffic in", Unit: "bits/s", Also: "ifInBits_rate"},
	{Key: "out_bps", Label: "Traffic out", Unit: "bits/s", Also: "ifOutBits_rate"},
	{Key: "in_octets_rate", Label: "Traffic in", Unit: "bytes/s", Also: "ifInOctets_rate"},
	{Key: "out_octets_rate", Label: "Traffic out", Unit: "bytes/s", Also: "ifOutOctets_rate"},
	{Key: "octets_rate", Label: "Traffic in and out", Unit: "bytes/s", Also: "ifOctets_rate"},
	{Key: "in_use_percent", Label: "Use in", Unit: "%", Also: "ifInOctets_perc"},
	{Key: "out_use_percent", Label: "Use out", Unit: "%", Also: "ifOutOctets_perc"},
	{Key: "in_ucast_rate", Label: "Unicast packets in", Unit: "pkt/s", Also: "ifInUcastPkts_rate"},
	{Key: "out_ucast_rate", Label: "Unicast packets out", Unit: "pkt/s", Also: "ifOutUcastPkts_rate"},
	{Key: "ucast_rate", Label: "Unicast packets", Unit: "pkt/s", Also: "ifUcastPkts_rate"},
	{Key: "in_nucast_rate", Label: "Non-unicast packets in", Unit: "pkt/s", Also: "ifInNUcastPkts_rate"},
	{Key: "out_nucast_rate", Label: "Non-unicast packets out", Unit: "pkt/s", Also: "ifOutNUcastPkts_rate"},
	{Key: "nucast_rate", Label: "Non-unicast packets", Unit: "pkt/s", Also: "ifNUcastPkts_rate"},
	{Key: "in_bcast_rate", Label: "Broadcast packets in", Unit: "pkt/s", Also: "ifInBroadcastPkts_rate"},
	{Key: "out_bcast_rate", Label: "Broadcast packets out", Unit: "pkt/s", Also: "ifOutBroadcastPkts_rate"},
	{Key: "bcast_rate", Label: "Broadcast packets", Unit: "pkt/s", Also: "ifBroadcastPkts_rate"},
	{Key: "in_mcast_rate", Label: "Multicast packets in", Unit: "pkt/s", Also: "ifInMulticastPkts_rate"},
	{Key: "out_mcast_rate", Label: "Multicast packets out", Unit: "pkt/s", Also: "ifOutMulticastPkts_rate"},
	{Key: "mcast_rate", Label: "Multicast packets", Unit: "pkt/s", Also: "ifMulticastPkts_rate"},
	{Key: "in_pps", Label: "All packets in", Unit: "pkt/s"},
	{Key: "out_pps", Label: "All packets out", Unit: "pkt/s"},
	{Key: "in_errors_rate", Label: "Errors in", Unit: "/s", Also: "ifInErrors_rate"},
	{Key: "out_errors_rate", Label: "Errors out", Unit: "/s", Also: "ifOutErrors_rate"},
	{Key: "errors_rate", Label: "Errors", Unit: "/s", Also: "ifErrors_rate"},
	{Key: "in_discards_rate", Label: "Discards in", Unit: "/s", Also: "ifInDiscards_rate"},
	{Key: "out_discards_rate", Label: "Discards out", Unit: "/s", Also: "ifOutDiscards_rate"},
	{Key: "discards_rate", Label: "Discards", Unit: "/s", Also: "ifDiscards_rate"},
	{Key: "in_packet_size", Label: "Packet size in", Unit: "bytes", Also: "rx_ave_pktsize"},
	{Key: "out_packet_size", Label: "Packet size out", Unit: "bytes", Also: "tx_ave_pktsize"},
	{Key: "oper_status", Label: "Link status: up or down", Text: true, Also: "ifOperStatus"},
	{Key: "admin_status", Label: "Admin status: up or down", Text: true, Also: "ifAdminStatus"},
	{Key: "mtu", Label: "MTU", Also: "ifMtu"},
	{Key: "speed_bps", Label: "Speed", Unit: "bits/s", Also: "ifSpeed"},
	{Key: "last_change_s", Label: "Seconds since the link last changed", Also: "ifLastChange"},
	{Key: "duplex", Label: "Duplex: full or half", Text: true, Also: "ifDuplex"},
	{Key: "vlan", Label: "Native VLAN", Also: "ifVlan"},
	{Key: "trunk", Label: "Trunk: yes or no", Text: true},
	{Key: "physical", Label: "Physical port: yes or no", Text: true},
	{Key: "name", Label: "Name", Text: true, Also: "ifName"},
	{Key: "descr", Label: "Interface description", Text: true, Also: "ifDescr"},
	{Key: "alias", Label: "Description", Text: true, Also: "ifAlias"},
	{Key: "if_type", Label: "Interface type number"},
}

var entityMetrics = []Metric{
	{Key: "value", Label: "Value"},
	{Key: "event", Label: "How it stands: ok, warning, alert or ignore", Text: true},
	{Key: "state", Label: "State reported by the device: ok, warning or critical", Text: true},
	{Key: "state_text", Label: "State as reported", Text: true},
	{Key: "name", Label: "Name", Text: true},
	{Key: "unit", Label: "Unit", Text: true},
}

var sensorMetrics = []Metric{
	{Key: "value", Label: "Reading", Also: "sensor_value"},
	{Key: "event", Label: "How it stands: ok, warning, alert or ignore", Text: true, Also: "sensor_event"},
	{Key: "class", Label: "Class: temperature, voltage, current, power, frequency, humidity, fanspeed, dbm, percent or other", Text: true, Also: "sensor_class"},
	{Key: "limit_high", Label: "High limit", Also: "sensor_limit"},
	{Key: "limit_low", Label: "Low limit", Also: "sensor_limit_low"},
	{Key: "warn_high", Label: "High warning level", Also: "sensor_warn"},
	{Key: "warn_low", Label: "Low warning level", Also: "sensor_warn_low"},
	{Key: "name", Label: "Name", Text: true, Also: "sensor_descr"},
	{Key: "unit", Label: "Unit", Text: true},
	{Key: "state", Label: "State reported by the device: ok, warning or critical", Text: true},
	{Key: "state_text", Label: "State as reported", Text: true},
}

// otherNames are the rest of the names these commonly go by, so rules written for other tools can be pasted in.
var otherNames = map[string]string{
	"processor_usage": "value", "processor_descr": "name", "mempool_perc": "value", "mempool_descr": "name",
	"storage_perc": "value", "storage_descr": "name", "status_event": "event", "status_name": "state_text", "status_descr": "name",
	"bgpPeerState": "state_text", "bgpPeerAdminStatus": "attr.admin", "bgpPeerRemoteAs": "attr.remote_as", "bgpPeerRemoteAddr": "attr.peer",
	"bgpPeerLocalAddr": "attr.local_address", "bgpPeerFsmEstablishedTime": "attr.established_seconds",
}

var entityTypeLabels = map[string]string{
	"sensor": "Sensor", "status": "Status", "processor": "Processor", "memory": "Memory", "storage": "Storage",
	"power": "Power", "bgp_peer": "BGP peer", "ospf_neighbour": "OSPF neighbour", "eigrp_peer": "EIGRP peer", "sla": "SLA",
	"bfd": "BFD session", "vpn_tunnel": "VPN tunnel", "pseudowire": "Pseudowire", "wireless_ap": "Access point", "service": "Service",
	"process": "Process", "printer_supply": "Printer supply", "qos_class": "QoS class", "custom": "Custom metric", "app_metric": "Application figure",
}

// Catalog lists what checkers can watch and test.
func Catalog() []EntityType {
	out := catalog()
	for i := range out {
		for j := range out[i].Metrics {
			out[i].Metrics[j].History = HasHistory(out[i].Metrics[j].Key)
		}
	}
	return out
}

func catalog() []EntityType {
	out := []EntityType{
		{Key: "device", Label: "Device", Metrics: append(append(append([]Metric{}, deviceChecks...), deviceMetrics...), clockMetrics...)},
		{Key: "port", Label: "Port", Metrics: append(append([]Metric{}, portMetrics...), clockMetrics...)},
	}
	keys := make([]string, 0, len(entityTypeLabels))
	for key := range entityTypeLabels {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return entityTypeLabels[keys[i]] < entityTypeLabels[keys[j]] })
	for _, key := range keys {
		metrics := entityMetrics
		if key == "sensor" {
			metrics = sensorMetrics
		}
		out = append(out, EntityType{Key: key, Label: entityTypeLabels[key], Metrics: append(append([]Metric{}, metrics...), clockMetrics...)})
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

// opNames are every way of writing each comparison.
var opNames = map[string]string{
	"le": "le", "<=": "le", "ge": "ge", ">=": "ge", "lt": "lt", "less": "lt", "<": "lt", "gt": "gt", "greater": "gt", ">": "gt",
	"eq": "eq", "equals": "eq", "is": "eq", "==": "eq", "=": "eq", "ne": "ne", "notequals": "ne", "isnot": "ne", "!=": "ne",
	"match": "match", "matches": "match", "notmatch": "notmatch", "notmatches": "notmatch", "!match": "notmatch",
	"regex": "regex", "regexp": "regex", "notregex": "notregex", "notregexp": "notregex", "!regex": "notregex", "!regexp": "notregex",
	"in": "in", "list": "in", "notin": "notin", "!in": "notin", "!list": "notin", "notlist": "notin",
	"between": "between", "notbetween": "notbetween",
	"null": "null", "isnull": "null", "notnull": "notnull", "!null": "notnull",
}

// plainName turns any name a metric goes by into the one used here.
func plainName(name string) string {
	for _, list := range [][]Metric{deviceMetrics, deviceChecks, portMetrics, sensorMetrics} {
		for _, m := range list {
			if m.Also == name && name != "" {
				return m.Key
			}
		}
	}
	if plain, ok := otherNames[name]; ok {
		return plain
	}
	return name
}

// normalize settles a condition's names, and checks it makes sense for these metrics.
func normalize(c *Condition, metrics []Metric, allowAttrs bool) error {
	c.Metric = plainName(strings.TrimSpace(c.Metric))
	c.Value = strings.TrimSpace(c.Value)
	settled, isFunction, err := checkFunction(c.Metric, metrics)
	if err != nil {
		return err
	}
	c.Metric = settled
	if !isFunction && !knownMetric(metrics, c.Metric) && !(allowAttrs && attrKey.MatchString(c.Metric)) {
		return auth.FormError(fmt.Sprintf("%q isn't something this can test.", c.Metric))
	}
	if len(c.Value) > 200 {
		return auth.FormError("A value can be up to 200 characters.")
	}
	op, ok := opNames[strings.TrimSpace(c.Op)]
	if !ok {
		return auth.FormError(fmt.Sprintf("%q isn't a comparison this knows.", c.Op))
	}
	c.Op = op
	reference := strings.HasPrefix(c.Value, "@")
	if reference && c.Value != "@previous" {
		settled, isFunction, err := checkFunction(plainName(c.Value[1:]), metrics)
		if err != nil {
			return err
		}
		c.Value = "@" + settled
		if !isFunction && !knownMetric(metrics, c.Value[1:]) && !(allowAttrs && attrKey.MatchString(c.Value[1:])) {
			return auth.FormError(fmt.Sprintf("%s isn't something this can compare with.", c.Value))
		}
	}
	if name, ok := variableName(c.Value); ok {
		c.Value = "{$" + strings.ToUpper(name) + "}"
		reference = true
	} else if strings.HasPrefix(c.Value, "{$") {
		return auth.FormError(fmt.Sprintf("%s isn't a variable name. Write it like {$CPU_HIGH}: letters, digits and underscores.", c.Value))
	}
	switch c.Op {
	case "null", "notnull":
	case "eq", "ne", "match", "notmatch", "in", "notin":
		if c.Value == "" {
			return auth.FormError(fmt.Sprintf("%s needs a value to compare with.", c.Metric))
		}
	case "gt", "ge", "lt", "le":
		if _, err := strconv.ParseFloat(c.Value, 64); err != nil && !reference {
			return auth.FormError(fmt.Sprintf("%s needs a number to compare with.", c.Metric))
		}
	case "between", "notbetween":
		if _, _, ok := bounds(c.Value); !ok {
			return auth.FormError(fmt.Sprintf("%s needs two numbers, like 100,9000.", c.Metric))
		}
	case "regex", "notregex":
		if _, err := regexp.Compile(c.Value); err != nil || c.Value == "" {
			return auth.FormError("That regular expression isn't valid.")
		}
	}
	return nil
}

func bounds(value string) (low, high float64, ok bool) {
	first, second, found := strings.Cut(value, ",")
	if !found {
		return 0, 0, false
	}
	low, err1 := strconv.ParseFloat(strings.TrimSpace(first), 64)
	high, err2 := strconv.ParseFloat(strings.TrimSpace(second), 64)
	return low, high, err1 == nil && err2 == nil
}

const maxRulesetDepth = 5

// normalizeRuleset checks a tree of rules, counting them so that it can't grow without end.
func normalizeRuleset(r *Ruleset, metrics []Metric, allowAttrs bool, depth int, count *int) error {
	if depth > maxRulesetDepth {
		return auth.FormError("Groups can go up to five levels deep.")
	}
	if *count++; *count > 200 {
		return auth.FormError("Add up to 200 rules.")
	}
	if r.isGroup() {
		r.Condition = strings.ToUpper(r.Condition)
		if r.Condition == "" {
			r.Condition = "AND"
		}
		if r.Condition != "AND" && r.Condition != "OR" {
			return auth.FormError("A group combines its rules with AND or OR.")
		}
		for i := range r.Rules {
			if err := normalizeRuleset(&r.Rules[i], metrics, allowAttrs, depth+1, count); err != nil {
				return err
			}
		}
		if r.Rules == nil {
			r.Rules = []Ruleset{}
		}
		return nil
	}
	c := Condition{Metric: r.Metric, Op: r.Op, Value: r.Value}
	var err error
	switch r.Scope {
	case "device":
		err = normalize(&c, deviceMetrics, false)
	case "entity":
		err = normalize(&c, metrics, allowAttrs)
	default:
		return auth.FormError("Choose what a rule tests.")
	}
	if err != nil {
		return err
	}
	if c.Value == "@previous" {
		return auth.FormError("Only conditions can compare with @previous.")
	}
	r.Metric, r.Op, r.Value, r.Condition, r.Rules = c.Metric, c.Op, c.Value, "", nil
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
	for i := range r.Conditions {
		if err := normalize(&r.Conditions[i], metrics, allowAttrs); err != nil {
			return err
		}
	}
	rules := 0
	if err := normalizeRuleset(&r.Ruleset, metrics, allowAttrs, 1, &rules); err != nil {
		return err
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

// glob is a wildcard pattern, with * for any run of characters and ? for one, ignoring case. Unlike a
// file pattern, * crosses a slash, because interface names like Ethernet1/1/3 are full of them.
func (m compiled) glob(pattern string) *regexp.Regexp {
	quoted := regexp.QuoteMeta(pattern)
	quoted = strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(quoted)
	return m.of(`(?is)^` + quoted + `$`)
}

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
	if want == "@previous" {
		var ok bool
		if want, ok = values[previousKey+c.Metric]; !ok || want == "" {
			return false, actual
		}
	} else if strings.HasPrefix(want, "@") {
		var ok bool
		if want, ok = values[want[1:]]; !ok || want == "" {
			return false, actual
		}
	} else if name, ok := variableName(want); ok {
		if want = values[variableKey+name]; want == "" {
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
		re := res.glob(want)
		return re != nil && re.MatchString(actual) == (c.Op == "match"), actual
	case "in", "notin":
		found := false
		for _, item := range strings.Split(want, ",") {
			if strings.EqualFold(strings.TrimSpace(item), actual) {
				found = true
			}
		}
		return found == (c.Op == "in"), actual
	case "between", "notbetween":
		low, high, ok := bounds(want)
		if !ok || aErr != nil {
			return false, actual
		}
		return (a >= low && a <= high) == (c.Op == "between"), actual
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
	// fields are the device's own fields, by lower-case name, for variables.
	fields  map[string]string
	groups  []string
	polled  *time.Time
	ignored bool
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

// matches walks a tree of rules. An empty group matches everything, so a checker with no rules
// covers everything of its type.
func (r Ruleset) matches(t target, res compiled) bool {
	if !r.isGroup() {
		c := Condition{Metric: r.Metric, Op: r.Op, Value: r.Value}
		if r.Scope == "device" {
			return deviceMatches([]Condition{c}, t, res)
		}
		ok, _ := c.test(t.values, res)
		return ok
	}
	if len(r.Rules) == 0 {
		return true
	}
	for _, rule := range r.Rules {
		matched := rule.matches(t, res)
		if matched && r.Condition == "OR" {
			return true
		}
		if !matched && r.Condition != "OR" {
			return false
		}
	}
	return r.Condition != "OR"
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

var opWords = map[string]string{"gt": ">", "ge": "≥", "lt": "<", "le": "≤", "eq": "is", "ne": "isn't", "match": "matches", "notmatch": "doesn't match", "regex": "matches", "notregex": "doesn't match", "in": "in", "notin": "not in", "between": "between", "notbetween": "not between", "null": "is empty", "notnull": "isn't empty"}

func failedText(failed []Failed, values map[string]string) string {
	parts := make([]string, 0, len(failed))
	for _, f := range failed {
		want := f.Value
		if want == "@previous" {
			want = values[previousKey+f.Metric]
		} else if strings.HasPrefix(want, "@") {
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
		if name, ok := strings.CutPrefix(key, variableKey); ok {
			key = "$" + strings.ToUpper(name)
		}
		pairs = append(pairs, "{"+key+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(template)
}

const deviceBase = `d.id::text, ` + deviceLabel + `, d.host, d.sys_name, d.sys_descr, d.sys_contact, d.sys_location, d.vendor, d.device_type, d.profile_id, d.collector_site, d.last_polled_at,
	(SELECT COALESCE(array_agg(g.name), '{}') FROM device_group_members m JOIN device_groups g ON g.id = m.group_id WHERE m.device_id = d.id),
	COALESCE((SELECT jsonb_object_agg(lower(f.name), d.custom->>f.id::text) FROM device_fields f WHERE f.tenant_id = d.tenant_id AND d.custom ? f.id::text), '{}')`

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
			p.in_errors_rate, p.out_errors_rate, p.in_discards_rate, p.out_discards_rate, p.speed_bps, p.mtu, p.duplex, p.pvid, p.trunk, COALESCE(p.if_type, 0),
			p.descr, p.last_change_at, p.in_ucast_rate, p.out_ucast_rate, p.in_mcast_rate, p.out_mcast_rate, p.in_bcast_rate, p.out_bcast_rate
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE d.status = 'up' AND NOT p.ignored AND ` + usable
	default:
		query = `SELECT ` + deviceBase + `, e.id::text, e.name, e.value, e.state, e.state_text, e.unit, e.limit_low, e.limit_high, e.attrs, e.limit_warn_low, e.limit_warn_high, e.limits_auto, e.baseline_value, e.kind, e.ignored
			FROM entities e JOIN devices d ON d.id = e.device_id
			WHERE d.status = 'up' AND e.kind = $2 AND ` + usable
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
		var host, sysName, sysDescr, contact, location, vendor, deviceType, profile, site string
		base := []any{&t.deviceID, &t.device, &host, &sysName, &sysDescr, &contact, &location, &vendor, &deviceType, &profile, &site, &t.polled, &t.groups, &t.fields}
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
			t.values["poll_s"] = text(float64(pollMs) / 1000)
			t.values["up"] = "0"
			if status == "up" {
				t.values["up"] = "1"
			}
			t.values["rebooted"] = "0"
			if status == "up" && uptime < 600 {
				t.values["rebooted"] = "1"
			}
			t.values["ports_down"] = strconv.FormatInt(down, 10)
		case "port":
			var id, name, alias, duplex string
			var oper, admin, trunk bool
			var inBps, outBps, inPps, outPps, inErr, outErr, inDisc, outDisc float64
			var speed int64
			var mtu, pvid, ifType int
			var descr string
			var changed *time.Time
			var inUcast, outUcast, inMcast, outMcast, inBcast, outBcast float64
			if err := rows.Scan(append(base, &id, &name, &alias, &oper, &admin, &inBps, &outBps, &inPps, &outPps, &inErr, &outErr, &inDisc, &outDisc, &speed, &mtu, &duplex, &pvid, &trunk, &ifType,
				&descr, &changed, &inUcast, &outUcast, &inMcast, &outMcast, &inBcast, &outBcast)...); err != nil {
				return nil, err
			}
			t.key, t.entity = id, "port "+name
			updown := map[bool]string{true: "up", false: "down"}
			t.values = map[string]string{"name": name, "alias": alias, "oper_status": updown[oper], "admin_status": updown[admin],
				"in_bps": text(inBps), "out_bps": text(outBps), "in_pps": text(inPps), "out_pps": text(outPps),
				"in_errors_rate": text(inErr), "out_errors_rate": text(outErr), "in_discards_rate": text(inDisc), "out_discards_rate": text(outDisc),
				"duplex": duplex, "trunk": map[bool]string{true: "yes", false: "no"}[trunk], "if_type": strconv.Itoa(ifType),
				"physical": map[bool]string{true: "yes", false: "no"}[device.IsPhysicalPort(name, ifType)], "descr": descr,
				"in_octets_rate": text(inBps / 8), "out_octets_rate": text(outBps / 8), "octets_rate": text((inBps + outBps) / 8),
				"errors_rate": text(inErr + outErr), "discards_rate": text(inDisc + outDisc),
				"in_ucast_rate": text(inUcast), "out_ucast_rate": text(outUcast), "ucast_rate": text(inUcast + outUcast),
				"in_mcast_rate": text(inMcast), "out_mcast_rate": text(outMcast), "mcast_rate": text(inMcast + outMcast),
				"in_bcast_rate": text(inBcast), "out_bcast_rate": text(outBcast), "bcast_rate": text(inBcast + outBcast),
				"in_nucast_rate": text(inMcast + inBcast), "out_nucast_rate": text(outMcast + outBcast), "nucast_rate": text(inMcast + inBcast + outMcast + outBcast)}
			if inPps > 0 {
				t.values["in_packet_size"] = text(inBps / 8 / inPps)
			}
			if outPps > 0 {
				t.values["out_packet_size"] = text(outBps / 8 / outPps)
			}
			if changed != nil {
				t.values["last_change_s"] = strconv.FormatInt(int64(now.Sub(*changed).Seconds()), 10)
			}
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
			var id, name, state, stateText, unit, kind string
			var value, low, high, warnLow, warnHigh, baseline *float64
			var attrs map[string]string
			var auto, ignored bool
			if err := rows.Scan(append(base, &id, &name, &value, &state, &stateText, &unit, &low, &high, &attrs, &warnLow, &warnHigh, &auto, &baseline, &kind, &ignored)...); err != nil {
				return nil, err
			}
			t.key, t.entity = id, name
			t.ignored = ignored
			class := device.SensorClass(unit)
			limits := device.SensorLimits{Low: low, WarnLow: warnLow, WarnHigh: warnHigh, High: high}
			if kind == "sensor" {
				limits = device.EffectiveLimits(class, baseline, auto, limits)
			}
			t.values = map[string]string{"name": name, "state": state, "state_text": stateText, "unit": unit, "class": class, "event": device.ReadingEvent(value, limits, state, ignored)}
			if value != nil {
				t.values["value"] = text(*value)
			}
			for key, limit := range map[string]*float64{"limit_low": limits.Low, "limit_high": limits.High, "warn_low": limits.WarnLow, "warn_high": limits.WarnHigh} {
				if limit != nil {
					t.values[key] = text(*limit)
				}
			}
			for key, v := range attrs {
				t.values["attr."+key] = v
			}
		}
		clock(t.values, now)
		t.deviceValues = map[string]string{"name": t.device, "host": host, "sys_name": sysName, "sys_descr": sysDescr, "sys_contact": contact, "location": location, "vendor": vendor, "type": deviceType, "profile": profile, "site": site}
		if entityType == "device" {
			for key, v := range t.deviceValues {
				t.values[key] = v
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// previousKey is how a metric's value from the last poll is held among the values.
const previousKey = "previous:"

func usesPrevious(conditions []Condition) bool {
	for _, c := range conditions {
		if c.Value == "@previous" {
			return true
		}
	}
	return false
}

// withPrevious adds each metric's value from the poll before this one. Rules are checked more often
// than devices are polled, so what's held only moves on when a new poll has arrived. A change
// therefore holds for one poll, and then the new value is what's normal. With advance off it only reads.
func withPrevious(ctx context.Context, tx pgx.Tx, tenantID, ruleID string, conditions []Condition, targets []target, advance bool) error {
	type stored struct {
		current, previous map[string]string
		polled            *time.Time
	}
	rows, err := tx.Query(ctx, `SELECT entity_key, current, previous, polled_at FROM checker_state WHERE rule_id = $1`, ruleID)
	if err != nil {
		return err
	}
	held := map[string]stored{}
	for rows.Next() {
		var key string
		var s stored
		if err := rows.Scan(&key, &s.current, &s.previous, &s.polled); err != nil {
			rows.Close()
			return err
		}
		held[key] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	seen := make([]string, 0, len(targets))
	for i := range targets {
		t := &targets[i]
		seen = append(seen, t.key)
		now := map[string]string{}
		for _, c := range conditions {
			if value, ok := t.values[c.Metric]; ok {
				now[c.Metric] = value
			}
		}
		s, known := held[t.key]
		moved := !known || (t.polled != nil && (s.polled == nil || !t.polled.Equal(*s.polled)))
		if moved && advance {
			s = stored{current: now, previous: s.current, polled: t.polled}
			if !known {
				s.previous = map[string]string{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO checker_state (rule_id, tenant_id, entity_key, current, previous, polled_at) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (rule_id, entity_key) DO UPDATE SET current = $4, previous = $5, polled_at = $6`, ruleID, tenantID, t.key, s.current, s.previous, s.polled); err != nil {
				return err
			}
		}
		for metric, value := range s.previous {
			t.values[previousKey+metric] = value
		}
	}
	if advance {
		_, err := tx.Exec(ctx, `DELETE FROM checker_state WHERE rule_id = $1 AND NOT entity_key = ANY($2)`, ruleID, seen)
		return err
	}
	return nil
}

func checkerViolations(ctx context.Context, tx pgx.Tx, r rule, now time.Time) ([]violation, error) {
	targets, err := loadTargets(ctx, tx, r.entityType, now)
	if err != nil {
		return nil, err
	}
	if targets, err = onlyTemplate(ctx, tx, r.templateID, targets); err != nil {
		return nil, err
	}
	if r.id != "" && usesPrevious(r.conditions) {
		if err := withPrevious(ctx, tx, r.tenantID, r.id, r.conditions, targets, true); err != nil {
			return nil, err
		}
	}
	withHistory(ctx, r.tenantID, r.conditions, targets)
	if err := withVariables(ctx, tx, r.conditions, targets); err != nil {
		return nil, err
	}
	res := compiled{}
	var out []violation
	for _, t := range targets {
		if t.ignored || !r.ruleset.matches(t, res) {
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
func checkerEntries(ctx context.Context, tx pgx.Tx, tenantID string, r Rule, open map[string]Entry, now time.Time) (Tested, error) {
	targets, err := loadTargets(ctx, tx, r.EntityType, now)
	if err != nil {
		return Tested{}, err
	}
	if targets, err = onlyTemplate(ctx, tx, r.TemplateID, targets); err != nil {
		return Tested{}, err
	}
	if r.ID != "" && usesPrevious(r.Conditions) {
		if err := withPrevious(ctx, tx, "", r.ID, r.Conditions, targets, false); err != nil {
			return Tested{}, err
		}
	}
	withHistory(ctx, tenantID, r.Conditions, targets)
	if err := withVariables(ctx, tx, r.Conditions, targets); err != nil {
		return Tested{}, err
	}
	used := map[string]bool{}
	for _, c := range r.Conditions {
		used[c.Metric] = true
		if strings.HasPrefix(c.Value, "@") && c.Value != "@previous" {
			used[c.Value[1:]] = true
		}
		if name, ok := variableName(c.Value); ok {
			used[variableKey+name] = true
		}
	}
	res := compiled{}
	result := Tested{Entries: []Entry{}}
	for _, t := range targets {
		if !r.Ruleset.matches(t, res) {
			continue
		}
		result.Matched++
		entry := Entry{Key: t.key, DeviceID: t.deviceID, Device: t.device, Entity: t.entity, Status: "ok", Values: map[string]string{}}
		for key := range used {
			shown := key
			if name, ok := strings.CutPrefix(key, variableKey); ok {
				shown = "{$" + strings.ToUpper(name) + "}"
			}
			entry.Values[shown] = t.values[key]
		}
		entry.Failed = failures(r.Conditions, r.MatchAll, t.values, res)
		switch {
		case t.ignored:
			entry.Status, entry.Failed = "ignored", nil
		case len(entry.Failed) > 0:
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
		out, err = checkerEntries(ctx, tx, tenantID, r, nil, time.Now())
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
		out, err = checkerEntries(ctx, tx, tenantID, r, open, time.Now())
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

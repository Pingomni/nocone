package profile

import (
	"encoding/hex"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

// Walker is the part of the SNMP client that collection needs.
type Walker interface {
	Walk(oid string) ([]snmp.Var, error)
	Get(oids ...string) (map[string]snmp.Var, error)
}

// Entity is one collected item.
type Entity struct {
	Kind  string
	Key   string
	Name  string
	Value *float64
	// Counter means that Value is a running total, which is turned into a rate when it's stored.
	Counter   bool
	Unit      string
	State     string
	StateText string
	Attrs     map[string]string
}

// DefaultInterval is how often a spec without its own interval is collected.
const DefaultInterval = 5 * time.Minute

// Interval returns how often a spec should run.
func (s Spec) IntervalDuration() time.Duration {
	if s.Interval > 0 {
		return time.Duration(s.Interval) * time.Second
	}
	return DefaultInterval
}

type rowData map[int]snmp.Var

// Run collects one spec. Agents without the table return no rows, which is normal and not an error.
func Run(w Walker, s Spec, portNames map[int]string) ([]Entity, error) {
	if s.Extend != "" {
		return runExtend(w, s)
	}
	if s.Builtin != "" {
		return runBuiltin(w, s)
	}
	if len(s.Scalar) > 0 {
		return runScalar(w, s)
	}
	rows, order, err := walkTable(w, s.Table)
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", s.Table, err)
	}
	joined := make([]map[string]rowData, len(s.Join))
	for i, j := range s.Join {
		joined[i], _, err = walkTable(w, j.Table)
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", j.Table, err)
		}
	}
	var addresses map[string]string
	if s.AddressJoin != nil {
		// Only adds detail, so a failure here doesn't lose the rows.
		addresses = indexedAddresses(w, *s.AddressJoin)
	}
	out := make([]Entity, 0, len(order))
	for _, index := range order {
		row := rows[index]
		parts := strings.Split(index, ".")
		var cell func(col int) snmp.Var
		cell = func(col int) snmp.Var {
			for i, j := range s.Join {
				if col > j.From {
					key := index
					if j.IndexPart > 0 && j.IndexPart <= len(parts) {
						key = parts[j.IndexPart-1]
					}
					if j.KeyCol > 0 {
						if j.KeyCol >= j.From {
							continue // can't depend on itself
						}
						key = rawText(cell(j.KeyCol))
					}
					if v, ok := joined[i][key][col-j.From]; ok {
						return v
					}
				}
			}
			return row[col]
		}
		if !allowed(s, cell) || excludedIndex(s, parts) {
			continue
		}
		entity := build(s, index, parts, cell, portNames)
		if s.AddressJoin != nil {
			if address := addresses[prefixOf(parts, s.AddressJoin.PrefixParts)]; address != "" {
				entity.Attrs[s.AddressJoin.Attr] = address
			}
		}
		out = append(out, entity)
	}
	return out, nil
}

func excludedIndex(s Spec, parts []string) bool {
	for part, values := range s.ExcludeIndex {
		if part >= 1 && part <= len(parts) && contains(values, parts[part-1]) {
			return true
		}
	}
	return false
}

func prefixOf(parts []string, n int) string {
	return strings.Join(parts[:min(n, len(parts))], ".")
}

// indexedAddresses maps each row prefix to the first IPv4 address listed for it.
func indexedAddresses(w Walker, a AddressJoin) map[string]string {
	vars, err := w.Walk(a.Table)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, v := range vars {
		rest, ok := strings.CutPrefix(v.OID, a.Table+".")
		if !ok {
			continue
		}
		parts := strings.Split(rest, ".")[1:] // the first part is the column
		// Type 1 is IPv4, whose length is 4.
		if len(parts) != a.PrefixParts+6 || parts[a.PrefixParts] != "1" || parts[a.PrefixParts+1] != "4" {
			continue
		}
		key := prefixOf(parts, a.PrefixParts)
		if _, seen := out[key]; !seen {
			out[key] = strings.Join(parts[a.PrefixParts+2:], ".")
		}
	}
	return out
}

func walkTable(w Walker, table string) (map[string]rowData, []string, error) {
	vars, err := w.Walk(table)
	if err != nil {
		return nil, nil, err
	}
	rows := map[string]rowData{}
	var order []string
	for _, v := range vars {
		rest, ok := strings.CutPrefix(v.OID, table+".")
		if !ok {
			continue
		}
		columnText, index, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		column, err := strconv.Atoi(columnText)
		if err != nil {
			continue
		}
		if _, seen := rows[index]; !seen {
			rows[index] = rowData{}
			order = append(order, index)
		}
		rows[index][column] = v
	}
	return rows, order, nil
}

func runScalar(w Walker, s Spec) ([]Entity, error) {
	oids := make([]string, 0, len(s.Scalar))
	for _, oid := range s.Scalar {
		oids = append(oids, oid)
	}
	res, err := w.Get(oids...)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", s.ID, err)
	}
	value, ok := res[s.Scalar["value"]]
	state, hasState := res[s.Scalar["state"]]
	if oid, hasText := s.Scalar["text"]; hasText && (!ok || !value.Exists()) {
		if n, found := numberIn(s.Pattern, res[oid]); found {
			value, ok = snmp.Var{Type: gosnmp.OpaqueDouble, Value: n}, true
		}
	}
	if freeOID, hasFree := s.Scalar["free"]; hasFree && !ok {
		// Only total and free are reported, as memory often is: what's used is the difference.
		total, free := res[s.Scalar["total"]], res[freeOID]
		if total.Exists() && free.Exists() && numeric(total) > 0 {
			value, ok = snmp.Var{Type: gosnmp.OpaqueDouble, Value: numeric(total) - numeric(free)}, true
		}
	}
	if (!ok || !value.Exists()) && (!hasState || !state.Exists()) {
		return nil, nil
	}
	e := Entity{Kind: s.Kind, Key: s.ID, Name: s.Name, Unit: s.Unit, Attrs: map[string]string{}}
	if s.Subtype != "" {
		e.Attrs["type"] = s.Subtype
	}
	if ok && value.Exists() {
		v := numeric(value)*orOne(s.Scale) + s.Offset
		if s.Positive && v <= 0 || s.Max > 0 && v > s.Max {
			return nil, nil
		}
		if s.ToDBm {
			if v <= 0 {
				return []Entity{e}, nil
			}
			v = 10 * math.Log10(v)
		}
		e.Value = &v
		e.Counter = s.Rate
		if oid, hasTotal := s.Scalar["total"]; hasTotal {
			total := numeric(res[oid]) * orOne(s.Scale)
			if total <= 0 {
				return nil, nil // nothing to measure against, as on a model without a disk
			}
			v = v / total * 100
			e.Attrs["total"] = strconv.FormatFloat(total, 'f', 0, 64)
		}
	}
	if hasState && state.Exists() {
		applyState(&e, s, state)
	}
	// Any other key is kept as an attribute, such as the date a battery was last replaced.
	for key, oid := range s.Scalar {
		if key == "value" || key == "state" || key == "total" || key == "free" || key == "text" {
			continue
		}
		if v, ok := res[oid]; ok && v.Exists() {
			if text := strings.TrimSpace(rawText(v)); text != "" {
				e.Attrs[key] = text
			}
		}
	}
	return []Entity{e}, nil
}

// numberIn reads the number a pattern's first group finds in a text reading.
func numberIn(pattern string, v snmp.Var) (float64, bool) {
	if pattern == "" || v.Value == nil || !v.Exists() {
		return 0, false
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return 0, false
	}
	m := re.FindStringSubmatch(rawText(v))
	if len(m) < 2 {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	return n, err == nil
}

func orOne(v float64) float64 {
	if v == 0 {
		return 1
	}
	return v
}

func allowed(s Spec, cell func(int) snmp.Var) bool {
	for col, values := range s.Require {
		if !contains(values, rawText(cell(col))) {
			return false
		}
	}
	for col, values := range s.Exclude {
		if contains(values, rawText(cell(col))) {
			return false
		}
	}
	for col, patterns := range s.ExcludeMatch {
		for _, pattern := range patterns {
			if matches(pattern, rawText(cell(col))) {
				return false
			}
		}
	}
	for col, patterns := range s.RequireMatch {
		if !slices.ContainsFunc(patterns, func(p string) bool { return matches(p, rawText(cell(col))) }) {
			return false
		}
	}
	return true
}

var compiledPatterns sync.Map

// matches caches compiled patterns, since this runs for every row of every poll. Lint refuses a bad
// pattern, and one that gets past it here excludes nothing.
func matches(pattern, text string) bool {
	if re, ok := compiledPatterns.Load(pattern); ok {
		r, _ := re.(*regexp.Regexp)
		return r != nil && r.MatchString(text)
	}
	r, err := regexp.Compile(pattern)
	if err != nil {
		compiledPatterns.Store(pattern, (*regexp.Regexp)(nil))
		return false
	}
	compiledPatterns.Store(pattern, r)
	return r.MatchString(text)
}

func contains(list []string, item string) bool {
	for _, v := range list {
		if v == item {
			return true
		}
	}
	return false
}

func build(s Spec, index string, parts []string, cell func(int) snmp.Var, portNames map[int]string) Entity {
	e := Entity{Kind: s.Kind, Key: s.ID + ":" + index, Unit: s.Unit, Attrs: map[string]string{}}
	if s.Subtype != "" {
		e.Attrs["type"] = s.Subtype
	}
	if s.UnitMap != nil {
		if unit, ok := s.UnitMap.Values[rawText(cell(s.UnitMap.Col))]; ok {
			e.Unit = unit
		}
	}
	if s.Value > 0 {
		if v := cell(s.Value); v.Exists() && v.Value != nil {
			n := numeric(v)*orOne(s.Scale) + s.Offset
			if s.UnitCol > 0 {
				n *= orOne(numeric(cell(s.UnitCol)))
			}
			if s.Exponent != nil {
				n = applyExponent(n, cell(s.Exponent.ScaleCol), cell(s.Exponent.PrecisionCol))
			}
			if s.PercentFree > 0 {
				if total := n + numeric(cell(s.PercentFree))*orOne(s.Scale); total > 0 {
					e.Attrs["total"] = strconv.FormatFloat(total, 'f', 0, 64)
					n = n / total * 100
					e.Value = &n
				}
			} else if s.Percent > 0 {
				total := numeric(cell(s.Percent)) * orOne(s.Scale)
				if s.UnitCol > 0 {
					total *= orOne(numeric(cell(s.UnitCol)))
				}
				if total > 0 {
					e.Attrs["total"] = strconv.FormatFloat(total, 'f', 0, 64)
					n = n / total * 100
					e.Value = &n
				}
			} else if s.ToDBm {
				if n > 0 { // no light has no dBm figure
					n = 10 * math.Log10(n)
					e.Value = &n
				}
			} else {
				e.Value = &n
				e.Counter = s.Rate
			}
		}
	}
	if s.State > 0 {
		if v := cell(s.State); v.Exists() {
			applyState(&e, s, v)
		}
	}
	for name, attr := range s.Attrs {
		if text := attrText(attr, parts, cell, portNames); text != "" {
			e.Attrs[name] = text
		}
	}
	e.Name = fillTemplate(s.Name, index, func(col int) string { return rawText(cell(col)) }, func(name string) string { return e.Attrs[name] })
	if e.Name == "" {
		e.Name = index
	}
	if text := e.Attrs[s.NameAttr]; text != "" {
		e.Name = text
	}
	return e
}

func applyState(e *Entity, s Spec, v snmp.Var) {
	code := rawText(v)
	if def, ok := s.States[code]; ok {
		e.State, e.StateText = def.Level, def.Text
		return
	}
	// Text states are matched without regard to case: NAS firmware says ONLINE in one version and
	// Online in the next.
	for key, def := range s.States {
		if strings.EqualFold(key, strings.TrimSpace(code)) {
			e.State, e.StateText = def.Level, def.Text
			return
		}
	}
	e.StateText = code
}

// applyExponent decodes the ENTITY-SENSOR-MIB style: value × 10^(scale exponent) ÷ 10^precision.
func applyExponent(value float64, scale, precision snmp.Var) float64 {
	// entPhySensorScale: 1 yocto … 9 units … 17 yotta, three decades a step.
	exponent := (float64(scale.Uint64()) - 9) * 3
	if scale.Uint64() == 0 {
		exponent = 0
	}
	precisionValue := float64(0)
	if precision.Exists() && precision.Value != nil {
		precisionValue = numeric(precision)
	}
	return value * math.Pow(10, exponent-precisionValue)
}

func numeric(v snmp.Var) float64 {
	switch val := v.Value.(type) {
	case nil:
		return 0
	case []byte:
		// Some agents report numbers as text.
		n, err := strconv.ParseFloat(strings.TrimSpace(string(val)), 64)
		if err != nil {
			return 0
		}
		return n
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err != nil {
			return 0
		}
		return n
	case int:
		return float64(val)
	case float64:
		return val
	case float32:
		return float64(val)
	}
	return float64(v.Uint64())
}

func rawText(v snmp.Var) string {
	switch val := v.Value.(type) {
	case nil:
		return ""
	case []byte:
		if isPrintable(val) {
			return strings.TrimRight(strings.ToValidUTF8(string(val), ""), "\x00")
		}
		return hex.EncodeToString(val)
	case string:
		return strings.TrimPrefix(val, ".")
	case int:
		return strconv.Itoa(val)
	}
	if v.Type == gosnmp.NoSuchObject || v.Type == gosnmp.NoSuchInstance || v.Type == gosnmp.EndOfMibView {
		return ""
	}
	return strconv.FormatUint(v.Uint64(), 10)
}

func isPrintable(b []byte) bool {
	for _, c := range b {
		if c == 0 {
			continue
		}
		if c < 0x20 || c > 0x7e {
			if c != '\t' && c != '\n' && c != '\r' {
				return false
			}
		}
	}
	return true
}

func attrText(a Attr, parts []string, cell func(int) snmp.Var, portNames map[int]string) string {
	var text string
	var raw []byte
	switch {
	case a.IndexAddress:
		return indexAddress(parts)
	case a.IndexTail > 0 && len(parts) >= a.IndexTail:
		tail := parts[len(parts)-a.IndexTail:]
		text = strings.Join(tail, ".")
		for _, p := range tail {
			n, _ := strconv.Atoi(p)
			raw = append(raw, byte(n))
		}
	case a.Index > 0 && a.Index <= len(parts):
		text = parts[a.Index-1]
	case a.Col > 0:
		v := cell(a.Col)
		if !v.Exists() {
			return ""
		}
		text = rawText(v)
		if b, ok := v.Value.([]byte); ok {
			raw = b
		}
	default:
		return ""
	}
	if a.PortName {
		if n, err := strconv.Atoi(text); err == nil {
			if name, ok := portNames[n]; ok {
				return name
			}
		}
		return text
	}
	switch a.Format {
	case "ip":
		return formatIP(raw, text)
	case "mac":
		return formatMAC(raw, text)
	case "hex":
		return hex.EncodeToString(raw)
	case "ticks":
		n, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			return text
		}
		return (time.Duration(n) * 10 * time.Millisecond).Truncate(time.Second).String()
	case "map":
		if mapped, ok := a.Map[text]; ok {
			return mapped
		}
	}
	return text
}

// indexAddress turns <type>.<length>.<bytes> into an address: 1.4.10.0.0.1 is 10.0.0.1.
func indexAddress(parts []string) string {
	if len(parts) < 2 {
		return ""
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || len(parts) < 2+n {
		return ""
	}
	raw := make([]byte, 0, n)
	for _, p := range parts[2 : 2+n] {
		b, err := strconv.Atoi(p)
		if err != nil || b < 0 || b > 255 {
			return ""
		}
		raw = append(raw, byte(b))
	}
	// An address with a zone carries four more bytes for it.
	switch len(raw) {
	case 8:
		raw = raw[:4]
	case 20:
		raw = raw[:16]
	}
	if len(raw) != 4 && len(raw) != 16 {
		return ""
	}
	return formatIP(raw, "")
}

func formatIP(raw []byte, fallback string) string {
	switch len(raw) {
	case 4:
		return fmt.Sprintf("%d.%d.%d.%d", raw[0], raw[1], raw[2], raw[3])
	case 16:
		return netip.AddrFrom16([16]byte(raw)).String()
	}
	return fallback
}

func formatMAC(raw []byte, fallback string) string {
	if len(raw) != 6 {
		return fallback
	}
	groups := make([]string, 6)
	for i, b := range raw {
		groups[i] = fmt.Sprintf("%02x", b)
	}
	return strings.Join(groups, ":")
}

// Reading shows what one value holds, and whether it can be graphed, for testing a custom OID.
func Reading(v snmp.Var) (text string, number float64, isNumber bool) {
	text = rawText(v)
	switch v.Type {
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Gauge32, gosnmp.Counter64, gosnmp.TimeTicks, gosnmp.Uinteger32:
		return text, numeric(v), true
	case gosnmp.OctetString, gosnmp.OpaqueFloat, gosnmp.OpaqueDouble:
		if n, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
			return text, n, true
		}
	}
	return text, 0, false
}

// Package profile describes what to collect from a kind of device in YAML, and collects it.
package profile

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Profile is one device family. A profile inherits everything from the profile it extends.
type Profile struct {
	ID         string   `yaml:"id"`
	Name       string   `yaml:"name"`
	Vendor     string   `yaml:"vendor"`
	Type       string   `yaml:"type"`
	Extends    string   `yaml:"extends"`
	Provenance []string `yaml:"provenance"`
	Match      Match    `yaml:"match"`
	Entities   []Spec   `yaml:"entities"`

	descr   *regexp.Regexp
	chassis *regexp.Regexp
}

// Match decides whether a profile applies. The longest matching sysObjectID prefix wins,
// then sysDescr. A profile with neither only applies through inheritance.
//
// ChassisModel narrows down the profile this one extends: an appliance built on Linux answers as
// any Linux host does, and only the model its chassis reports in the ENTITY-MIB says what it is.
type Match struct {
	SysObjectID  []string `yaml:"sys_object_id"`
	SysDescr     string   `yaml:"sys_descr"`
	ChassisModel string   `yaml:"chassis_model"`
	// Probe narrows down the profile this one extends too: it applies when this OID answers, as
	// a vendor's own MIB does on a NAS that otherwise reports itself as plain Linux.
	Probe string `yaml:"probe"`
	// Refines lists more profiles this one can narrow down besides the one it extends, for
	// equipment such as tape libraries sold under several makers' IDs.
	Refines []string `yaml:"refines"`
}

// refines says whether child can narrow down p.
func (child *Profile) refines(p *Profile) bool {
	return child.Extends == p.ID || slices.Contains(child.Match.Refines, p.ID)
}

// Spec collects one kind of entity from one SNMP table.
type Spec struct {
	Kind     string `yaml:"kind"`     // the group it's shown in, such as "sensor" or "bgp_peer"
	ID       string `yaml:"id"`       // unique within a profile; a child with the same ID replaces it
	Subtype  string `yaml:"subtype"`  // optional finer type, such as "temperature"
	Table    string `yaml:"table"`    // the OID to walk; rows are <table>.<column>.<index>
	Interval int    `yaml:"interval"` // seconds between collections; 0 means every 5 minutes

	// Scalar reads a single row from these OIDs rather than walking a table: "value", "state", and
	// "total", which shows the value as a percentage of it. Any other key becomes an attribute.
	Scalar map[string]string `yaml:"scalar"`
	// Positive drops a scalar reading of zero or less, which is how some devices say "not measured".
	Positive bool `yaml:"positive"`
	// Max drops a scalar reading above it, for devices that say "not measured" with an impossible figure.
	Max float64 `yaml:"max"`
	// Pattern finds the number in a scalar "text" OID, used when the device doesn't answer "value".
	// Its first group is the number.
	Pattern string `yaml:"pattern"`
	// Extend reads the lines a Net-SNMP "extend" command of this name printed. Only the
	// nocone-service-states format is understood, giving systemd services.
	Extend string `yaml:"extend"`
	// Builtin names a reader written in Go, for what a table spec can't express: routes, BGP prefixes.
	Builtin string `yaml:"builtin"`

	Name        string              `yaml:"name"`         // template such as "{1} {index}", where {N} is a column and {word} an attribute
	Value       int                 `yaml:"value"`        // the column holding the number
	Rate        bool                `yaml:"rate"`         // the value is a counter: keep its change per second
	Scale       float64             `yaml:"scale"`        // multiply the value by this
	Offset      float64             `yaml:"offset"`       // then add this, as turning °F into °C needs
	// ToDBm says the value, once scaled, is in milliwatts, as optical power often is, and shows it
	// in dBm. No light at all has no dBm figure, so it's left without a value.
	ToDBm bool `yaml:"to_dbm"`
	UnitCol     int                 `yaml:"unit_col"`     // multiply by this column too, as with hrStorageAllocationUnits
	Percent     int                 `yaml:"percent"`      // show value as a percentage of this column
	PercentFree int                 `yaml:"percent_free"` // as Percent, where this column holds what's left
	Exponent    *ExponentSpec       `yaml:"exponent"`     // decode a scale and precision pair of columns
	Unit        string              `yaml:"unit"`         // label for the value
	UnitMap     *UnitMap            `yaml:"unit_map"`     // choose the unit from a column, as sensors of mixed types need
	State       int                 `yaml:"state"`        // the column holding a state code
	States      map[string]StateDef `yaml:"states"`       // what each state code means
	Attrs       map[string]Attr     `yaml:"attrs"`        // more fields to keep and show
	Require     map[int][]string    `yaml:"require"`      // only rows where a column holds one of these
	Exclude     map[int][]string    `yaml:"exclude"`      // skip rows where a column holds one of these
	// ExcludeMatch skips rows where a column matches one of these regular expressions.
	ExcludeMatch map[int][]string `yaml:"exclude_match"`
	// RequireMatch keeps only rows where a column matches one of these regular expressions, for
	// tables that mix kinds of reading and only name them.
	RequireMatch map[int][]string `yaml:"require_match"`
	Join         []Join           `yaml:"join"` // pull columns from a table sharing the index
	// NameAttr names each row after one of its attributes, for columns needing a format.
	NameAttr string `yaml:"name_attr"`
	// ExcludeIndex skips rows where a 1-based index part holds one of these.
	ExcludeIndex map[int][]string `yaml:"exclude_index"`
	// AddressJoin finds an address held in the index of another table.
	AddressJoin *AddressJoin `yaml:"address_join"`
}

// UnitMap picks a row's unit from a column's value.
type UnitMap struct {
	Col    int               `yaml:"col"`
	Values map[string]string `yaml:"values"`
}

// ExponentSpec decodes values reported as a raw number plus a scale and a precision.
type ExponentSpec struct {
	ScaleCol     int `yaml:"scale_col"`
	PrecisionCol int `yaml:"precision_col"`
}

// StateDef maps a raw state code to a label and severity.
type StateDef struct {
	Text  string `yaml:"text"`
	Level string `yaml:"level"` // ok, warning or critical
}

// Attr is one extra field.
type Attr struct {
	Col       int `yaml:"col"`        // column number
	Index     int `yaml:"index"`      // 1-based part of the row index, when the data is in the index
	IndexTail int `yaml:"index_tail"` // the last N index parts, for addresses in the index
	// IndexAddress reads an address from an index laid out as <type>.<length>.<bytes>, as the
	// IP-MIB's ipAddressTable is. A zone index after the bytes is left out.
	IndexAddress bool              `yaml:"index_address"`
	Format       string            `yaml:"format"` // "", "ip", "mac", "hex", "ticks" or "map"
	Map          map[string]string `yaml:"map"`
	PortName     bool              `yaml:"port_name"` // the value is an interface index; show its name
}

// Join adds columns from another table whose rows share an index. Its columns appear
// in templates and attributes as if they were numbered From+column.
type Join struct {
	Table string `yaml:"table"`
	From  int    `yaml:"from"`
	// IndexPart uses just this 1-based part of the row index to find the joined row.
	IndexPart int `yaml:"index_part"`
	// KeyCol finds the joined row by this column's value instead, for lookups through a chain of
	// tables. It must come from the row or an earlier join.
	KeyCol int `yaml:"key_col"`
}

// AddressJoin reads an IPv4 address from the index of a table laid out as
// <PrefixParts of this row's index>.<address type>.<length>.<address bytes>, as LLDP's is.
type AddressJoin struct {
	Table       string `yaml:"table"`
	PrefixParts int    `yaml:"prefix_parts"`
	Attr        string `yaml:"attr"`
}

//go:embed all:embedded
var embedded embed.FS

// Library holds every known profile.
type Library struct {
	byID map[string]*Profile
}

// Load reads the built-in profiles.
func Load() (*Library, error) {
	sub, err := fs.Sub(embedded, "embedded")
	if err != nil {
		return nil, err
	}
	return LoadFS(sub)
}

// LoadFS reads profiles from a directory of YAML files, resolving inheritance.
func LoadFS(dir fs.FS) (*Library, error) {
	lib := &Library{byID: map[string]*Profile{}}
	names, err := fs.Glob(dir, "*.yaml")
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		var p Profile
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		dec.KnownFields(true) // a typo in a profile should fail loudly, not silently collect nothing
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if p.ID == "" {
			return nil, fmt.Errorf("%s: id is required", name)
		}
		if _, dup := lib.byID[p.ID]; dup {
			return nil, fmt.Errorf("%s: duplicate id %q", name, p.ID)
		}
		lib.byID[p.ID] = &p
	}
	var errs []error
	for _, p := range lib.byID {
		if err := lib.resolve(p, map[string]bool{}); err != nil {
			errs = append(errs, err)
		}
	}
	return lib, errors.Join(errs...)
}

func (l *Library) resolve(p *Profile, seen map[string]bool) error {
	if seen[p.ID] {
		return fmt.Errorf("profile %s: inheritance loop", p.ID)
	}
	seen[p.ID] = true
	if p.Match.SysDescr != "" {
		re, err := regexp.Compile(p.Match.SysDescr)
		if err != nil {
			return fmt.Errorf("profile %s: sys_descr: %w", p.ID, err)
		}
		p.descr = re
	}
	if p.Match.ChassisModel != "" {
		re, err := regexp.Compile(p.Match.ChassisModel)
		if err != nil {
			return fmt.Errorf("profile %s: chassis_model: %w", p.ID, err)
		}
		p.chassis = re
	}
	return nil
}

// Effective returns a profile's specs with inherited ones, where a child replaces a parent's spec of the same ID.
func (l *Library) Effective(p *Profile) []Spec {
	var chain []*Profile
	seen := map[string]bool{}
	for cur := p; cur != nil && !seen[cur.ID]; cur = l.byID[cur.Extends] {
		seen[cur.ID] = true
		chain = append([]*Profile{cur}, chain...)
	}
	var order []string
	specs := map[string]Spec{}
	for _, item := range chain {
		for _, s := range item.Entities {
			if _, ok := specs[s.ID]; !ok {
				order = append(order, s.ID)
			}
			specs[s.ID] = s
		}
	}
	out := make([]Spec, 0, len(order))
	for _, id := range order {
		out = append(out, specs[id])
	}
	return out
}

// Get returns a profile by ID.
func (l *Library) Get(id string) *Profile { return l.byID[id] }

// All returns every profile, sorted by ID.
func (l *Library) All() []*Profile {
	out := make([]*Profile, 0, len(l.byID))
	for _, p := range l.byID {
		out = append(out, p)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Identify picks the profile for a device, falling back to the generic one. Standard MIBs
// mean even an unknown device gives useful data.
func (l *Library) Identify(sysObjectID, sysDescr string) *Profile {
	oid := strings.TrimPrefix(sysObjectID, ".")
	var best *Profile
	bestLen := -1
	for _, p := range l.All() {
		for _, prefix := range p.Match.SysObjectID {
			if (oid == prefix || strings.HasPrefix(oid, prefix+".")) && len(prefix) > bestLen {
				best, bestLen = p, len(prefix)
			}
		}
	}
	if best != nil {
		return best
	}
	for _, p := range l.All() {
		if p.descr != nil && p.descr.MatchString(sysDescr) {
			return p
		}
	}
	return l.byID["generic"]
}

// HasRefinements says whether a profile has children told apart by their chassis model, so that
// the model is worth reading.
func (l *Library) HasRefinements(p *Profile) bool {
	for _, child := range l.All() {
		if (child.chassis != nil || child.Match.Probe != "" || child.descr != nil) && child.refines(p) {
			return true
		}
	}
	return false
}

// Refine returns the first child of p, by ID, whose system description, chassis model or probe OID
// matches, or p itself. answers is only asked about probes.
func (l *Library) Refine(p *Profile, sysDescr, chassisModel string, answers func(oid string) bool) *Profile {
	for _, child := range l.All() {
		if child == p || !child.refines(p) {
			continue
		}
		// A child without vendor IDs of its own narrows its parent down by the system description,
		// as Cisco's firewall software does under Cisco's IDs.
		if child.descr != nil && len(child.Match.SysObjectID) == 0 && sysDescr != "" && child.descr.MatchString(sysDescr) {
			return child
		}
		if child.chassis != nil && chassisModel != "" && child.chassis.MatchString(chassisModel) {
			return child
		}
		if child.Match.Probe != "" && answers != nil && answers(child.Match.Probe) {
			return child
		}
	}
	return p
}

// Probes lists the OIDs whose answers can refine p.
func (l *Library) Probes(p *Profile) []string {
	var out []string
	for _, child := range l.All() {
		if child != p && child.refines(p) && child.Match.Probe != "" {
			out = append(out, child.Match.Probe)
		}
	}
	return out
}

var oidPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

var validLevels = map[string]bool{"ok": true, "warning": true, "critical": true}

// Lint reports every problem in a library, for profile authors and CI.
func (l *Library) Lint() []error {
	var errs []error
	if l.byID["generic"] == nil {
		errs = append(errs, errors.New("the generic fallback profile is missing"))
	}
	for _, p := range l.All() {
		report := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("profile %s: "+format, append([]any{p.ID}, args...)...))
		}
		if p.Name == "" {
			report("name is required")
		}
		if len(p.Provenance) == 0 {
			report("provenance is required: name the published MIB or document each OID came from")
		}
		if p.Extends != "" && l.byID[p.Extends] == nil {
			report("extends unknown profile %q", p.Extends)
		}
		if p.ID != "generic" && p.Extends == "" {
			report("must extend another profile, so that standard MIBs still apply")
		}
		if p.Match.Probe != "" && !oidPattern.MatchString(p.Match.Probe) {
			report("probe %q is not an OID", p.Match.Probe)
		}
		for _, prefix := range p.Match.SysObjectID {
			if !oidPattern.MatchString(prefix) {
				report("sys_object_id %q is not an OID", prefix)
			}
		}
		ids := map[string]bool{}
		for _, s := range p.Entities {
			where := s.ID
			if s.ID == "" {
				report("an entity has no id")
				continue
			}
			if ids[s.ID] {
				report("entity id %q appears twice", s.ID)
			}
			ids[s.ID] = true
			if s.Kind == "" {
				report("%s: kind is required", where)
			}
			if s.Table == "" && len(s.Scalar) == 0 && s.Extend == "" && s.Builtin == "" {
				report("%s: needs a table or scalar OIDs", where)
			}
			for _, patterns := range s.ExcludeMatch {
				for _, pattern := range patterns {
					if _, err := regexp.Compile(pattern); err != nil {
						report("%s: exclude_match %q: %v", where, pattern, err)
					}
				}
			}
			for _, patterns := range s.RequireMatch {
				for _, pattern := range patterns {
					if _, err := regexp.Compile(pattern); err != nil {
						report("%s: require_match %q: %v", where, pattern, err)
					}
				}
			}
			if re, err := regexp.Compile(s.Pattern); err != nil || (s.Scalar["text"] != "" && re.NumSubexp() < 1) {
				report("%s: pattern %q must be a regular expression with a group for the number", where, s.Pattern)
			}
			if s.ToDBm && s.Unit != "dBm" {
				report("%s: to_dbm needs unit dBm", where)
			}
			if s.Table != "" && !oidPattern.MatchString(s.Table) {
				report("%s: table %q is not an OID", where, s.Table)
			}
			for field, oid := range s.Scalar {
				if !oidPattern.MatchString(oid) {
					report("%s: scalar %s %q is not an OID", where, field, oid)
				}
			}
			for code, def := range s.States {
				if !validLevels[def.Level] {
					report("%s: state %s has unknown level %q", where, code, def.Level)
				}
			}
			if len(s.States) > 0 && s.State == 0 && s.Scalar["state"] == "" {
				report("%s: states given but no state column", where)
			}
			if a := s.AddressJoin; a != nil && (!oidPattern.MatchString(a.Table) || a.PrefixParts < 1 || a.Attr == "") {
				report("%s: address_join needs a table, prefix_parts and attr", where)
			}
			for _, j := range s.Join {
				if j.KeyCol > 0 && j.IndexPart > 0 {
					report("%s: a join can't have both key_col and index_part", where)
				}
				if !oidPattern.MatchString(j.Table) {
					report("%s: join table %q is not an OID", where, j.Table)
				}
				if j.From == 0 {
					report("%s: join needs a from offset", where)
				}
			}
			if s.Scale < 0 {
				report("%s: scale can't be negative", where)
			}
		}
	}
	return errs
}

// Template fills {N}, {index} and {subtype} placeholders.
func fillTemplate(template, index string, cell func(int) string, attr func(string) string) string {
	var b strings.Builder
	for i := 0; i < len(template); i++ {
		if template[i] != '{' {
			b.WriteByte(template[i])
			continue
		}
		end := strings.IndexByte(template[i:], '}')
		if end < 0 {
			b.WriteString(template[i:])
			break
		}
		token := template[i+1 : i+end]
		// {7|2|index} uses the first alternative that has a value. A name stands for an attribute.
		for _, option := range strings.Split(token, "|") {
			value := ""
			if option == "index" {
				value = index
			} else if n, err := strconv.Atoi(option); err == nil {
				value = strings.TrimSpace(cell(n))
			} else if attr != nil {
				value = strings.TrimSpace(attr(option)) // {locale} is the row's locale attribute
			}
			if value != "" {
				b.WriteString(value)
				break
			}
		}
		i += end
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

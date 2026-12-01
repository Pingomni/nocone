package support

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/snmp"
)

// DeviceReport is one device as support needs to see it: what it is, how its polls go, and what each
// part of a poll gave. It carries the device's ID, which the errors name, and never its name, address,
// credentials, interface descriptions or the names of its readings.
type DeviceReport struct {
	ID          string `json:"id"`
	SysObjectID string `json:"sys_object_id"`
	Description string `json:"description"`
	Profile     string `json:"profile"`
	Vendor      string `json:"vendor"`
	Type        string `json:"type"`
	OS          string `json:"os,omitempty"`
	Version     string `json:"version,omitempty"`
	SNMPVersion string `json:"snmp_version"`
	// StandardPort is false when SNMP is asked on a port other than 161.
	StandardPort  bool   `json:"standard_port"`
	ByCollector   bool   `json:"by_remote_collector"`
	Status        string `json:"status"`
	StatusReason  string `json:"status_reason,omitempty"`
	InMaintenance bool   `json:"in_maintenance"`

	// Hardware is the model the chassis gives; empty means the device page shows none.
	Hardware string `json:"hardware"`
	// CPU is the load shown for the device as a whole; nil means the device page shows none.
	CPU *float64 `json:"cpu_percent"`
	// UptimeKnown is false when the device gave no uptime.
	UptimeKnown bool `json:"uptime_known"`

	Poll DevicePoll `json:"poll"`
	// Ping is the reachability measured beside SNMP.
	Ping  *DevicePing `json:"ping,omitempty"`
	Ports DevicePorts `json:"ports"`
	// PortTypes says what kinds of port the device has: the interface type it reports, whether it
	// says there's a connector, and the shape of the names, with anything site-specific left out.
	PortTypes []PortType `json:"port_types"`
	// PortList is every port in the device's own order, for devices with up to 128 of them: what
	// tells a real port from a logical one, with names reduced to their shape and MAC addresses to
	// which ports share one.
	PortList []PortLine `json:"port_list,omitempty"`
	// Readings counts what the device gives, by kind (and sensor type), never by name.
	Readings []DeviceReadings `json:"readings"`
	// Tables is what each table asked for gave on its latest try.
	Tables   DeviceTables `json:"tables"`
	Disabled []string     `json:"disabled_kinds,omitempty"`
	// Outages24h is how often it was found down in the last day.
	Outages24h int `json:"outages_24h"`
	// Errors is how many recorded errors name this device, by message, with how often each happened.
	Errors     map[string]int `json:"errors,omitempty"`
	OpenAlerts map[string]int `json:"open_alerts,omitempty"`
}

// DevicePoll is how the device's polls go.
type DevicePoll struct {
	IntervalS int `json:"interval_s"`
	// DeadlineMs is how long a poll may run before it must stop and store what it has.
	DeadlineMs int `json:"deadline_ms"`
	LastMs     int `json:"last_ms"`
	// LastAgoS is how long ago it was last polled; nil means never.
	LastAgoS *int `json:"last_ago_s"`
	// Late is true when it is more than three polls behind.
	Late bool `json:"late"`
	// PartsMs is how long each part of the latest poll took, the slowest first.
	PartsMs []PartTime `json:"parts_ms,omitempty"`
	// Tuning is what the poller had to fall back to for answers: smaller requests or no bulk reads.
	Tuning map[string]any `json:"snmp_tuning,omitempty"`
}

// PartTime is one part of a poll and how long it took.
type PartTime struct {
	Part string `json:"part"`
	Ms   int    `json:"ms"`
}

// DevicePing is what pinging the device found.
type DevicePing struct {
	LatencyMs *float64 `json:"latency_ms"`
	Loss      *float64 `json:"loss_percent"`
	JitterMs  *float64 `json:"jitter_ms"`
}

// DevicePorts counts the device's ports.
type DevicePorts struct {
	Total       int `json:"total"`
	Up          int `json:"up"`
	Down        int `json:"down"`
	AdminDown   int `json:"admin_down"`
	Ignored     int `json:"ignored"`
	WithTraffic int `json:"with_traffic"`
	WithErrors  int `json:"with_errors"`
	NoSpeed     int `json:"without_speed"`
	// Stale is how many weren't updated in the last three polls.
	Stale int `json:"stale"`
}

// PortType is the ports of a device that share a type, connector flag and shape of name.
type PortType struct {
	IfType    int  `json:"if_type"`
	Connector bool `json:"connector_present"`
	// Name is the port name with numbers replaced by N, such as "EthernetN/N". A name that isn't a
	// well-known kind of interface is given as "(custom name)", since people choose those.
	Name      string `json:"name_shape"`
	Count     int    `json:"count"`
	Up        int    `json:"up"`
	WithMAC   int    `json:"with_mac"`
	WithSpeed int    `json:"with_speed"`
	// SharedMAC is how many have a MAC address that another port of the device has too, as
	// sub-interfaces and members of a bundle do. OwnMAC have one nobody else has.
	SharedMAC int `json:"shared_mac"`
	OwnMAC    int `json:"own_mac"`
	// SpeedsMbps is the speeds seen, the commonest first, at most four.
	SpeedsMbps []int64 `json:"speeds_mbps,omitempty"`
}

// PortLine is one port without anything that names it.
type PortLine struct {
	Index  int    `json:"if_index"`
	IfType int    `json:"if_type"`
	Name   string `json:"name_shape"`
	// Descr says how the device's description relates to the name: "same as name", the text
	// around the name when it wraps it, or "other".
	Descr     string `json:"description_form"`
	HasAlias  bool   `json:"has_alias"`
	Connector bool   `json:"connector_present"`
	State     string `json:"state"`
	SpeedMbps int64  `json:"speed_mbps"`
	MTU       int    `json:"mtu"`
	// MAC is a letter for each distinct address on the device, so "a" twice means two ports share
	// one. MACBlock numbers the address blocks (the first five bytes), which hardware ports share.
	MAC      string `json:"mac,omitempty"`
	MACBlock int    `json:"mac_block,omitempty"`
	Traffic  bool   `json:"has_traffic"`
}

// DeviceReadings is the readings of one kind.
type DeviceReadings struct {
	Kind  string `json:"kind"`
	Type  string `json:"type,omitempty"`
	Count int    `json:"count"`
	// NoValue is how many give neither a number nor a state.
	NoValue int `json:"without_value"`
	// Stale is how many weren't seen in the last hour.
	Stale    int `json:"stale"`
	Ignored  int `json:"ignored"`
	Warning  int `json:"warning"`
	Critical int `json:"critical"`
}

// DeviceTables sorts the tables asked for by what they gave.
type DeviceTables struct {
	WithRows []TableRows   `json:"with_rows"`
	Empty    []string      `json:"empty"`
	Failed   []TableFailed `json:"failed"`
}

// TableRows is a table that gave rows.
type TableRows struct {
	Table string `json:"table"`
	Kind  string `json:"kind"`
	Rows  int    `json:"rows"`
}

// TableFailed is a table whose reading failed, and how.
type TableFailed struct {
	Table   string `json:"table"`
	Kind    string `json:"kind"`
	Failure string `json:"failure"`
}

type part struct {
	K string `json:"k"`
	N int    `json:"n"`
	E string `json:"e"`
	T int64  `json:"t"`
}

// Devices reports on every device, those with problems first.
func Devices(ctx context.Context, pool *pgxpool.Pool) ([]DeviceReport, error) {
	out := []DeviceReport{}
	byID := map[string]*DeviceReport{}
	err := db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT d.id::text, d.sys_object_id_seen, d.sys_descr, d.profile_id, d.vendor, d.device_type, d.snmp_version,
			       d.port, d.collector_site <> '', d.status, d.status_reason, COALESCE(d.maintenance_until > now(), false),
			       d.poll_interval_s, COALESCE(d.last_poll_ms, 0),
			       CASE WHEN d.last_polled_at IS NULL THEN NULL ELSE extract(epoch FROM now() - d.last_polled_at)::int END,
			       COALESCE(d.last_polled_at < now() - make_interval(secs => 3 * d.poll_interval_s + 60), false),
			       d.poll_timings, d.snmp_tuning, d.poll_parts, d.disabled_kinds,
			       d.latency_ms, d.ping_loss, d.ping_jitter_ms, d.cpu_percent, COALESCE(d.uptime_s, 0) > 0,
			       COALESCE((SELECT e.name FROM entities e WHERE e.device_id = d.id AND e.kind = 'inventory' AND e.attrs->>'class' = 'chassis' ORDER BY (e.attrs->>'parent' = '0') DESC, e.key LIMIT 1), ''),
			       (SELECT e.attrs FROM entities e WHERE e.device_id = d.id AND e.kind = 'inventory' AND e.attrs->>'class' = 'chassis' ORDER BY (e.attrs->>'parent' = '0') DESC, e.key LIMIT 1)
			FROM devices d ORDER BY d.created_at LIMIT 5000`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r DeviceReport
			var port int
			var timings, tuning, parts []byte
			var latency, loss, jitter *float64
			var chassisName string
			var chassisAttrs map[string]string
			if err := rows.Scan(&r.ID, &r.SysObjectID, &r.Description, &r.Profile, &r.Vendor, &r.Type, &r.SNMPVersion,
				&port, &r.ByCollector, &r.Status, &r.StatusReason, &r.InMaintenance,
				&r.Poll.IntervalS, &r.Poll.LastMs, &r.Poll.LastAgoS, &r.Poll.Late,
				&timings, &tuning, &parts, &r.Disabled, &latency, &loss, &jitter, &r.CPU, &r.UptimeKnown, &chassisName, &chassisAttrs); err != nil {
				return err
			}
			// Read before masking, which takes a four-part version for an address.
			r.OS, r.Version = device.Software(r.Description)
			r.Description = faults.Mask(r.Description)
			r.StatusReason = faults.Mask(r.StatusReason)
			r.StandardPort = port == 0 || port == 161
			if chassisAttrs != nil {
				r.Hardware = device.Hardware(r.Vendor, chassisName, chassisAttrs)
			}
			// The same rule as the poller: nine tenths of the interval, and at least ten seconds.
			r.Poll.DeadlineMs = max(r.Poll.IntervalS*900, 10_000)
			if r.SNMPVersion != "none" {
				var times map[string]any
				_ = json.Unmarshal(timings, &times)
				for name, v := range times {
					if ms, ok := v.(float64); ok && ms >= 1 && name != "" && !isCustom(name) {
						r.Poll.PartsMs = append(r.Poll.PartsMs, PartTime{Part: name, Ms: int(ms)})
					}
				}
				sort.Slice(r.Poll.PartsMs, func(i, j int) bool { return r.Poll.PartsMs[i].Ms > r.Poll.PartsMs[j].Ms })
				if len(r.Poll.PartsMs) > 15 {
					r.Poll.PartsMs = r.Poll.PartsMs[:15]
				}
				// Only a fallback is worth reporting: the defaults are stored too.
				var tune struct {
					NoBulk         bool `json:"no_bulk"`
					MaxRepetitions int  `json:"max_repetitions"`
				}
				if json.Unmarshal(tuning, &tune) == nil && (tune.NoBulk || (tune.MaxRepetitions > 0 && tune.MaxRepetitions < snmp.DefaultMaxRepetitions)) {
					r.Poll.Tuning = map[string]any{"no_bulk": tune.NoBulk, "max_repetitions": tune.MaxRepetitions}
				}
			}
			if latency != nil || loss != nil {
				r.Ping = &DevicePing{LatencyMs: latency, Loss: loss, JitterMs: jitter}
			}
			r.Tables = tablesOf(parts)
			r.Readings = []DeviceReadings{}
			r.PortTypes = []PortType{}
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			byID[out[i].ID] = &out[i]
		}

		portRows, err := tx.Query(ctx, `
			SELECT p.device_id::text, count(*), count(*) FILTER (WHERE p.admin_up AND p.oper_up),
			       count(*) FILTER (WHERE p.admin_up AND NOT p.oper_up), count(*) FILTER (WHERE NOT p.admin_up),
			       count(*) FILTER (WHERE p.ignored OR p.ignored_by_rule IS NOT NULL),
			       count(*) FILTER (WHERE COALESCE(p.in_bps, 0) + COALESCE(p.out_bps, 0) > 0),
			       count(*) FILTER (WHERE COALESCE(p.in_errors_rate, 0) + COALESCE(p.out_errors_rate, 0) > 0),
			       count(*) FILTER (WHERE COALESCE(p.speed_bps, 0) = 0),
			       count(*) FILTER (WHERE p.updated_at < now() - make_interval(secs => 3 * d.poll_interval_s + 60))
			FROM ports p JOIN devices d ON d.id = p.device_id GROUP BY 1`)
		if err != nil {
			return err
		}
		var id string
		var pc DevicePorts
		if _, err := pgx.ForEachRow(portRows, []any{&id, &pc.Total, &pc.Up, &pc.Down, &pc.AdminDown, &pc.Ignored, &pc.WithTraffic, &pc.WithErrors, &pc.NoSpeed, &pc.Stale}, func() error {
			if d := byID[id]; d != nil {
				d.Ports = pc
			}
			return nil
		}); err != nil {
			return err
		}

		if err := portLists(ctx, tx, byID); err != nil {
			return err
		}
		typeRows, err := tx.Query(ctx, `SELECT p.device_id::text, p.if_type, COALESCE(p.connector_present, false), p.name, p.admin_up AND p.oper_up, COALESCE(p.mac, '') <> '', COALESCE(p.speed_bps, 0) > 0,
			       COALESCE(p.mac, '') <> '' AND count(*) OVER (PARTITION BY p.device_id, p.mac) > 1, (COALESCE(p.speed_bps, 0) / 1000000)::bigint FROM ports p`)
		if err != nil {
			return err
		}
		type typeKey struct {
			id, shape string
			ifType    int
			connector bool
		}
		types := map[typeKey]*PortType{}
		var tk typeKey
		var name string
		var up, mac, speed, shared bool
		var mbps int64
		speeds := map[typeKey]map[int64]int{}
		if _, err := pgx.ForEachRow(typeRows, []any{&tk.id, &tk.ifType, &tk.connector, &name, &up, &mac, &speed, &shared, &mbps}, func() error {
			tk.shape = nameShape(name)
			pt := types[tk]
			if pt == nil {
				pt = &PortType{IfType: tk.ifType, Connector: tk.connector, Name: tk.shape}
				types[tk] = pt
			}
			pt.Count++
			if up {
				pt.Up++
			}
			if mac {
				pt.WithMAC++
				if shared {
					pt.SharedMAC++
				} else {
					pt.OwnMAC++
				}
			}
			if mbps > 0 {
				if speeds[tk] == nil {
					speeds[tk] = map[int64]int{}
				}
				speeds[tk][mbps]++
			}
			if speed {
				pt.WithSpeed++
			}
			return nil
		}); err != nil {
			return err
		}
		for k, pt := range types {
			for v := range speeds[k] {
				pt.SpeedsMbps = append(pt.SpeedsMbps, v)
			}
			seen := speeds[k]
			sort.Slice(pt.SpeedsMbps, func(a, b int) bool {
				if seen[pt.SpeedsMbps[a]] != seen[pt.SpeedsMbps[b]] {
					return seen[pt.SpeedsMbps[a]] > seen[pt.SpeedsMbps[b]]
				}
				return pt.SpeedsMbps[a] > pt.SpeedsMbps[b]
			})
			if len(pt.SpeedsMbps) > 4 {
				pt.SpeedsMbps = pt.SpeedsMbps[:4]
			}
			if d := byID[k.id]; d != nil {
				d.PortTypes = append(d.PortTypes, *pt)
			}
		}
		for i := range out {
			pts := out[i].PortTypes
			sort.Slice(pts, func(a, b int) bool {
				if pts[a].Count != pts[b].Count {
					return pts[a].Count > pts[b].Count
				}
				if pts[a].Name != pts[b].Name {
					return pts[a].Name < pts[b].Name
				}
				return pts[a].IfType < pts[b].IfType
			})
		}

		readRows, err := tx.Query(ctx, `
			SELECT e.device_id::text, e.kind, CASE WHEN e.kind = 'sensor' THEN COALESCE(e.attrs->>'type', '') ELSE '' END, count(*),
			       count(*) FILTER (WHERE e.value IS NULL AND COALESCE(e.state, '') = ''),
			       count(*) FILTER (WHERE e.last_seen < now() - interval '1 hour'),
			       count(*) FILTER (WHERE e.ignored),
			       count(*) FILTER (WHERE e.state = 'warning'), count(*) FILTER (WHERE e.state = 'critical')
			FROM entities e GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`)
		if err != nil {
			return err
		}
		var rd DeviceReadings
		if _, err := pgx.ForEachRow(readRows, []any{&id, &rd.Kind, &rd.Type, &rd.Count, &rd.NoValue, &rd.Stale, &rd.Ignored, &rd.Warning, &rd.Critical}, func() error {
			if d := byID[id]; d != nil {
				d.Readings = append(d.Readings, rd)
			}
			return nil
		}); err != nil {
			return err
		}

		outRows, err := tx.Query(ctx, `
			SELECT ev.device_id::text, count(*) FROM device_events ev
			WHERE ev.category = 'availability' AND ev.severity <> 'good' AND ev.message <> 'Device restarted'
			  AND ev.at > now() - interval '1 day' GROUP BY 1`)
		if err != nil {
			return err
		}
		var n int
		if _, err := pgx.ForEachRow(outRows, []any{&id, &n}, func() error {
			if d := byID[id]; d != nil {
				d.Outages24h = n
			}
			return nil
		}); err != nil {
			return err
		}

		alertRows, err := tx.Query(ctx, `SELECT a.device_id::text, a.severity, count(*) FROM alerts a WHERE a.state <> 'resolved' AND a.device_id IS NOT NULL GROUP BY 1, 2`)
		if err != nil {
			return err
		}
		var severity string
		if _, err := pgx.ForEachRow(alertRows, []any{&id, &severity, &n}, func() error {
			if d := byID[id]; d != nil {
				if d.OpenAlerts == nil {
					d.OpenAlerts = map[string]int{}
				}
				d.OpenAlerts[severity] = n
			}
			return nil
		}); err != nil {
			return err
		}

		// Recorded errors that name a device, still open or seen in the last week.
		faultRows, err := tx.Query(ctx, `
			SELECT f.detail, f.title, f.count FROM system_faults f
			WHERE f.detail LIKE '%"device"%' AND (f.resolved_at IS NULL OR f.last_seen > now() - interval '7 days')`)
		if err != nil {
			return err
		}
		var detail, title string
		_, err = pgx.ForEachRow(faultRows, []any{&detail, &title, &n}, func() error {
			var fields struct {
				Device string `json:"device"`
			}
			if json.Unmarshal([]byte(detail), &fields) != nil {
				return nil
			}
			if d := byID[fields.Device]; d != nil {
				if d.Errors == nil {
					d.Errors = map[string]int{}
				}
				d.Errors[faults.Mask(title)] += n
			}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return trouble(out[i]) > trouble(out[j]) })
	return out, nil
}

var (
	digits = regexp.MustCompile(`[0-9]+`)
	// Words that makers, not people, give interfaces. Anything else in a name is someone's choice.
	knownName = regexp.MustCompile(`(?i)^(((fast|gigabit|tengigabit|twentyfivegig|fortygigabit|hundredgig)?e(thernet)?|eth|ether|sfp|sfp-sfpplus|qsfp|qsfpplus|combo|ge-|xe-|et-|ae|irb|reth|fxp|em|me|vme|lo|loopback|vlan|vlanif|bdi?|bvi|tunnel|tun|gre|port-channel|po|bond|team|br|bridge|lag|trunk|management|mgmt|internal-data|internal-control|diagnostic|nlp_int_tap|null|virtual|serial|wan|lan|dmz|port|swp|ens|enp|eno|wlan|ppp|pppoe|veth|docker|cali|vnet|tap|vmk|vmnic|vswitch|fc|fcoe|cpu|stack|stackport|usb|console|aux|dialer|cellular|te|gi|fa|hu|fo|twe|mgmteth|bundle-ether|nve|vxlan|ssl|ipsec|l2tp|modem|npu|ha|fortilink)[-_ ./:N]*)+$`)
)

// nameShape is a port's name with what could identify the site taken out.
func nameShape(name string) string {
	shape := digits.ReplaceAllString(strings.TrimSpace(name), "N")
	if shape == "" {
		return "(no name)"
	}
	if len(shape) <= 40 && knownName.MatchString(shape) {
		return shape
	}
	return "(custom name)"
}

const maxPortList = 128

// portLists fills in the port listing of each device small enough to list.
func portLists(ctx context.Context, tx pgx.Tx, byID map[string]*DeviceReport) error {
	rows, err := tx.Query(ctx, `
		SELECT p.device_id::text, p.if_index, p.if_type, p.name, COALESCE(p.descr, ''), COALESCE(p.alias, '') <> '', COALESCE(p.connector_present, false),
		       CASE WHEN NOT p.admin_up THEN 'disabled' WHEN p.oper_up THEN 'up' ELSE 'down' END,
		       (COALESCE(p.speed_bps, 0) / 1000000)::bigint, COALESCE(p.mtu, 0), lower(COALESCE(p.mac, '')), COALESCE(p.in_bps, 0) + COALESCE(p.out_bps, 0) > 0
		FROM ports p WHERE (SELECT count(*) FROM ports q WHERE q.device_id = p.device_id) <= `+strconv.Itoa(maxPortList)+`
		ORDER BY p.device_id, p.if_index`)
	if err != nil {
		return err
	}
	macs, blocks := map[string]map[string]int{}, map[string]map[string]int{}
	var id, name, descr, mac string
	var line PortLine
	_, err = pgx.ForEachRow(rows, []any{&id, &line.Index, &line.IfType, &name, &descr, &line.HasAlias, &line.Connector, &line.State, &line.SpeedMbps, &line.MTU, &mac, &line.Traffic}, func() error {
		d := byID[id]
		if d == nil {
			return nil
		}
		l := line
		l.Name, l.Descr = nameShape(name), descrForm(name, descr)
		l.MAC, l.MACBlock = "", 0
		if mac != "" && strings.Trim(mac, "0:") != "" {
			if macs[id] == nil {
				macs[id], blocks[id] = map[string]int{}, map[string]int{}
			}
			n, ok := macs[id][mac]
			if !ok {
				n = len(macs[id])
				macs[id][mac] = n
			}
			l.MAC = macLabel(n)
			block := mac
			if i := strings.LastIndexAny(mac, ":-."); i > 0 {
				block = mac[:i]
			}
			b, ok := blocks[id][block]
			if !ok {
				b = len(blocks[id]) + 1
				blocks[id][block] = b
			}
			l.MACBlock = b
		}
		d.PortList = append(d.PortList, l)
		return nil
	})
	return err
}

// macLabel turns 0, 1, 2... into a, b, ... z, aa, ab...
func macLabel(n int) string {
	s := ""
	for {
		s = string(rune('a'+n%26)) + s
		n = n/26 - 1
		if n < 0 {
			return s
		}
	}
}

// descrForm says how a port's description relates to its name, keeping only the device's own
// wording around the name.
func descrForm(name, descr string) string {
	name, descr = strings.TrimSpace(name), strings.TrimSpace(descr)
	switch {
	case descr == "":
		return "none"
	case strings.EqualFold(name, descr):
		return "same as name"
	case name != "" && strings.Contains(strings.ToLower(descr), strings.ToLower(name)):
		i := strings.Index(strings.ToLower(descr), strings.ToLower(name))
		around := digits.ReplaceAllString(descr[:i]+"<name>"+descr[i+len(name):], "N")
		if len(around) > 70 {
			around = around[:70]
		}
		return around
	}
	if shape := nameShape(descr); shape != "(custom name)" {
		return "a different name: " + shape
	}
	return "other"
}

func isCustom(name string) bool { return len(name) > 7 && name[:7] == "custom-" }

// tablesOf sorts what the latest poll's tables gave. Tables last asked more than a week ago belong to
// a profile the device has left, and are left out.
func tablesOf(raw []byte) DeviceTables {
	t := DeviceTables{WithRows: []TableRows{}, Empty: []string{}, Failed: []TableFailed{}}
	var parts map[string]part
	if json.Unmarshal(raw, &parts) != nil {
		return t
	}
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
	for name, p := range parts {
		if p.T < cutoff || isCustom(name) {
			continue
		}
		switch {
		case p.E != "":
			t.Failed = append(t.Failed, TableFailed{Table: name, Kind: p.K, Failure: p.E})
		case p.N > 0:
			t.WithRows = append(t.WithRows, TableRows{Table: name, Kind: p.K, Rows: p.N})
		default:
			t.Empty = append(t.Empty, name)
		}
	}
	sort.Slice(t.WithRows, func(i, j int) bool { return t.WithRows[i].Table < t.WithRows[j].Table })
	sort.Strings(t.Empty)
	sort.Slice(t.Failed, func(i, j int) bool { return t.Failed[i].Table < t.Failed[j].Table })
	return t
}

// trouble ranks a device by how much is wrong with it, so the ones to look at come first.
func trouble(d DeviceReport) int {
	score := len(d.Errors)*10 + len(d.Tables.Failed)*3 + d.Outages24h*2
	if d.Status != "up" {
		score += 50
	}
	if d.Poll.Late {
		score += 40
	}
	if d.Poll.DeadlineMs > 0 && d.Poll.LastMs*10 > d.Poll.DeadlineMs*8 {
		score += 30
	}
	if d.Poll.Tuning != nil {
		score += 5
	}
	return score
}

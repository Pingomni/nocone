package problem

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Each tenant can turn checks off and move their limits. A check that's off finds nothing, so what it
// had open closes on the next scan. Limits not set use their defaults, which are what NOCOne used
// before they could be changed.

// Check is one automatic check, as listed in settings.
type Check struct {
	ID          string   `json:"id"`
	Group       string   `json:"group"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Kinds       []string `json:"-"`
	Prefix      string   `json:"-"` // Kinds starting with this belong to it too.
	Limits      []Limit  `json:"limits"`
}

// Limit is one number a check compares against.
type Limit struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Unit    string  `json:"unit"`
	Default float64 `json:"default"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
}

// Checks lists every check in the order settings shows them.
var Checks = []Check{
	{ID: "unreachable", Group: "Devices", Name: "Not responding", Description: "A device stops answering ping or SNMP.", Kinds: []string{"unreachable"}},
	{ID: "restarts", Group: "Devices", Name: "Keeps restarting", Description: "A device restarts several times in a day.", Kinds: []string{"restarts"},
		Limits: []Limit{{"restarts_per_day", "Restarts in 24 hours", "", 2, 1, 50}}},
	{ID: "unstable", Group: "Devices", Name: "Keeps dropping off", Description: "A device stops answering again and again.", Kinds: []string{"unstable"},
		Limits: []Limit{{"outages_6h", "Times in 6 hours", "", 3, 1, 100}}},
	{ID: "ping_loss", Group: "Devices", Name: "Losing pings", Description: "A device answers, but not every ping.", Kinds: []string{"ping_loss"},
		Limits: []Limit{{"ping_loss_warning", "Warning from", "%", 10, 1, 100}, {"ping_loss_serious", "Serious from", "%", 30, 1, 100}}},
	{ID: "cpu", Group: "Devices", Name: "CPU stays high", Description: "A device's CPU stays busy for 15 minutes.", Kinds: []string{"cpu"},
		Limits: []Limit{{"cpu_percent", "CPU from", "%", 90, 10, 100}}},
	{ID: "hardware", Group: "Devices", Name: "Hardware readings", Description: "A power supply, fan, temperature or other reading is critical.", Kinds: []string{"hardware"}},
	{ID: "hardware_log", Group: "Devices", Name: "Hardware faults in syslog", Description: "A device logs a failed power supply, fan or overheating.", Kinds: []string{"hardware_log"}},
	{ID: "alert_flap", Group: "Devices", Name: "Alerts that keep returning", Description: "One alert clears and fires again and again.", Kinds: []string{"alert_flap"}},

	{ID: "link_flap", Group: "Ports", Name: "Flapping ports", Description: "A port keeps going down and up.", Kinds: []string{"link_flap"},
		Limits: []Limit{{"flap_changes", "Changes in an hour", "", 4, 2, 100}}},
	{ID: "mass_ports_down", Group: "Ports", Name: "Many ports down together", Description: "Several ports on one device go down within 10 minutes.", Kinds: []string{"mass_ports_down"},
		Limits: []Limit{{"ports_down", "Ports", "", 5, 2, 500}}},
	{ID: "port_errors", Group: "Ports", Name: "Errors on ports", Description: "A port receives or sends damaged packets.", Kinds: []string{"port_errors"},
		Limits: []Limit{{"error_share", "Share of packets from", "%", 0.5, 0.01, 50}}},
	{ID: "port_discards", Group: "Ports", Name: "Discards on ports", Description: "A port drops packets, usually because it's congested.", Kinds: []string{"port_discards"},
		Limits: []Limit{{"discard_share", "Share of packets from", "%", 1, 0.01, 50}}},
	{ID: "saturated", Group: "Ports", Name: "Ports at full speed", Description: "A port's traffic is close to its speed.", Kinds: []string{"saturated"},
		Limits: []Limit{{"saturated_percent", "Use from", "%", 90, 10, 100}}},
	{ID: "optical_drop", Group: "Ports", Name: "Fibre signal weakening", Description: "Received light falls from what NOCOne first saw.", Kinds: []string{"optical_drop"},
		Limits: []Limit{{"optical_drop_db", "Drop from", "dB", 3, 0.5, 30}, {"optical_bad_db", "Serious from", "dB", 6, 0.5, 30}}},

	{ID: "traffic_drop", Group: "Traffic", Name: "Traffic falling", Description: "A device's or the network's traffic falls far below normal for the hour.", Kinds: []string{"traffic_drop", "network_traffic_drop"}},
	{ID: "devices_together", Group: "Traffic", Name: "Failures with one cause", Description: "Several devices or ports fail together, pointing to something they share.", Kinds: []string{"devices_together", "ports_many_devices"}},

	{ID: "l2_loop", Group: "Loops", Name: "Switching loops", Description: "Broadcast storms, MAC addresses jumping between ports, or a port cabled back to its own device.", Kinds: []string{"l2_loop", "l2_loop_network"},
		Limits: []Limit{{"storm_broadcast_pps", "Broadcast into a port from", "packets/s", 1000, 50, 1e6}, {"mac_moves", "MAC addresses moving port in 20 minutes", "", 10, 2, 10000}}},
	{ID: "l3_loop", Group: "Loops", Name: "Routing loops", Description: "Packets running out of hops on a router, or a path trace going round in circles.", Kinds: []string{"l3_loop", "l3_loop_network", "path_loop"}},

	{ID: "bgp_down", Group: "Routing", Name: "BGP peers down", Description: "An enabled BGP peer has no session.", Kinds: []string{"bgp_down"}},
	{ID: "routing_change", Group: "Routing", Name: "Routing table changes", Description: "Routes or BGP prefixes move far from their usual number, or the default route goes.", Kinds: []string{"routing_change"}},
	{ID: "routing_flap", Group: "Routing", Name: "Routing neighbours flapping", Description: "BGP, OSPF or IS-IS neighbours keep going up and down, from syslog.", Kinds: []string{"routing_flap"},
		Limits: []Limit{{"routing_flap_changes", "Changes per neighbour in an hour", "", 6, 2, 1000}}},
	{ID: "paths", Group: "Routing", Name: "Path monitor", Description: "A monitored path loses packets or stops reaching its target.", Prefix: "path_"},

	{ID: "login_failures", Group: "Security", Name: "Failed logins", Description: "Many failed logins to a device in 15 minutes, from syslog.", Kinds: []string{"login_failures"},
		Limits: []Limit{{"login_failures", "Warning from", "logins", 20, 2, 100000}, {"login_failures_serious", "Serious from", "logins", 200, 2, 100000}}},
	{ID: "address_stolen", Group: "Security", Name: "Addresses used by another device", Description: "A device's address shows up on a different MAC address.", Kinds: []string{"address_stolen"}},
	{ID: "arp_flap", Group: "Security", Name: "Addresses moving between devices", Description: "An address keeps moving between MAC addresses.", Kinds: []string{"arp_flap"}},
	{ID: "rogue_dhcp", Group: "Security", Name: "Rogue DHCP servers", Description: "A switch reports a DHCP server that shouldn't be there.", Kinds: []string{"rogue_dhcp"}},

	{ID: "ipam_full", Group: "Addresses", Name: "Subnets filling up", Description: "A subnet in the address plan is nearly out of addresses.", Kinds: []string{"ipam_full"}},
	{ID: "ipam_conflict", Group: "Addresses", Name: "Address conflicts", Description: "One address is used by two devices.", Kinds: []string{"ipam_conflict"}},
	{ID: "subscriber_drop", Group: "Addresses", Name: "DHCP leases changing suddenly", Description: "A server's DHCP leases move far from their usual number.", Kinds: []string{"subscriber_drop"}},
}

func init() {
	for i := range Checks {
		if Checks[i].Limits == nil {
			Checks[i].Limits = []Limit{} // a list, even if empty, for the API
		}
	}
}

// Settings is what a tenant changed.
type Settings struct {
	Disabled []string           `json:"disabled"`
	Limits   map[string]float64 `json:"limits"`
}

// Limits are the numbers checks compare against, with defaults for those not set.
type Limits map[string]float64

var defaults = func() map[string]float64 {
	out := map[string]float64{}
	for _, c := range Checks {
		for _, l := range c.Limits {
			out[l.Key] = l.Default
		}
	}
	return out
}()

// v is a limit's value.
func (l Limits) v(key string) float64 {
	if n, ok := l[key]; ok {
		return n
	}
	n, ok := defaults[key]
	if !ok {
		panic("unknown limit " + key)
	}
	return n
}

func checkOf(kind string) string {
	for _, c := range Checks {
		if slices.Contains(c.Kinds, kind) || (c.Prefix != "" && strings.HasPrefix(kind, c.Prefix)) {
			return c.ID
		}
	}
	return ""
}

// Validate checks that settings name real checks and limits within range, and drops limits left at
// their default, so a default changed later still applies.
func (s *Settings) Validate() error {
	known := map[string]Limit{}
	ids := map[string]bool{}
	for _, c := range Checks {
		ids[c.ID] = true
		for _, l := range c.Limits {
			known[l.Key] = l
		}
	}
	disabled := []string{}
	for _, id := range s.Disabled {
		if !ids[id] {
			return fmt.Errorf("there's no check called %q", id)
		}
		if !slices.Contains(disabled, id) {
			disabled = append(disabled, id)
		}
	}
	s.Disabled = disabled
	limits := map[string]float64{}
	for key, n := range s.Limits {
		l, ok := known[key]
		if !ok {
			return fmt.Errorf("there's no limit called %q", key)
		}
		if n < l.Min || n > l.Max {
			return fmt.Errorf("%s must be between %g and %g", strings.ToLower(l.Label), l.Min, l.Max)
		}
		if n != l.Default {
			limits[key] = n
		}
	}
	pairs := [][2]string{{"ping_loss_warning", "ping_loss_serious"}, {"optical_drop_db", "optical_bad_db"}, {"login_failures", "login_failures_serious"}}
	all := Limits(limits)
	for _, p := range pairs {
		if all.v(p[0]) > all.v(p[1]) {
			return fmt.Errorf("%s: the serious limit can't be below the warning one", known[p[0]].Label)
		}
	}
	s.Limits = limits
	return nil
}

// LoadSettings reads a tenant's settings; the transaction must be in that tenant.
func LoadSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT problem_settings FROM tenants WHERE id = current_setting('app.tenant_id')::uuid`).Scan(&raw); err != nil {
		return Settings{}, err
	}
	s := Settings{Disabled: []string{}, Limits: map[string]float64{}}
	if err := json.Unmarshal(raw, &s); err != nil {
		return Settings{}, err
	}
	if s.Disabled == nil {
		s.Disabled = []string{}
	}
	if s.Limits == nil {
		s.Limits = map[string]float64{}
	}
	return s, nil
}

// SaveSettings stores a tenant's settings after validating them.
func SaveSettings(ctx context.Context, tx pgx.Tx, s Settings) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tenants SET problem_settings = $1 WHERE id = current_setting('app.tenant_id')::uuid`, raw)
	return err
}

// apply drops what disabled checks found.
func (s Settings) apply(findings []Finding) []Finding {
	if len(s.Disabled) == 0 {
		return findings
	}
	return slices.DeleteFunc(findings, func(f Finding) bool { return slices.Contains(s.Disabled, checkOf(f.Kind)) })
}

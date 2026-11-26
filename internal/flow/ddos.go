package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// DDoS detection watches every destination in the flows as they arrive, before they're cut down to
// each minute's top conversations, so an attack from thousands of small sources is still seen whole.
// Once a minute each destination's packet and bit rates are compared with two things: the tenant's
// minimum size for an attack, and the destination's own usual traffic. A destination over both is
// under attack; the attack ends after three quiet minutes. Hosts are watched, and so are whole /24
// (IPv4) and /64 (IPv6) networks, which catches an attack spread thinly over many addresses.

const (
	ddosWindow = time.Minute
	// quietToEnd is how many minutes under the limits end an attack.
	quietToEnd = 3
	// warmup is how long a tenant with nothing learned yet only learns, so its busy servers aren't
	// taken for attacks the first time they're seen.
	warmup = 15 * time.Minute

	maxTargetsPerTenant = 50000
	maxSourcesPerTarget = 5000
	maxSourceEntries    = 500000
	maxPortsPerTarget   = 512
	maxBaselines        = 20000
	topListed           = 10
)

// Settings are a tenant's DDoS detection settings.
type Settings struct {
	Enabled  bool    `json:"enabled"`
	MinPPS   int     `json:"min_pps"`
	MinMbps  int     `json:"min_mbps"`
	Factor   float64 `json:"factor"`
	Networks string  `json:"networks"`
	// WatchPorts also looks for sudden surges on ports over SNMP, which needs no flows.
	WatchPorts bool `json:"watch_ports"`
	// MinSources is how many different outside addresses reaching one address in a minute count as
	// an attack, and MinSynPPS how many new connection attempts a second. 0 turns the rule off.
	MinSources int `json:"min_sources"`
	MinSynPPS  int `json:"min_syn_pps"`
	prefixes   []netip.Prefix
}

// DefaultSettings are used until a tenant changes them.
func DefaultSettings() Settings {
	return Settings{Enabled: true, MinPPS: 50000, MinMbps: 500, Factor: 4, WatchPorts: true, MinSources: 300, MinSynPPS: 2000}
}

// ParseNetworks reads one prefix (or address) a line, ignoring blank lines and # comments.
func ParseNetworks(text string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line == "" {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil {
			addr, aerr := netip.ParseAddr(line)
			if aerr != nil {
				return nil, fmt.Errorf("line %d: %q isn't a network such as 203.0.113.0/24", i+1, line)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		out = append(out, p.Masked())
		if len(out) > 1000 {
			return nil, fmt.Errorf("list at most 1000 networks")
		}
	}
	return out, nil
}

// outside says whether an address is not one of the tenant's own. With no networks listed, every
// address counts as outside.
func (s Settings) outside(addr netip.Addr) bool {
	for _, p := range s.prefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

func (s Settings) watches(addr netip.Addr) bool {
	if len(s.prefixes) == 0 {
		return true
	}
	for _, p := range s.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// target is a host (bits = its full length) or a network.
type target struct {
	addr netip.Addr
	bits int
}

func (t target) String() string {
	if t.bits == t.addr.BitLen() {
		return t.addr.String()
	}
	return netip.PrefixFrom(t.addr, t.bits).String()
}

func (t target) isHost() bool { return t.bits == t.addr.BitLen() }

func networkOf(addr netip.Addr) target {
	bits := 24
	if addr.Is6() {
		bits = 64
	}
	p, _ := addr.Prefix(bits)
	return target{p.Addr(), bits}
}

// window is one destination's traffic over the current minute. Details (sources, ports, routers)
// are kept only once the traffic is big enough to matter, which bounds memory on a busy network.
type window struct {
	packets, bytes, syn, udp, icmp, tcp uint64
	detailed                            bool
	detailPackets, moreSources          uint64
	sources                             map[netip.Addr]uint64
	srcPorts, dstPorts                  map[uint16]uint64
	devices                             map[string]uint64
	// sizes counts packets by size, in steps of 16 bytes, and flags by the TCP flags they carried.
	sizes map[uint16]uint64
	flags map[uint8]uint64
}

type usual struct {
	pps, bps float64
	// sources is how many different outside addresses usually reach it in a minute, and syn how
	// many connection attempts a second.
	sources, syn float64
	samples      int
	seen         time.Time
}

type attack struct {
	id                 string
	quiet              int
	peakPPS, peakBPS   float64
	sources            int
	vector             string
	usualPPS, usualBPS float64
	// signs are what gave the attack away when it was at its worst, and pattern what its packets
	// had in common then.
	signs   string
	pattern string
}

type tenantWatch struct {
	windows   map[target]*window
	usual     map[target]*usual
	attacks   map[target]*attack
	firstSeen time.Time
	learned   bool
}

// DDoS is the detector. Feed it records with Observe and call Evaluate once a minute.
type DDoS struct {
	pool *pgxpool.Pool
	// history is stored port traffic, to tell a surge from the port's usual level at this time
	// of day. Without it every surge is reported.
	history PortHistory
	// usual remembers, for a while, the ports found to be at their usual level, so that a
	// morning's rise isn't looked up again on every scan.
	usual map[string]time.Time

	mu            sync.Mutex
	tenants       map[string]*tenantWatch
	settings      map[string]Settings
	sourceEntries int
	loaded        bool
}

// NewDDoS creates a detector.
func NewDDoS(pool *pgxpool.Pool) *DDoS {
	return &DDoS{pool: pool, tenants: map[string]*tenantWatch{}, settings: map[string]Settings{}}
}

// PortHistory answers instant queries over stored port traffic, each result keyed by a label.
type PortHistory interface {
	QueryVector(ctx context.Context, query, label string) (map[string]float64, error)
}

// UseHistory lets the port check look at earlier days before calling a surge an attack.
func (d *DDoS) UseHistory(h PortHistory) { d.history = h }

const (
	// A surge isn't reported when, on usualNeeded of the last usualDays days, the port carried
	// at least usualShare of this level around the same time of day: from half an hour before
	// to an hour after. A network that fills up when the working day starts does that every
	// morning, and an attack doesn't keep office hours.
	usualDays   = 7
	usualNeeded = 3
	usualShare  = 0.6
	// usualFor is how long a port found at its usual level is left alone before it's looked up again.
	usualFor = 30 * time.Minute
)

type surge struct {
	port     string
	pps, bps float64
}

// usualLevel returns the surging ports that are only as busy as they usually are at this time.
// When the history can't be read, none are: an attack reported twice is better than one missed.
func (d *DDoS) usualLevel(ctx context.Context, surges []surge, now time.Time) []string {
	if d.usual == nil {
		d.usual = map[string]time.Time{}
	}
	for port, until := range d.usual {
		if now.After(until) {
			delete(d.usual, port)
		}
	}
	var ask []surge
	for _, s := range surges {
		if _, known := d.usual[s.port]; !known {
			ask = append(ask, s)
		}
	}
	if d.history != nil && len(ask) > 0 {
		ids := make([]string, len(ask))
		for i, s := range ask {
			ids[i] = s.port
		}
		match := strings.Join(ids, "|")
		similar := map[string]int{}
		for day := 1; day <= usualDays; day++ {
			// The 90 minutes that end an hour after this time of day, that many days ago.
			offset := day*24*60 - 60
			bps, err := d.history.QueryVector(ctx, fmt.Sprintf(`max_over_time((rate(nocone_port_in_octets_total{port=~"%s"}[5m]) * 8)[90m:1m] offset %dm)`, match, offset), "port")
			if err != nil {
				slog.Warn("read port history for the DDoS check", "error", err)
				similar = nil
				break
			}
			pps, err := d.history.QueryVector(ctx, fmt.Sprintf(`max_over_time(rate(nocone_port_in_packets_total{port=~"%s"}[5m])[90m:1m] offset %dm)`, match, offset), "port")
			if err != nil {
				slog.Warn("read port history for the DDoS check", "error", err)
				similar = nil
				break
			}
			for _, s := range ask {
				// Both, so that a flood of small packets on a port that is busy in bits still counts.
				if bps[s.port] >= usualShare*s.bps && pps[s.port] >= usualShare*s.pps {
					similar[s.port]++
				}
			}
		}
		for _, s := range ask {
			if similar[s.port] >= usualNeeded {
				d.usual[s.port] = now.Add(usualFor)
				slog.Info("a port's surge is its usual level at this time of day, and isn't reported", "port", s.port, "days", similar[s.port])
			}
		}
	}
	var out []string
	for _, s := range surges {
		if _, ok := d.usual[s.port]; ok {
			out = append(out, s.port)
		}
	}
	return out
}

func (d *DDoS) settingsOf(tenantID string) Settings {
	if s, ok := d.settings[tenantID]; ok {
		return s
	}
	return DefaultSettings()
}

func (d *DDoS) tenant(tenantID string, now time.Time) *tenantWatch {
	t, ok := d.tenants[tenantID]
	if !ok {
		t = &tenantWatch{windows: map[target]*window{}, usual: map[target]*usual{}, attacks: map[target]*attack{}, firstSeen: now}
		d.tenants[tenantID] = t
	}
	return t
}

// Observe counts a router's records for its tenant.
func (d *DDoS) Observe(tenantID, deviceID string, records []Record) {
	d.mu.Lock()
	defer d.mu.Unlock()
	settings := d.settingsOf(tenantID)
	if !settings.Enabled {
		return
	}
	t := d.tenant(tenantID, time.Now())
	// Details start once a destination has had a twentieth of an attack's packets this minute.
	detailFrom := uint64(settings.MinPPS) * uint64(ddosWindow/time.Second) / 20
	detailBytesFrom := uint64(settings.MinMbps) * 1000000 / 8 * uint64(ddosWindow/time.Second) / 20
	for _, r := range records {
		dst := r.Dst.Unmap()
		if !dst.IsValid() || !settings.watches(dst) {
			continue
		}
		for _, tg := range [2]target{{dst, dst.BitLen()}, networkOf(dst)} {
			w := t.windows[tg]
			if w == nil {
				if len(t.windows) >= maxTargetsPerTenant {
					continue
				}
				w = &window{}
				t.windows[tg] = w
			}
			w.packets = addCapped(w.packets, r.Packets)
			w.bytes = addCapped(w.bytes, r.Bytes)
			switch r.Protocol {
			case 6:
				w.tcp = addCapped(w.tcp, r.Packets)
				if r.TCPFlags&0x02 != 0 && r.TCPFlags&0x10 == 0 { // SYN without ACK
					w.syn = addCapped(w.syn, r.Packets)
				}
			case 17:
				w.udp = addCapped(w.udp, r.Packets)
			case 1, 58:
				w.icmp = addCapped(w.icmp, r.Packets)
			}
			// Who is reaching a single address is counted from its first packet, because many small
			// senders are a sign of attack long before they add up to much traffic. Only outside
			// addresses count: the tenant's own users reaching its own servers aren't an attack.
			if src := r.Src.Unmap(); tg.isHost() && settings.outside(src) {
				if w.sources == nil {
					w.sources = map[netip.Addr]uint64{}
				}
				if _, ok := w.sources[src]; ok || (len(w.sources) < maxSourcesPerTarget && d.sourceEntries < maxSourceEntries) {
					if !ok {
						d.sourceEntries++
					}
					w.sources[src] = addCapped(w.sources[src], r.Packets)
				} else {
					w.moreSources++
				}
			}
			busy := w.packets >= detailFrom || w.bytes >= detailBytesFrom || (settings.MinSources > 0 && len(w.sources) >= settings.MinSources/4) ||
				(settings.MinSynPPS > 0 && w.syn >= uint64(settings.MinSynPPS)*uint64(ddosWindow/time.Second)/4)
			if !w.detailed && busy {
				w.detailed = true
				w.srcPorts, w.dstPorts, w.devices = map[uint16]uint64{}, map[uint16]uint64{}, map[string]uint64{}
				w.sizes, w.flags = map[uint16]uint64{}, map[uint8]uint64{}
			}
			if !w.detailed {
				continue
			}
			w.detailPackets = addCapped(w.detailPackets, r.Packets)
			if r.Protocol == 6 || r.Protocol == 17 {
				countPort(w.srcPorts, r.SrcPort, r.Packets)
				countPort(w.dstPorts, r.DstPort, r.Packets)
			}
			if r.Packets > 0 {
				countPort(w.sizes, uint16(min(r.Bytes/r.Packets, 9000)/16), r.Packets)
			}
			if r.Protocol == 6 {
				if _, ok := w.flags[r.TCPFlags]; ok || len(w.flags) < 64 {
					w.flags[r.TCPFlags] = addCapped(w.flags[r.TCPFlags], r.Packets)
				}
			}
			if _, ok := w.devices[deviceID]; ok || len(w.devices) < 64 {
				w.devices[deviceID] = addCapped(w.devices[deviceID], r.Packets)
			}
		}
	}
}

func countPort(m map[uint16]uint64, port uint16, packets uint64) {
	if _, ok := m[port]; ok || len(m) < maxPortsPerTarget {
		m[port] = addCapped(m[port], packets)
	}
}

// amplifiers are UDP services whose answers are much bigger than the questions, so attackers send
// spoofed questions to many servers and the answers flood the victim from that source port.
var amplifiers = map[uint16]string{
	17: "QOTD", 19: "Chargen", 53: "DNS", 111: "Portmapper", 123: "NTP", 137: "NetBIOS", 161: "SNMP",
	389: "CLDAP", 520: "RIP", 1900: "SSDP", 3283: "ARD", 3478: "STUN", 3702: "WS-Discovery",
	5353: "mDNS", 10001: "Ubiquiti discovery", 11211: "Memcached", 37810: "DVR discovery",
}

// classify names the kind of attack from what makes up most of its packets.
func classify(w *window) string {
	if w.packets == 0 {
		return "Flood"
	}
	half := w.packets / 2
	if w.detailed && w.detailPackets > 0 {
		var bestPort uint16
		var best uint64
		for port, n := range w.srcPorts {
			if _, ok := amplifiers[port]; ok && n > best {
				bestPort, best = port, n
			}
		}
		if best > w.detailPackets/2 {
			return amplifiers[bestPort] + " amplification"
		}
	}
	switch {
	case w.syn > half:
		return "SYN flood"
	case w.udp > half:
		return "UDP flood"
	case w.icmp > half:
		return "ICMP flood"
	case w.tcp > half:
		return "TCP flood"
	}
	if len(w.sources) >= 100 {
		return "Flood from many sources"
	}
	return "Mixed flood"
}

// most returns the key that most of a count belongs to, if one holds at least four fifths of it.
func most[K comparable](m map[K]uint64, total uint64) (K, bool) {
	var best K
	var top uint64
	for k, n := range m {
		if n > top {
			best, top = k, n
		}
	}
	return best, total > 0 && top*5 >= total*4
}

var flagNames = []struct {
	bit  uint8
	name string
}{{0x02, "SYN"}, {0x10, "ACK"}, {0x04, "RST"}, {0x01, "FIN"}, {0x08, "PSH"}, {0x20, "URG"}}

// fingerprint says what most of an attack's packets have in common: the protocol, the TCP flags,
// a port they come from or go to, and their size. It names only what at least four fifths of the
// packets share, so each part is something a filter could match without catching much else.
func fingerprint(w *window) string {
	if !w.detailed || w.detailPackets == 0 {
		return ""
	}
	var parts []string
	protocol := ""
	switch {
	case w.udp*5 >= w.packets*4:
		protocol = "UDP"
	case w.tcp*5 >= w.packets*4:
		protocol = "TCP"
	case w.icmp*5 >= w.packets*4:
		protocol = "ICMP"
	}
	if protocol != "" {
		parts = append(parts, protocol)
	}
	if protocol == "TCP" {
		if flags, ok := most(w.flags, w.tcp); ok {
			var set []string
			for _, f := range flagNames {
				if flags&f.bit != 0 {
					set = append(set, f.name)
				}
			}
			switch {
			case len(set) == 0:
				parts = append(parts, "no flags set")
			case len(set) == 1:
				parts = append(parts, set[0]+" only")
			default:
				parts = append(parts, "flags "+strings.Join(set, "+"))
			}
		}
	}
	if protocol == "UDP" || protocol == "TCP" {
		if port, ok := most(w.srcPorts, w.detailPackets); ok {
			text := fmt.Sprintf("from port %d", port)
			if name, known := amplifiers[port]; known && protocol == "UDP" {
				text += " (" + name + ")"
			}
			if port == 0 {
				text = "fragments or no port"
			}
			parts = append(parts, text)
		}
		if port, ok := most(w.dstPorts, w.detailPackets); ok && port != 0 {
			parts = append(parts, fmt.Sprintf("to port %d", port))
		}
	}
	if size, ok := most(w.sizes, w.detailPackets); ok {
		parts = append(parts, fmt.Sprintf("packets of about %d bytes", int(size)*16+8))
	}
	return strings.Join(parts, ", ")
}

// Ranked is one entry of a top list.
type Ranked struct {
	Key     string `json:"key"`
	Packets uint64 `json:"packets"`
}

func topOf[K comparable](m map[K]uint64, name func(K) string) []Ranked {
	out := make([]Ranked, 0, len(m))
	for k, n := range m {
		out = append(out, Ranked{name(k), n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Packets > out[j].Packets })
	if len(out) > topListed {
		out = out[:topListed]
	}
	return out
}

func biggest(m map[string]uint64) string {
	best, id := uint64(0), ""
	for k, n := range m {
		if n > best || (n == best && k < id) {
			best, id = n, k
		}
	}
	return id
}

// Rate formats a rate the way people read them: 1.8 Mpps, 4.2 Gbps.
func Rate(v float64, unit string) string {
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.1f G%s", v/1e9, unit)
	case v >= 1e6:
		return fmt.Sprintf("%.1f M%s", v/1e6, unit)
	case v >= 1e3:
		return fmt.Sprintf("%.0f k%s", v/1e3, unit)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}

func summary(tg target, vector string, pps, bps float64, sources int, more bool, u *usual) string {
	s := fmt.Sprintf("Possible DDoS on %s: %s, %s, %s", tg, vector, Rate(pps, "pps"), Rate(bps, "bps"))
	if sources > 0 {
		plus := ""
		if more {
			plus = "+"
		}
		s += fmt.Sprintf(" from %d%s sources", sources, plus)
	}
	if u != nil && u.samples > 0 {
		s += fmt.Sprintf(" (usually %s)", Rate(u.pps, "pps"))
	}
	return s
}

// Run evaluates once a minute until ctx ends.
func (d *DDoS) Run(ctx context.Context) {
	ticker := time.NewTicker(ddosWindow)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := d.Evaluate(ctx, now); err != nil && ctx.Err() == nil {
				slog.Error("ddos detection", "error", err)
			}
		}
	}
}

// Evaluate judges the minute that just ended, records attacks, and checks ports for floods.
func (d *DDoS) Evaluate(ctx context.Context, now time.Time) error {
	if err := d.load(ctx); err != nil {
		return err
	}
	if err := d.refreshSettings(ctx); err != nil {
		return err
	}
	d.mu.Lock()
	type finished struct {
		tenantID string
		tenant   *tenantWatch
		windows  map[target]*window
	}
	var work []finished
	for id, t := range d.tenants {
		work = append(work, finished{id, t, t.windows})
		t.windows = map[target]*window{}
	}
	d.sourceEntries = 0
	d.mu.Unlock()

	var firstErr error
	for _, f := range work {
		if err := d.judge(ctx, f.tenantID, f.tenant, f.windows, now); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := d.scanPorts(ctx, now); err != nil && firstErr == nil {
		firstErr = err
	}
	if now.Minute()%10 == 0 {
		if err := d.saveBaselines(ctx, now); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type change struct {
	tg     target
	w      *window
	pps    float64
	bps    float64
	signs  []string
	usual  *usual
	attack *attack
	start  bool
	end    bool
}

func (d *DDoS) judge(ctx context.Context, tenantID string, t *tenantWatch, windows map[target]*window, now time.Time) error {
	d.mu.Lock()
	settings := d.settingsOf(tenantID)
	seconds := ddosWindow.Seconds()
	minBPS := float64(settings.MinMbps) * 1e6
	learning := !t.learned && now.Sub(t.firstSeen) < warmup
	// over judges one destination's minute by three signs, each needing its own minimum and, once
	// the destination is known, a multiple of what is usual for it: sheer traffic, how many different
	// outside addresses are reaching it, and how many new connections they are trying to open.
	over := func(tg target, w *window) (bool, measure) {
		m := measure{pps: float64(w.packets) / seconds, bps: float64(w.bytes) * 8 / seconds, syn: float64(w.syn) / seconds}
		if tg.isHost() {
			m.sources = float64(len(w.sources))
		}
		if !settings.Enabled {
			return false, m
		}
		u := t.usual[tg]
		known := u != nil && u.samples > 0
		multiple := func(now, before float64) bool { return !known || now >= settings.Factor*before }
		if (m.pps >= float64(settings.MinPPS) && multiple(m.pps, u.ppsOr0())) || (m.bps >= minBPS && multiple(m.bps, u.bpsOr0())) {
			m.signs = append(m.signs, "traffic far above usual")
		}
		if settings.MinSources > 0 && m.sources >= float64(settings.MinSources) && multiple(m.sources, u.sourcesOr0()) {
			text := fmt.Sprintf("%.0f different outside addresses in a minute", m.sources)
			if known {
				text += fmt.Sprintf(", usually %.0f", u.sources)
			}
			m.signs = append(m.signs, text)
		}
		if settings.MinSynPPS > 0 && m.syn >= float64(settings.MinSynPPS) && multiple(m.syn, u.synOr0()) {
			text := Rate(m.syn, "new connections a second")
			if known {
				text += ", usually " + Rate(u.syn, "")
			}
			m.signs = append(m.signs, strings.TrimSpace(text))
		}
		return !learning && len(m.signs) > 0, m
	}
	var changes []change
	attackedNetworks := map[target]bool{}
	// Hosts first, so a network is only reported when no single host in it explains the traffic.
	keys := make([]target, 0, len(windows))
	for tg := range windows {
		keys = append(keys, tg)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].isHost() && !keys[j].isHost() })
	for _, tg := range keys {
		w := windows[tg]
		hit, m := over(tg, w)
		pps, bps := m.pps, m.bps
		suppressed := !tg.isHost() && attackedNetworks[tg]
		if suppressed {
			hit = false
		}
		a := t.attacks[tg]
		switch {
		case hit:
			if tg.isHost() {
				attackedNetworks[networkOf(tg.addr)] = true
			}
			if a == nil {
				a = &attack{}
				if u := t.usual[tg]; u != nil {
					a.usualPPS, a.usualBPS = u.pps, u.bps
				}
				t.attacks[tg] = a
				changes = append(changes, change{tg: tg, w: w, pps: pps, bps: bps, signs: m.signs, usual: t.usual[tg], attack: a, start: true})
			} else {
				a.quiet = 0
				changes = append(changes, change{tg: tg, w: w, pps: pps, bps: bps, signs: m.signs, usual: t.usual[tg], attack: a})
			}
		case a != nil:
			a.quiet++
			if a.quiet >= quietToEnd {
				delete(t.attacks, tg)
				changes = append(changes, change{tg: tg, attack: a, end: true})
			}
		case !suppressed:
			learn(t, tg, m, settings, now)
		}
	}
	// An attack whose traffic stopped altogether has no window this minute.
	for tg, a := range t.attacks {
		if _, ok := windows[tg]; !ok {
			a.quiet++
			if a.quiet >= quietToEnd {
				delete(t.attacks, tg)
				changes = append(changes, change{tg: tg, attack: a, end: true})
			}
		}
	}
	for tg, u := range t.usual {
		if now.Sub(u.seen) > 7*24*time.Hour {
			delete(t.usual, tg)
		}
	}
	if !learning {
		t.learned = true
	}
	d.mu.Unlock()
	if len(changes) == 0 {
		return nil
	}
	return db.InTenant(ctx, d.pool, tenantID, func(tx pgx.Tx) error {
		for _, c := range changes {
			if err := record(ctx, tx, c, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// learn updates a destination's usual traffic. Only destinations busy enough for it to matter are
// remembered: for the rest, traffic over the minimum is many times their usual anyway.
func learn(t *tenantWatch, tg target, m measure, s Settings, now time.Time) {
	u := t.usual[tg]
	if u == nil {
		near := m.pps*s.Factor >= float64(s.MinPPS) || m.bps*s.Factor >= float64(s.MinMbps)*1e6 ||
			(s.MinSources > 0 && m.sources*s.Factor >= float64(s.MinSources)) || (s.MinSynPPS > 0 && m.syn*s.Factor >= float64(s.MinSynPPS))
		if !near || len(t.usual) >= maxBaselines {
			return
		}
		u = &usual{}
		t.usual[tg] = u
	}
	weight := max(0.05, 1/float64(u.samples+1))
	u.pps += weight * (m.pps - u.pps)
	u.bps += weight * (m.bps - u.bps)
	u.sources += weight * (m.sources - u.sources)
	u.syn += weight * (m.syn - u.syn)
	u.samples++
	u.seen = now
}

// measure is one destination's minute, and the signs of attack found in it.
type measure struct {
	pps, bps, syn, sources float64
	signs                  []string
}

func (u *usual) ppsOr0() float64 {
	if u == nil {
		return 0
	}
	return u.pps
}

func (u *usual) bpsOr0() float64 {
	if u == nil {
		return 0
	}
	return u.bps
}

func (u *usual) sourcesOr0() float64 {
	if u == nil {
		return 0
	}
	return u.sources
}

func (u *usual) synOr0() float64 {
	if u == nil {
		return 0
	}
	return u.syn
}

func record(ctx context.Context, tx pgx.Tx, c change, now time.Time) error {
	a := c.attack
	if c.end {
		if a.id == "" {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE ddos_events SET ended_at = $2 WHERE id = $1 AND ended_at IS NULL`, a.id, now)
		return err
	}
	w := c.w
	sources := len(w.sources)
	vector := classify(w)
	if c.start || c.pps > a.peakPPS {
		a.vector = vector
		if len(c.signs) > 0 {
			a.signs = strings.Join(c.signs, "; ")
		}
		if pattern := fingerprint(w); pattern != "" {
			a.pattern = pattern
		}
	}
	a.peakPPS, a.peakBPS = max(a.peakPPS, c.pps), max(a.peakBPS, c.bps)
	a.sources = max(a.sources, sources)
	text := summary(c.tg, a.vector, a.peakPPS, a.peakBPS, a.sources, w.moreSources > 0, c.usual)
	if a.signs != "" {
		text += ". Signs: " + a.signs
	}
	if a.pattern != "" {
		text += ". Pattern: " + a.pattern
	}
	topSources, _ := json.Marshal(topOf(w.sources, netip.Addr.String))
	ports := w.srcPorts
	if !strings.HasSuffix(a.vector, "amplification") {
		ports = w.dstPorts
	}
	topPorts, _ := json.Marshal(topOf(ports, func(p uint16) string { return fmt.Sprint(p) }))
	protocols, _ := json.Marshal(map[string]uint64{"tcp": w.tcp, "udp": w.udp, "icmp": w.icmp, "syn": w.syn, "total": w.packets})
	device := biggest(w.devices)
	if a.id == "" {
		return tx.QueryRow(ctx, `
			INSERT INTO ddos_events (tenant_id, device_id, source, target, vector, summary, started_at, last_seen_at, peak_pps, peak_bps, usual_pps, usual_bps, sources, top_sources, top_ports, protocols, signs, fingerprint)
			VALUES (current_setting('app.tenant_id')::uuid, NULLIF($1, '')::uuid, 'flow', $2, $3, $4, $5, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id::text`,
			device, c.tg.String(), a.vector, text, now.Add(-ddosWindow), a.peakPPS, a.peakBPS, a.usualPPS, a.usualBPS, a.sources, topSources, topPorts, protocols, a.signs, a.pattern).Scan(&a.id)
	}
	_, err := tx.Exec(ctx, `
		UPDATE ddos_events SET last_seen_at = $2, vector = $3, summary = $4, peak_pps = $5, peak_bps = $6, sources = $7, signs = $13, fingerprint = $14,
			top_sources = CASE WHEN $8 THEN $9 ELSE top_sources END, top_ports = CASE WHEN $8 THEN $10 ELSE top_ports END,
			protocols = CASE WHEN $8 THEN $11 ELSE protocols END, device_id = COALESCE(device_id, NULLIF($12, '')::uuid)
		WHERE id = $1`,
		a.id, now, a.vector, text, a.peakPPS, a.peakBPS, a.sources, c.pps >= a.peakPPS, topSources, topPorts, protocols, device, a.signs, a.pattern)
	return err
}

// load closes attacks left open by an earlier run (they reopen if still going) and reads the
// usual traffic remembered for busy destinations.
func (d *DDoS) load(ctx context.Context) error {
	d.mu.Lock()
	loaded := d.loaded
	d.mu.Unlock()
	if loaded {
		return nil
	}
	type row struct {
		tenantID, target string
		u                usual
	}
	var rows []row
	err := db.AsSystem(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE ddos_events SET ended_at = last_seen_at WHERE source = 'flow' AND ended_at IS NULL`); err != nil {
			return err
		}
		r, err := tx.Query(ctx, `SELECT tenant_id::text, target, pps, bps, samples, updated_at, sources, syn_pps FROM ddos_baselines WHERE updated_at > now() - interval '7 days'`)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var x row
			if err := r.Scan(&x.tenantID, &x.target, &x.u.pps, &x.u.bps, &x.u.samples, &x.u.seen, &x.u.sources, &x.u.syn); err != nil {
				return err
			}
			rows = append(rows, x)
		}
		return r.Err()
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	for _, x := range rows {
		p, err := netip.ParsePrefix(x.target)
		if err != nil {
			addr, aerr := netip.ParseAddr(x.target)
			if aerr != nil {
				continue
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		t := d.tenant(x.tenantID, now)
		t.learned = true
		u := x.u
		t.usual[target{p.Addr(), p.Bits()}] = &u
	}
	d.loaded = true
	return nil
}

func (d *DDoS) saveBaselines(ctx context.Context, now time.Time) error {
	d.mu.Lock()
	byTenant := map[string]map[string]usual{}
	for id, t := range d.tenants {
		if len(t.usual) == 0 {
			continue
		}
		m := map[string]usual{}
		for tg, u := range t.usual {
			if u.samples >= 5 {
				m[tg.String()] = *u
			}
		}
		byTenant[id] = m
	}
	d.mu.Unlock()
	var firstErr error
	for tenantID, m := range byTenant {
		err := db.InTenant(ctx, d.pool, tenantID, func(tx pgx.Tx) error {
			batch := &pgx.Batch{}
			for tg, u := range m {
				batch.Queue(`INSERT INTO ddos_baselines (tenant_id, target, pps, bps, samples, updated_at, sources, syn_pps)
					VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5, $6, $7)
					ON CONFLICT (tenant_id, target) DO UPDATE SET pps = $2, bps = $3, samples = $4, updated_at = $5, sources = $6, syn_pps = $7`, tg, u.pps, u.bps, u.samples, u.seen, u.sources, u.syn)
			}
			batch.Queue(`DELETE FROM ddos_baselines WHERE updated_at < $1`, now.Add(-7*24*time.Hour))
			return tx.SendBatch(ctx, batch).Close()
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (d *DDoS) refreshSettings(ctx context.Context) error {
	settings := map[string]Settings{}
	err := db.AsSystem(ctx, d.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id::text, enabled, min_pps, min_mbps, factor, networks, min_sources, min_syn_pps FROM ddos_settings`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var s Settings
			if err := rows.Scan(&id, &s.Enabled, &s.MinPPS, &s.MinMbps, &s.Factor, &s.Networks, &s.MinSources, &s.MinSynPPS); err != nil {
				return err
			}
			s.prefixes, _ = ParseNetworks(s.Networks)
			settings[id] = s
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.settings = settings
	d.mu.Unlock()
	return nil
}

// scanPorts reports ports whose incoming packets or traffic are far above their usual level and
// over the tenant's minimum: an attack seen by SNMP, where there are no flows to name the target.
func (d *DDoS) scanPorts(ctx context.Context, now time.Time) error {
	return db.AsSystem(ctx, d.pool, func(tx pgx.Tx) error {
		// jumped: far above the last minutes' level and over the tenant's minimum. shifted: the average
		// packet size moved by a quarter, as it does when a flood of small or large packets joins the
		// usual mix; a jump of twice the factor needs no such sign. A sub-interface isn't reported
		// when its own port is, since they carry the same traffic.
		hits := `
			WITH s AS (
				SELECT t.id AS tenant_id, COALESCE(x.enabled, true) AND COALESCE(x.watch_ports, true) AS enabled, COALESCE(x.min_pps, $2) AS min_pps,
					COALESCE(x.min_mbps, $3) AS min_mbps, COALESCE(x.factor, $4) AS factor
				FROM tenants t LEFT JOIN ddos_settings x ON x.tenant_id = t.id WHERE t.suspended_at IS NULL
			), live AS (
				SELECT p.id AS port_id, p.tenant_id, p.device_id, p.name, p.in_pps, p.in_bps, p.pps_recent, p.bps_recent, s.factor,
					COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host) || ' port ' || p.name AS target,
					(p.in_pps >= s.min_pps AND p.in_pps >= s.factor * p.pps_recent) OR (p.in_bps >= s.min_mbps * 1e6 AND p.in_bps >= s.factor * p.bps_recent) AS jumped,
					p.in_pps >= 2 * s.factor * p.pps_recent OR p.in_bps >= 2 * s.factor * p.bps_recent
						OR (p.in_pps > 0 AND p.pps_recent > 0 AND p.bps_recent > 0
							AND abs(p.in_bps / p.in_pps - p.bps_recent / p.pps_recent) >= 0.25 * (p.bps_recent / p.pps_recent)) AS shifted,
					p.in_pps >= 2 * p.pps_recent + 1000 OR p.in_bps >= 2 * p.bps_recent + 1000000 AS still_high
				FROM ports p JOIN devices d ON d.id = p.device_id JOIN s ON s.tenant_id = p.tenant_id
				WHERE s.enabled AND d.status = 'up' AND NOT p.ignored AND p.updated_at > $1::timestamptz - interval '10 minutes'
				  AND (d.maintenance_until IS NULL OR d.maintenance_until <= $1)
				  AND p.recent_samples >= 20 AND p.recent_skips BETWEEN 1 AND 30 AND p.pps_recent > 0
			), hit AS (
				SELECT l.* FROM live l
				WHERE l.jumped AND l.shifted AND NOT EXISTS (
					SELECT 1 FROM live parent WHERE parent.device_id = l.device_id AND parent.port_id <> l.port_id
					  AND parent.jumped AND parent.shifted AND l.name LIKE parent.name || '.%')
			)`
		args := []any{now, DefaultSettings().MinPPS, DefaultSettings().MinMbps, DefaultSettings().Factor}
		// The ports that would be reported now, to look at their history first.
		rows, err := tx.Query(ctx, hits+`
			SELECT h.port_id::text, h.in_pps, h.in_bps FROM hit h
			WHERE NOT EXISTS (SELECT 1 FROM ddos_events e WHERE e.port_id = h.port_id AND e.ended_at IS NULL AND e.source = 'snmp')`, args...)
		if err != nil {
			return err
		}
		surges, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (surge, error) {
			var s surge
			return s, row.Scan(&s.port, &s.pps, &s.bps)
		})
		if err != nil {
			return err
		}
		usual := d.usualLevel(ctx, surges, now)
		if usual == nil {
			usual = []string{}
		}
		_, err = tx.Exec(ctx, hits+`, seen AS (
				-- Once reported, a jump stays reported while the port is well above where it was.
				UPDATE ddos_events e SET last_seen_at = $1, peak_pps = GREATEST(e.peak_pps, l.in_pps), peak_bps = GREATEST(e.peak_bps, l.in_bps)
				FROM live l WHERE e.port_id = l.port_id AND e.ended_at IS NULL AND e.source = 'snmp' AND l.still_high
				RETURNING e.port_id
			)
			INSERT INTO ddos_events (tenant_id, device_id, port_id, source, target, vector, summary, started_at, last_seen_at, peak_pps, peak_bps, usual_pps, usual_bps)
			SELECT h.tenant_id, h.device_id, h.port_id, 'snmp', h.target, 'Sudden surge on a port', '', $1, $1, h.in_pps, h.in_bps, h.pps_recent, h.bps_recent
			FROM hit h WHERE h.port_id NOT IN (SELECT port_id FROM seen) AND h.port_id::text <> ALL($5::text[])
			ON CONFLICT (port_id) WHERE ended_at IS NULL AND source = 'snmp' DO NOTHING`,
			append(args, usual)...)
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id::text, target, peak_pps, peak_bps, usual_pps FROM ddos_events WHERE source = 'snmp' AND ended_at IS NULL`)
		if err != nil {
			return err
		}
		type text struct{ id, summary string }
		var texts []text
		for rows.Next() {
			var id, tg string
			var pps, bps, usualPPS float64
			if err := rows.Scan(&id, &tg, &pps, &bps, &usualPPS); err != nil {
				rows.Close()
				return err
			}
			s := fmt.Sprintf("Possible DDoS on %s: incoming traffic jumped to %s, %s", tg, Rate(pps, "pps"), Rate(bps, "bps"))
			if usualPPS > 0 {
				s += fmt.Sprintf(" from %s minutes before", Rate(usualPPS, "pps"))
			}
			texts = append(texts, text{id, s})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range texts {
			if _, err := tx.Exec(ctx, `UPDATE ddos_events SET summary = $2 WHERE id = $1`, t.id, t.summary); err != nil {
				return err
			}
		}
		// A port quiet for three minutes, or two of its polls if it's polled less often, is over it.
		_, err = tx.Exec(ctx, `
			UPDATE ddos_events e SET ended_at = e.last_seen_at
			FROM ports p JOIN devices d ON d.id = p.device_id
			WHERE e.source = 'snmp' AND e.ended_at IS NULL AND p.id = e.port_id
			  AND e.last_seen_at < $1::timestamptz - GREATEST(interval '3 minutes', make_interval(secs => 2 * d.poll_interval_s + 30))`, now)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE ddos_events SET ended_at = last_seen_at WHERE source = 'snmp' AND ended_at IS NULL AND port_id IS NULL`)
		return err
	})
}

// Event is one attack as people see it.
type Event struct {
	ID         string          `json:"id"`
	DeviceID   string          `json:"device_id"`
	DeviceName string          `json:"device_name"`
	Source     string          `json:"source"`
	Target     string          `json:"target"`
	Vector     string          `json:"vector"`
	Summary    string          `json:"summary"`
	StartedAt  time.Time       `json:"started_at"`
	LastSeenAt time.Time       `json:"last_seen_at"`
	EndedAt    *time.Time      `json:"ended_at"`
	PeakPPS    float64         `json:"peak_pps"`
	PeakBPS    float64         `json:"peak_bps"`
	UsualPPS   float64         `json:"usual_pps"`
	UsualBPS   float64         `json:"usual_bps"`
	Sources    int             `json:"sources"`
	TopSources json.RawMessage `json:"top_sources"`
	TopPorts   json.RawMessage `json:"top_ports"`
	Protocols  json.RawMessage `json:"protocols"`
	Signs      string          `json:"signs"`
	// Fingerprint is what most of the attack's packets have in common.
	Fingerprint string `json:"fingerprint"`
	// Client is the customer the target belongs to in the address plan, if any.
	Client string `json:"client"`
}

// Events lists a tenant's attacks: those going on first, then the most recent, back to since.
func Events(ctx context.Context, tx pgx.Tx, since time.Time, limit int) ([]Event, error) {
	rows, err := tx.Query(ctx, `
		SELECT e.id::text, COALESCE(e.device_id::text, ''), COALESCE(NULLIF(d.display_name, ''), NULLIF(d.sys_name, ''), d.host, ''),
			e.source, e.target, e.vector, e.summary, e.started_at, e.last_seen_at, e.ended_at, e.peak_pps, e.peak_bps,
			e.usual_pps, e.usual_bps, e.sources, e.top_sources, e.top_ports, e.protocols, e.signs, e.fingerprint, COALESCE(client_of_address(e.target), '')
		FROM ddos_events e LEFT JOIN devices d ON d.id = e.device_id
		WHERE e.ended_at IS NULL OR e.started_at >= $1
		ORDER BY e.ended_at IS NULL DESC, e.started_at DESC LIMIT $2`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Source, &e.Target, &e.Vector, &e.Summary, &e.StartedAt, &e.LastSeenAt, &e.EndedAt,
			&e.PeakPPS, &e.PeakBPS, &e.UsualPPS, &e.UsualBPS, &e.Sources, &e.TopSources, &e.TopPorts, &e.Protocols, &e.Signs, &e.Fingerprint, &e.Client); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LoadSettings reads a tenant's settings, or the defaults.
func LoadSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	s := DefaultSettings()
	err := tx.QueryRow(ctx, `SELECT enabled, min_pps, min_mbps, factor, networks, watch_ports, min_sources, min_syn_pps FROM ddos_settings`).Scan(&s.Enabled, &s.MinPPS, &s.MinMbps, &s.Factor, &s.Networks, &s.WatchPorts, &s.MinSources, &s.MinSynPPS)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	return s, err
}

// SaveSettings stores a tenant's settings after checking them.
func SaveSettings(ctx context.Context, tx pgx.Tx, s Settings) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO ddos_settings (tenant_id, enabled, min_pps, min_mbps, factor, networks, watch_ports, min_sources, min_syn_pps, updated_at)
		VALUES (current_setting('app.tenant_id')::uuid, $1, $2, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (tenant_id) DO UPDATE SET enabled = $1, min_pps = $2, min_mbps = $3, factor = $4, networks = $5, watch_ports = $6, min_sources = $7, min_syn_pps = $8, updated_at = now()`,
		s.Enabled, s.MinPPS, s.MinMbps, s.Factor, s.Networks, s.WatchPorts, s.MinSources, s.MinSynPPS)
	return err
}

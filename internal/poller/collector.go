package poller

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/snmp"
)

// Target is a device to collect from, with its credentials already readable.
type Target struct {
	ID       string           `json:"id"`
	Host     string           `json:"host"`
	Port     int              `json:"port"`
	Interval int              `json:"poll_interval_s"`
	SNMP     snmp.Credentials `json:"snmp"`
	// DisabledKinds are the kinds of thing not to collect from this device.
	DisabledKinds []string `json:"disabled_kinds,omitempty"`
	// Custom are the custom OIDs to read from this device.
	Custom []CustomRead `json:"custom,omitempty"`
}

// CustomRead is one custom OID to read, as a collector needs it.
type CustomRead struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	OID     string  `json:"oid"`
	Counter bool    `json:"counter"`
	Unit    string  `json:"unit"`
	Scale   float64 `json:"scale"`
}

// CustomReads turns stored custom OIDs into what a collector reads.
func CustomReads(list []device.CustomOID) []CustomRead {
	out := make([]CustomRead, 0, len(list))
	for _, c := range list {
		out = append(out, CustomRead{ID: c.ID, Name: c.Name, OID: c.OID, Counter: c.Counter, Unit: c.Unit, Scale: c.Scale})
	}
	return out
}

// customSpecs reads each custom OID as a single value, every poll.
func customSpecs(target Target) []profile.Spec {
	out := make([]profile.Spec, 0, len(target.Custom))
	for _, c := range target.Custom {
		out = append(out, profile.Spec{ID: device.CustomEntityKey(c.ID), Kind: "custom", Scalar: map[string]string{"value": c.OID}, Name: c.Name, Unit: c.Unit, Scale: c.Scale, Rate: c.Counter, Interval: max(target.Interval, 1)})
	}
	return out
}

// Deadline is how long a poll of this device may take.
func (t Target) Deadline() time.Duration {
	return max(time.Duration(t.Interval)*time.Second*9/10, 10*time.Second)
}

// SpecResult is what one profile spec collected.
type SpecResult struct {
	SpecID string           `json:"spec_id"`
	Kind   string           `json:"kind"`
	Rows   []profile.Entity `json:"rows"`
}

// Result is everything one poll found. It has no database dependency, so it can be made at a
// remote site, kept on disk through an outage, and applied on the server later.
type Result struct {
	// PingOnly says this device is only pinged.
	PingOnly  bool         `json:"ping_only,omitempty"`
	DeviceID  string       `json:"device_id"`
	At        time.Time    `json:"at"`
	TookMs    int          `json:"took_ms"`
	Status    string       `json:"status"` // up, snmp_down or down
	Reason    string       `json:"reason,omitempty"`
	Data      *DeviceData  `json:"data,omitempty"`
	ProfileID string       `json:"profile_id,omitempty"`
	Vendor    string       `json:"vendor,omitempty"`
	Type      string       `json:"type,omitempty"`
	Specs     []SpecResult `json:"specs,omitempty"`
	// TimingsMs is how long each part of the poll took.
	TimingsMs map[string]int `json:"timings_ms,omitempty"`
	// Parts is what each profile table that ran in this poll gave, by spec.
	Parts map[string]Part `json:"parts,omitempty"`
	// Tuning is what the device needed to answer at all.
	Tuning *Tuning `json:"tuning,omitempty"`
}

// Part is the outcome of asking a device for one table.
type Part struct {
	Kind string `json:"k"`
	Rows int    `json:"n"`
	// Failure is why nothing could be read: timeout, refused, too_big or error. Empty when the
	// device answered, even with nothing.
	Failure string `json:"e,omitempty"`
	At      int64  `json:"t"`
}

// Tuning is how carefully a device has to be asked.
type Tuning struct {
	MaxRepetitions uint32 `json:"max_repetitions"`
	NoBulk         bool   `json:"no_bulk"`
}

// failureKind names why a table couldn't be read, without the error's text: that can hold the
// device's address.
func failureKind(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "timeout") || strings.Contains(text, "deadline"):
		return "timeout"
	case strings.Contains(text, "toobig") || strings.Contains(text, "too big"):
		return "too_big"
	case strings.Contains(text, "authorization") || strings.Contains(text, "noaccess") || strings.Contains(text, "authentication") || strings.Contains(text, "unknown user"):
		return "refused"
	}
	return "error"
}

// Collector talks to devices. It remembers what each agent can cope with, and which data sets are due.
type Collector struct {
	timeout time.Duration
	retries int
	lib     *profile.Library

	mu      sync.Mutex
	tuning  map[string]tuning
	lastRun map[string]map[string]time.Time
	// extrasRun and bridges are for the larger port tables, read less often than each poll.
	extrasRun map[string]time.Time
	bridges   map[string]map[int]int
	// identity is what each device's chassis model and vendor MIBs say, read hourly where it can
	// change the profile.
	identity map[string]identitySeen
	// For a device slow enough to need it: the readings that last came back empty, and when.
	// They're asked again only after emptyRecheck, so a slow agent isn't asked every interval
	// for tables it doesn't have.
	empty map[string]map[string]time.Time
	slow  map[string]bool
	// seeded is the devices whose last known empty tables have been taken over from before a restart.
	seeded map[string]bool
}

const (
	emptyRecheck = time.Hour
	// A device whose system and port tables alone take more than this share of its interval is slow.
	slowShare = 4
)

type identitySeen struct {
	model   string
	answers map[string]bool // probe OIDs that answered
	at      time.Time
}

// NewCollector creates a Collector. Without a library, only system and port data is collected.
func NewCollector(timeout time.Duration, retries int, lib *profile.Library) *Collector {
	if timeout == 0 {
		timeout = 3 * time.Second
	}
	if retries == 0 {
		retries = 1
	}
	return &Collector{timeout: timeout, retries: retries, lib: lib, tuning: map[string]tuning{}, extrasRun: map[string]time.Time{}, bridges: map[string]map[int]int{}, identity: map[string]identitySeen{}, lastRun: map[string]map[string]time.Time{}, empty: map[string]map[string]time.Time{}, slow: map[string]bool{}, seeded: map[string]bool{}}
}

// Collect polls a device. An unreachable device gives a result saying so, which is a normal outcome.
func (c *Collector) Collect(ctx context.Context, target Target) Result {
	started := time.Now()
	result := Result{DeviceID: target.ID, At: started}
	finish := func() Result {
		result.TookMs = int(time.Since(started).Milliseconds())
		return result
	}
	if target.SNMP.Version == snmp.VersionNone {
		result.PingOnly = true
		ping := Ping(ctx, target.Host)
		if !ping.Up {
			result.Status, result.Reason = "down", unreachableReason
			return finish()
		}
		result.Status = "up"
		result.Data = pingData(ping)
		return finish()
	}
	c.mu.Lock()
	tune := c.tuning[target.ID]
	c.mu.Unlock()
	client, err := snmp.Dial(ctx, target.Host, target.Port, target.SNMP, snmp.Options{Timeout: c.timeout, Retries: c.retries, MaxRepetitions: tune.maxRepetitions, NoBulk: tune.noBulk})
	if err != nil {
		slog.Debug("open connection", "device", target.ID, "error", err)
		c.classifyFailure(ctx, target, &result)
		return finish()
	}
	defer client.Close()
	collectStarted := time.Now()
	data, err := collect(client)
	data.Ports = withoutSessions(data.Ports)
	maxReps, noBulk := client.Tuning()
	c.mu.Lock()
	c.tuning[target.ID] = tuning{maxRepetitions: maxReps, noBulk: noBulk}
	c.mu.Unlock()
	result.Tuning = &Tuning{MaxRepetitions: maxReps, NoBulk: noBulk}
	if err != nil {
		slog.Debug("collect", "device", target.ID, "error", err)
		c.classifyFailure(ctx, target, &result)
		return finish()
	}
	if up, rtt := Probe(ctx, target.Host); up {
		ms := float64(rtt.Microseconds()) / 1000
		data.LatencyMs = &ms
	}
	took := time.Since(collectStarted)
	result.TimingsMs = map[string]int{"system_and_ports": int(took.Milliseconds())}
	if target.Interval > 0 {
		slow := took > time.Duration(target.Interval)*time.Second/slowShare
		c.mu.Lock()
		c.slow[target.ID] = slow
		if !slow {
			delete(c.empty, target.ID)
		}
		c.mu.Unlock()
	}
	extrasStarted := time.Now()
	c.collectPortExtras(ctx, client, target.ID, &data, time.Now())
	if took := int(time.Since(extrasStarted).Milliseconds()); took > 0 {
		result.TimingsMs["port_details"] = took
	}
	result.Status = "up"
	result.Data = &data
	c.collectSpecs(ctx, client, target, data, &result)
	return finish()
}

// subscriberSession is a customer's PPP session on a concentrator, such as MikroTik's <pppoe-anna> or
// Cisco's Virtual-Access2.1. There can be thousands, each lasting minutes to days, so NOCOne doesn't
// monitor them as ports. A PPP link of the device's own, such as pppoe-out1 to an ISP, is still a port.
func subscriberSession(p PortData) bool {
	return p.Type == ifTypePPP && (strings.HasPrefix(p.Name, "<") || strings.HasPrefix(p.Name, "Virtual-Access"))
}

// withoutSessions drops subscriber sessions from a device's ports.
func withoutSessions(ports []PortData) []PortData {
	return slices.DeleteFunc(ports, subscriberSession)
}

func (c *Collector) classifyFailure(ctx context.Context, target Target, result *Result) {
	if up, _ := Probe(ctx, target.Host); up {
		result.Status, result.Reason = "snmp_down", snmpDownReason
		return
	}
	result.Status, result.Reason = "down", unreachableReason
}

// collectSpecs runs the profile specs that are due. A failed table doesn't stop the others and
// isn't reported, so that one bad table can't erase what's already known.
func (c *Collector) collectSpecs(ctx context.Context, client profile.Walker, target Target, data DeviceData, result *Result) {
	deviceID := target.ID
	if c.lib == nil {
		return
	}
	chosen := c.lib.Identify(data.SysObjectID, data.SysDescr)
	if c.lib.HasRefinements(chosen) {
		seen := c.identityOf(client, deviceID, c.lib.Probes(chosen))
		identified := chosen
		chosen = c.lib.Refine(chosen, data.SysDescr, seen.model, func(oid string) bool { return seen.answers[oid] })
		if chosen.Vendor == "" {
			// A profile for a kind of equipment rather than a maker keeps the maker the ID named.
			result.Vendor = identified.Vendor
		}
	}
	result.ProfileID, result.Type = chosen.ID, chosen.Type
	if chosen.Vendor != "" {
		result.Vendor = chosen.Vendor
	}
	portNames := make(map[int]string, len(data.Ports))
	for _, port := range data.Ports {
		portNames[port.Index] = port.Name
	}
	// Several specs often read one table, and a slow device shouldn't be walked once for each.
	client = &sharedWalks{Walker: client, tables: map[string]walkResult{}}
	wanted := slices.DeleteFunc(append(slices.Clone(c.lib.Effective(chosen)), customSpecs(target)...), func(spec profile.Spec) bool {
		// A whole kind can be switched off for a device, or one table of it.
		return slices.Contains(target.DisabledKinds, spec.Kind) || slices.Contains(target.DisabledKinds, "table:"+spec.ID)
	})
	due := c.dueSpecs(deviceID, wanted, time.Now())
	for i, spec := range due {
		// Stop while there's still time to store what was read. What's left goes first next time.
		if !timeLeft(ctx) {
			c.unmark(deviceID, due[i:])
			slog.Debug("readings left for the next poll", "device", deviceID, "left", len(due)-i)
			return
		}
		specStarted := time.Now()
		rows, err := profile.Run(client, spec, portNames)
		if result.TimingsMs != nil {
			result.TimingsMs[spec.ID] = int(time.Since(specStarted).Milliseconds())
		}
		if spec.Kind == "fdb" {
			for i := range rows {
				if base, convErr := strconv.Atoi(rows[i].Attrs["bridge_port"]); convErr == nil {
					if name := c.bridgePortName(deviceID, base, portNames); name != "" {
						rows[i].Attrs["port"] = name
					}
				}
			}
		}
		if spec.Kind == "ip_address" && err == nil {
			rows = withoutListedIPv4(client, spec, rows)
			nameUnknownInterfaces(client, rows)
		}
		// A reading someone added by hand says nothing about the model.
		record := spec.Kind != "custom"
		if record && result.Parts == nil {
			result.Parts = map[string]Part{}
		}
		if err != nil {
			slog.Debug("collect spec", "device", deviceID, "spec", spec.ID, "error", err)
			if record {
				result.Parts[spec.ID] = Part{Kind: spec.Kind, Failure: failureKind(err), At: specStarted.Unix()}
				// A table that times out costs a slow device the most, so it's spared like an empty one.
				if failureKind(err) == "timeout" {
					c.noteEmpty(deviceID, spec.ID, true, specStarted)
				}
			}
			continue
		}
		if record {
			result.Parts[spec.ID] = Part{Kind: spec.Kind, Rows: len(rows), At: specStarted.Unix()}
			// No tunnel up is news in itself, so that table is never spared for being empty.
			c.noteEmpty(deviceID, spec.ID, len(rows) == 0 && spec.Kind != "vpn_tunnel", specStarted)
		}
		result.Specs = append(result.Specs, SpecResult{SpecID: spec.ID, Kind: spec.Kind, Rows: rows})
	}
}

// The IP-MIB has two address tables: the old one lists IPv4 only, the new one both. A device that
// fills both would show each IPv4 address twice, so the new table keeps what the old one lacks.
func withoutListedIPv4(client profile.Walker, spec profile.Spec, rows []profile.Entity) []profile.Entity {
	const ipAdEntAddr = "1.3.6.1.2.1.4.20.1.1"
	if spec.Table != "1.3.6.1.2.1.4.34.1" {
		return rows
	}
	listed, err := client.Walk(ipAdEntAddr)
	if err != nil || len(listed) == 0 {
		return rows
	}
	known := make(map[string]bool, len(listed))
	for _, v := range listed {
		known[strings.TrimPrefix(v.OID, ipAdEntAddr+".")] = true
	}
	return slices.DeleteFunc(rows, func(e profile.Entity) bool { return known[e.Attrs["address"]] })
}

// An address can sit on an interface the interface table leaves out, such as a loopback, so its
// port is only a number. The interface's own name is asked for, and failing that it says so.
func nameUnknownInterfaces(client profile.Walker, rows []profile.Entity) {
	const ifName, ifDescr = "1.3.6.1.2.1.31.1.1.1.1.", "1.3.6.1.2.1.2.2.1.2."
	var oids []string
	seen := map[string]bool{}
	for _, e := range rows {
		if p := e.Attrs["port"]; p != "" && !seen[p] {
			if _, err := strconv.Atoi(p); err == nil {
				seen[p] = true
				oids = append(oids, ifName+p, ifDescr+p)
			}
		}
	}
	if len(oids) == 0 {
		return
	}
	got := map[string]snmp.Var{}
	for chunk := range slices.Chunk(oids, 40) { // one request holds only so many
		if part, err := client.Get(chunk...); err == nil {
			maps.Copy(got, part)
		}
	}
	names := map[string]string{}
	for idx := range seen {
		for _, prefix := range []string{ifDescr, ifName} { // ifName wins when both answer
			if v, ok := got[prefix+idx]; ok && v.Exists() {
				if text := strings.TrimSpace(v.String()); text != "" {
					names[idx] = text
				}
			}
		}
	}
	for i := range rows {
		p := rows[i].Attrs["port"]
		if !seen[p] {
			continue
		}
		if name := names[p]; name != "" {
			rows[i].Attrs["port"] = name
		} else {
			rows[i].Attrs["port"] = "Interface " + p
		}
	}
}

type walkResult struct {
	rows []snmp.Var
	err  error
}

// sharedWalks reads each table once, however many specs ask for it during one poll.
type sharedWalks struct {
	profile.Walker
	tables map[string]walkResult
}

func (w *sharedWalks) Walk(oid string) ([]snmp.Var, error) {
	if known, ok := w.tables[oid]; ok {
		return known.rows, known.err
	}
	rows, err := w.Walker.Walk(oid)
	w.tables[oid] = walkResult{rows, err}
	return rows, err
}

const (
	entPhysicalClass = "1.3.6.1.2.1.47.1.1.1.1.5"
	entPhysicalModel = "1.3.6.1.2.1.47.1.1.1.1.13"
	classChassis     = 3
)

// identityOf reads the model name of the device's first chassis and which probe OIDs answer,
// once an hour. A failed read counts as no answer and is tried again next hour.
func (c *Collector) identityOf(client profile.Walker, deviceID string, probes []string) identitySeen {
	c.mu.Lock()
	seen, ok := c.identity[deviceID]
	c.mu.Unlock()
	if ok && time.Since(seen.at) < time.Hour {
		return seen
	}
	seen = identitySeen{answers: map[string]bool{}, at: time.Now()}
	if classes, err := client.Walk(entPhysicalClass); err == nil {
		for _, v := range classes {
			if v.Uint64() != classChassis {
				continue
			}
			oid := entPhysicalModel + strings.TrimPrefix(strings.TrimPrefix(v.OID, "."), entPhysicalClass)
			if got, err := client.Get(oid); err == nil {
				seen.model, _, _ = profile.Reading(got[oid])
				seen.model = strings.TrimSpace(seen.model)
			}
			break
		}
	}
	for _, oid := range probes {
		if got, err := client.Get(oid); err == nil && got[oid].Exists() {
			seen.answers[oid] = true
		}
	}
	c.mu.Lock()
	c.identity[deviceID] = seen
	c.mu.Unlock()
	return seen
}

func (c *Collector) dueSpecs(deviceID string, specs []profile.Spec, now time.Time) []profile.Spec {
	c.mu.Lock()
	defer c.mu.Unlock()
	runs := c.lastRun[deviceID]
	if runs == nil {
		runs = map[string]time.Time{}
		c.lastRun[deviceID] = runs
	}
	var due []profile.Spec
	for _, s := range specs {
		if last, ok := runs[s.ID]; !ok || now.Sub(last) >= s.IntervalDuration() {
			if at, ok := c.empty[deviceID][s.ID]; ok && c.slow[deviceID] && now.Sub(at) < emptyRecheck {
				continue
			}
			runs[s.ID] = now
			due = append(due, s)
		}
	}
	return due
}

// NeedsSeed says whether a device's earlier results still have to be handed over with Seed.
func (c *Collector) NeedsSeed(deviceID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.seeded[deviceID]
}

// Seed takes over what a device's tables gave before this process started, so that a restart
// doesn't make a slow device answer again for every table it lacks or times out on.
func (c *Collector) Seed(deviceID string, parts map[string]Part, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seeded[deviceID] {
		return
	}
	c.seeded[deviceID] = true
	for id, part := range parts {
		at := time.Unix(part.At, 0)
		if (part.Rows > 0 && part.Failure == "") || (part.Failure != "" && part.Failure != "timeout") || now.Sub(at) >= emptyRecheck || at.After(now) {
			continue
		}
		if c.empty[deviceID] == nil {
			c.empty[deviceID] = map[string]time.Time{}
		}
		c.empty[deviceID][id] = at
	}
}

// unmark makes readings that weren't reached due again on the next poll.
func (c *Collector) unmark(deviceID string, specs []profile.Spec) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range specs {
		delete(c.lastRun[deviceID], s.ID)
	}
}

// noteEmpty remembers which readings came back with nothing, which a slow device is spared.
func (c *Collector) noteEmpty(deviceID, specID string, empty bool, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !empty {
		delete(c.empty[deviceID], specID)
		return
	}
	if c.empty[deviceID] == nil {
		c.empty[deviceID] = map[string]time.Time{}
	}
	c.empty[deviceID][specID] = at
}

// storeReserve is the time kept at the end of a poll for storing what it read.
const storeReserve = 8 * time.Second

// timeLeft says whether there's time for another reading before the poll must stop to store.
func timeLeft(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) > storeReserve
}

func toMs(d time.Duration) *float64 {
	ms := float64(d.Microseconds()) / 1000
	return &ms
}

// pingData is what a ping tells about a device. Without ICMP, loss and steadiness are left unknown.
func pingData(ping PingResult) *DeviceData {
	data := &DeviceData{LatencyMs: toMs(ping.Avg)}
	if ping.Measured {
		loss := ping.Loss
		data.PingLoss, data.PingMinMs, data.PingMaxMs, data.PingJitterMs = &loss, toMs(ping.Min), toMs(ping.Max), toMs(ping.Jitter)
	}
	return data
}

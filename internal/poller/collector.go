package poller

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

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
}

// NewCollector creates a Collector. Without a library, only system and port data is collected.
func NewCollector(timeout time.Duration, retries int, lib *profile.Library) *Collector {
	if timeout == 0 {
		timeout = 3 * time.Second
	}
	if retries == 0 {
		retries = 1
	}
	return &Collector{timeout: timeout, retries: retries, lib: lib, tuning: map[string]tuning{}, extrasRun: map[string]time.Time{}, bridges: map[string]map[int]int{}, lastRun: map[string]map[string]time.Time{}}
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
		up, rtt := Probe(ctx, target.Host)
		if !up {
			result.Status, result.Reason = "down", unreachableReason
			return finish()
		}
		ms := float64(rtt.Microseconds()) / 1000
		result.Status = "up"
		result.Data = &DeviceData{LatencyMs: &ms}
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
	data, err := collect(client)
	maxReps, noBulk := client.Tuning()
	c.mu.Lock()
	c.tuning[target.ID] = tuning{maxRepetitions: maxReps, noBulk: noBulk}
	c.mu.Unlock()
	if err != nil {
		slog.Debug("collect", "device", target.ID, "error", err)
		c.classifyFailure(ctx, target, &result)
		return finish()
	}
	if up, rtt := Probe(ctx, target.Host); up {
		ms := float64(rtt.Microseconds()) / 1000
		data.LatencyMs = &ms
	}
	c.collectPortExtras(ctx, client, target.ID, &data, time.Now())
	result.Status = "up"
	result.Data = &data
	c.collectSpecs(ctx, client, target.ID, data, &result)
	return finish()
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
func (c *Collector) collectSpecs(ctx context.Context, client profile.Walker, deviceID string, data DeviceData, result *Result) {
	if c.lib == nil {
		return
	}
	chosen := c.lib.Identify(data.SysObjectID, data.SysDescr)
	result.ProfileID, result.Vendor, result.Type = chosen.ID, chosen.Vendor, chosen.Type
	portNames := make(map[int]string, len(data.Ports))
	for _, port := range data.Ports {
		portNames[port.Index] = port.Name
	}
	for _, spec := range c.dueSpecs(deviceID, c.lib.Effective(chosen), time.Now()) {
		if ctx.Err() != nil {
			return
		}
		rows, err := profile.Run(client, spec, portNames)
		if spec.Kind == "fdb" {
			for i := range rows {
				if base, convErr := strconv.Atoi(rows[i].Attrs["bridge_port"]); convErr == nil {
					if name := c.bridgePortName(deviceID, base, portNames); name != "" {
						rows[i].Attrs["port"] = name
					}
				}
			}
		}
		if err != nil {
			slog.Debug("collect spec", "device", deviceID, "spec", spec.ID, "error", err)
			continue
		}
		result.Specs = append(result.Specs, SpecResult{SpecID: spec.ID, Kind: spec.Kind, Rows: rows})
	}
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
			runs[s.ID] = now
			due = append(due, s)
		}
	}
	return due
}

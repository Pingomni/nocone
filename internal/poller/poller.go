// Package poller schedules and runs SNMP polls of every device.
package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/portrule"
	"github.com/Pingomni/nocone/internal/profile"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
	"github.com/Pingomni/nocone/internal/tracing"
)

const (
	oidSysDescr    = "1.3.6.1.2.1.1.1.0"
	oidSysObjectID = "1.3.6.1.2.1.1.2.0"
	oidSysUpTime   = "1.3.6.1.2.1.1.3.0"
	// oidHostUptime is how long the host has been up. sysUpTime is the SNMP agent's, which on a
	// server restarts whenever its agent does.
	oidHostUptime  = "1.3.6.1.2.1.25.1.1.0"
	oidSysContact  = "1.3.6.1.2.1.1.4.0"
	oidSysName     = "1.3.6.1.2.1.1.5.0"
	oidSysLocation = "1.3.6.1.2.1.1.6.0"
	oidIfTable     = "1.3.6.1.2.1.2.2.1"
	oidIfXTable    = "1.3.6.1.2.1.31.1.1.1"
	oidHrCPU       = "1.3.6.1.2.1.25.3.3.1.2"
	oidUcdCPUIdle  = "1.3.6.1.4.1.2021.11.11.0"
)

const (
	unreachableReason = "The device isn't responding at all. Check that it's online and reachable from this server."
	snmpDownReason    = "The device is online but didn't answer SNMP. Check its SNMP settings, credentials and any firewall."
)

// baselineWeight is how much each poll moves a port's running average. At one poll a minute,
// this remembers roughly the last day.
const baselineWeight = 0.001

// hourBaselineWeight is how much each sample moves a port's average for one hour of the week. Samples
// come at most every few minutes, about 12 a week for each hour, so this remembers roughly two weeks.
const hourBaselineWeight = 0.05

// hourOfWeek numbers the 168 hours of a week from Sunday midnight, in UTC.
func hourOfWeek(at time.Time) int {
	at = at.UTC()
	return int(at.Weekday())*24 + at.Hour()
}

// maxPortSeries is a guard against one device flooding the metric store. Ports beyond it are
// still listed with their current state, but keep no history.
const maxPortSeries = 5000

// Writer stores samples.
type Writer interface {
	Write(ctx context.Context, samples []metrics.Sample) error
}

// Poller finds due devices and polls them with a bounded worker pool.
type Poller struct {
	pool      *pgxpool.Pool
	box       *secret.Box
	writer    Writer
	slots     chan struct{}
	collector *Collector

	mu    sync.Mutex
	state map[string]*deviceState
}

// deviceState remembers the previous counters so rates can be calculated.
type deviceState struct {
	at        time.Time
	uptimeSec int64
	counters  map[string]counterPair
	operUp    map[string]bool
}

// tuning remembers what each agent can cope with, across polls.
type tuning struct {
	maxRepetitions uint32
	noBulk         bool
}

type counterPair struct {
	in, out                                                 uint64
	bits                                                    int
	inPkts, outPkts                                         uint64
	packetBits                                              int
	inErrors, outErrors, inDiscards, outDiscards            uint64
	inUcast, outUcast, inMcast, outMcast, inBcast, outBcast uint64
}

// Options tunes a Poller.
type Options struct {
	Workers int
	Timeout time.Duration
	Retries int
	// Library holds device profiles. Without one, only system and port data is collected.
	Library *profile.Library
}

// New creates a Poller.
func New(pool *pgxpool.Pool, box *secret.Box, writer Writer, opts Options) *Poller {
	if opts.Workers == 0 {
		opts.Workers = 64
	}
	return &Poller{pool: pool, box: box, writer: writer, slots: make(chan struct{}, opts.Workers),
		collector: NewCollector(opts.Timeout, opts.Retries, opts.Library), state: map[string]*deviceState{}}
}

// Run polls due devices every second until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			jobs, err := p.claimDue(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("find due devices", "error", err)
				}
				continue
			}
			for _, job := range jobs {
				select {
				case p.slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() { <-p.slots }()
					pollCtx, cancel := context.WithTimeout(ctx, job.deadline())
					defer cancel()
					if err := p.Poll(pollCtx, job); err != nil && ctx.Err() == nil {
						slog.Error("poll device", "device", job.ID, "error", err)
					}
				}()
			}
		}
	}
}

// Job is one device to poll.
type Job struct {
	ID       string
	TenantID string
	Host     string
	Port     int
	Interval int
	Sealed   []byte
	Disabled []string
}

func (j Job) deadline() time.Duration {
	return max(time.Duration(j.Interval)*time.Second*9/10, 10*time.Second)
}

// claimDue pushes each due device's next poll into the future in one transaction, so a poll
// that overruns or a second poller can't run the same device twice. New devices are due
// straight away and then keep their own offset, which spreads load across the interval.
func (p *Poller) claimDue(ctx context.Context) ([]Job, error) {
	var jobs []Job
	err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM devices WHERE next_poll_at <= now() AND collector_site = '' AND `+db.TenantActive+`
				ORDER BY next_poll_at LIMIT 1000 FOR UPDATE SKIP LOCKED
			)
			UPDATE devices d SET next_poll_at = now() + make_interval(secs => d.poll_interval_s)
			FROM due WHERE d.id = due.id
			RETURNING d.id::text, d.tenant_id::text, d.host, d.port, d.poll_interval_s, d.snmp_secret, d.disabled_kinds`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j Job
			if err := rows.Scan(&j.ID, &j.TenantID, &j.Host, &j.Port, &j.Interval, &j.Sealed, &j.Disabled); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	return jobs, err
}

// LoadJob returns the poll job for one device, for tests and on-demand polling.
func (p *Poller) LoadJob(ctx context.Context, deviceID string) (Job, error) {
	var j Job
	err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, host, port, poll_interval_s, snmp_secret, disabled_kinds FROM devices WHERE id = $1`, deviceID).
			Scan(&j.ID, &j.TenantID, &j.Host, &j.Port, &j.Interval, &j.Sealed, &j.Disabled)
	})
	return j, err
}

// Poll collects one device and stores the results.
func (p *Poller) Poll(ctx context.Context, job Job) (err error) {
	ctx = netguard.ForTenant(ctx, job.TenantID)
	ctx, span := tracing.Start(ctx, "poll", attribute.String("device.id", job.ID))
	defer func() { tracing.End(span, err) }()
	plain, err := p.box.Open(job.Sealed, job.ID)
	if err != nil {
		return p.markDown(ctx, job, "Stored credentials can't be read. Re-enter them.", time.Now(), 0)
	}
	var creds snmp.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return p.markDown(ctx, job, "Stored credentials can't be read. Re-enter them.", time.Now(), 0)
	}
	var custom []device.CustomOID
	if err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
		var err error
		custom, err = device.CustomOIDsFor(ctx, tx, job.ID)
		return err
	}); err != nil {
		slog.Warn("read custom OIDs", "device", job.ID, "error", err) // the rest of the poll still runs
	}
	if p.collector.NeedsSeed(job.ID) {
		var raw []byte
		parts := map[string]Part{}
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT poll_parts FROM devices WHERE id = $1`, job.ID).Scan(&raw)
		})
		if err == nil {
			_ = json.Unmarshal(raw, &parts)
		}
		p.collector.Seed(job.ID, parts, time.Now())
	}
	result := p.collector.Collect(ctx, Target{ID: job.ID, Host: job.Host, Port: job.Port, Interval: job.Interval, DisabledKinds: job.Disabled, SNMP: creds, Custom: CustomReads(custom)})
	// What was read is stored even when reading used up the poll's time: a slow device would
	// otherwise lose every reading of that poll, ports included.
	store, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	return p.Apply(store, job, result)
}

// storeTimeout bounds storing one poll's results, apart from the time the poll had to read them.
const storeTimeout = 30 * time.Second

// Apply stores a poll's result, wherever it was collected. A result older than what's already
// stored came through an outage buffer or was delivered twice: its samples still fill the graphs,
// but it must not overwrite newer state.
func (p *Poller) Apply(ctx context.Context, job Job, result Result) error {
	var rules []portrule.Rule
	if result.Data != nil {
		err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
			var err error
			rules, err = portrule.ForDevice(ctx, tx, job.ID)
			return err
		})
		if err != nil {
			return err
		}
		if len(rules) > 0 {
			data := *result.Data
			data.Ports = slices.DeleteFunc(slices.Clone(data.Ports), func(port PortData) bool { return portrule.Skipped(rules, port.Name, port.Alias, port.Type) })
			result.Data = &data
		}
	}
	stale, err := p.isStale(ctx, job, result.At)
	if err != nil {
		return err
	}
	if stale {
		return p.backfill(ctx, job, result)
	}
	if result.Status != "up" || result.Data == nil {
		if result.PingOnly && result.Status == "down" {
			if err := p.recordLostPings(ctx, job, result.At); err != nil {
				return err
			}
		}
		if result.Status == "snmp_down" {
			return p.setFailed(ctx, job, "snmp_down", "warning", "SNMP stopped responding", result.Reason, result.At, result.TookMs)
		}
		return p.markDown(ctx, job, result.Reason, result.At, result.TookMs)
	}
	if err := p.store(ctx, job, *result.Data, result.At, result.TookMs); err != nil {
		return err
	}
	err = db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error { return portrule.ApplyToNew(ctx, tx, job.ID, rules) })
	if err != nil {
		return err
	}
	if len(result.TimingsMs) > 0 || len(result.Parts) > 0 || result.Tuning != nil {
		timings, parts := result.TimingsMs, result.Parts
		if timings == nil {
			timings = map[string]int{}
		}
		if parts == nil {
			parts = map[string]Part{}
		}
		err := db.AsSystem(ctx, p.pool, func(tx pgx.Tx) error {
			// A remote collector of an older version sends no tuning, and what is known stays.
			_, err := tx.Exec(ctx, `UPDATE devices SET poll_timings = poll_timings || $2, poll_parts = poll_parts || $3,
				snmp_tuning = COALESCE($4, snmp_tuning) WHERE id = $1`, job.ID, timings, parts, result.Tuning)
			return err
		})
		if err != nil {
			return err
		}
	}
	p.storeSpecs(ctx, job, result)
	// After the specs, so rules can see the vendor and type the first poll found.
	return db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error { return device.SetUpNewDevice(ctx, tx, job.TenantID, job.ID) })
}

func (p *Poller) isStale(ctx context.Context, job Job, at time.Time) (bool, error) {
	var stale bool
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COALESCE(last_polled_at >= $2, false) FROM devices WHERE id = $1`, job.ID, at).Scan(&stale)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil // deleted while the poll was running
	}
	return stale, err
}

// backfill writes only the samples of a late result, because graphs can use old points.
func (p *Poller) backfill(ctx context.Context, job Job, result Result) error {
	if result.Data == nil {
		labels := map[string]string{"tenant": job.TenantID, "device": job.ID}
		return p.writer.Write(ctx, []metrics.Sample{{Name: "nocone_device_up", Labels: labels, Value: 0, At: result.At}, {Name: "nocone_device_reachable", Labels: labels, Value: reachable(result.Status), At: result.At}})
	}
	ids := map[int]string{}
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT if_index, id::text FROM ports WHERE device_id = $1`, job.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var index int
			var id string
			if err := rows.Scan(&index, &id); err != nil {
				return err
			}
			ids[index] = id
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	return p.writer.Write(ctx, buildSamples(job, *result.Data, ids, result.At, time.Duration(result.TookMs)*time.Millisecond))
}

// DeviceData is everything collected in one poll.
type DeviceData struct {
	SysName, SysDescr, SysLocation, SysContact string
	SysObjectID                                string
	UptimeSec                                  int64
	CPU                                        *float64
	LatencyMs                                  *float64
	// These are only for a device monitored by ping.
	PingLoss, PingMinMs, PingMaxMs, PingJitterMs *float64
	Ports                                        []PortData
}

// PortData is one interface's collected values.
type PortData struct {
	Index            int
	Name, Alias      string
	Type             int
	SpeedBps         int64
	AdminUp, OperUp  bool
	InOct, OutOct    uint64
	CounterBits      int
	InErrors, OutErr uint64
	// All packets, counting unicast, multicast and broadcast together.
	InPkts, OutPkts uint64
	PacketBits      int
	MAC             string
	MTU             int
	// LastChangeTicks is the device's uptime, in hundredths of a second, when the port last changed state.
	LastChangeTicks uint64

	Descr                         string
	InUcast, OutUcast             uint64
	InMcast, OutMcast             uint64
	InBcast, OutBcast             uint64
	InDiscards, OutDiscards       uint64
	InUnknown                     uint64
	Promiscuous, ConnectorPresent bool
	IP6In, IP6Out                 uint64
	HasIPv6                       bool
	// These come from tables read every few minutes, so empty means not read this time.
	Ethernet   map[string]uint64
	Duplex     string
	PVID       int
	Trunk      bool
	VLANsKnown bool
	VLANs      []device.PortVLAN
}

// macText formats a port's physical address. Anything but 6 bytes, such as a tunnel's, has none.
func macText(v snmp.Var) string {
	raw, ok := v.Value.([]byte)
	if !ok || len(raw) != 6 {
		return ""
	}
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = fmt.Sprintf("%02x", b)
	}
	return strings.Join(parts, ":")
}

// portLastChange works out when a port last changed. Zero means not since the device started, and a
// value above its uptime means the 32-bit tick counter wrapped, as it does every 497 days.
func portLastChange(ticks uint64, uptimeSec int64, now time.Time) *time.Time {
	seconds := int64(ticks / 100)
	if ticks == 0 || seconds > uptimeSec {
		return nil
	}
	at := now.Add(-time.Duration(uptimeSec-seconds) * time.Second).Truncate(time.Second)
	return &at
}

func collect(c *snmp.Client) (DeviceData, error) {
	sys, err := c.Get(oidSysDescr, oidSysObjectID, oidSysUpTime, oidSysContact, oidSysName, oidSysLocation)
	if err != nil {
		return DeviceData{}, err
	}
	data := DeviceData{
		SysDescr:    sys[oidSysDescr].String(),
		SysObjectID: strings.TrimPrefix(sys[oidSysObjectID].String(), "."),
		SysContact:  sys[oidSysContact].String(),
		SysName:     sys[oidSysName].String(),
		SysLocation: sys[oidSysLocation].String(),
		UptimeSec:   int64(sys[oidSysUpTime].Uint64() / 100),
	}
	if hostUptimeAgent(data.SysObjectID) {
		// Asked on its own, so that an agent without it can't fail the request above.
		if host, err := c.Get(oidHostUptime); err == nil {
			if v := host[oidHostUptime]; v.Exists() && v.Uint64() > 0 {
				data.UptimeSec = int64(v.Uint64() / 100)
			}
		}
	}
	ports := map[int]*PortData{}
	at := func(index int) *PortData {
		p, ok := ports[index]
		if !ok {
			p = &PortData{Index: index, CounterBits: 32}
			ports[index] = p
		}
		return p
	}
	// One walk per table rather than per column, which takes far fewer requests.
	ifRows, err := c.Walk(oidIfTable)
	if err != nil {
		return DeviceData{}, fmt.Errorf("walk ifTable: %w", err)
	}
	for _, row := range ifRows {
		column, index, ok := tableCell(row.OID, oidIfTable)
		if !ok {
			continue
		}
		p := at(index)
		switch column {
		case 2:
			p.Descr = row.String()
			if p.Name == "" {
				p.Name = row.String()
			}
		case 3:
			p.Type = int(row.Uint64())
		case 4:
			p.MTU = int(row.Uint64())
		case 6:
			p.MAC = macText(row)
		case 9:
			p.LastChangeTicks = row.Uint64()
		case 11:
			p.InPkts += row.Uint64()
			p.InUcast = row.Uint64()
		case 12:
			p.InPkts += row.Uint64()
			p.InMcast = row.Uint64() // the older column adds multicast and broadcast together
		case 13:
			p.InDiscards = row.Uint64()
		case 15:
			p.InUnknown = row.Uint64()
		case 17:
			p.OutPkts += row.Uint64()
			p.OutUcast = row.Uint64()
		case 18:
			p.OutPkts += row.Uint64()
			p.OutMcast = row.Uint64()
		case 19:
			p.OutDiscards = row.Uint64()
		case 5:
			if p.SpeedBps == 0 {
				p.SpeedBps = clampInt64(row.Uint64())
			}
		case 7:
			p.AdminUp = row.Uint64() == 1
		case 8:
			p.OperUp = row.Uint64() == 1
		case 10:
			if p.CounterBits == 32 {
				p.InOct = row.Uint64()
			}
		case 14:
			p.InErrors = row.Uint64()
		case 16:
			if p.CounterBits == 32 {
				p.OutOct = row.Uint64()
			}
		case 20:
			p.OutErr = row.Uint64()
		}
	}
	// ifXTable names, 64-bit counters and high speeds replace the older values where a device has them.
	xRows, err := c.Walk(oidIfXTable)
	if err != nil {
		return DeviceData{}, fmt.Errorf("walk ifXTable: %w", err)
	}
	type packets struct{ in, out, inUcast, outUcast, inMcast, outMcast, inBcast, outBcast uint64 }
	wide := map[int]*packets{}
	for _, row := range xRows {
		column, index, ok := tableCell(row.OID, oidIfXTable)
		if !ok {
			continue
		}
		p := at(index)
		switch column {
		case 7, 8, 9, 11, 12, 13:
			if wide[index] == nil {
				wide[index] = &packets{}
			}
			w := wide[index]
			value := row.Uint64()
			if column <= 9 {
				w.in += value
			} else {
				w.out += value
			}
			switch column {
			case 7:
				w.inUcast = value
			case 8:
				w.inMcast = value
			case 9:
				w.inBcast = value
			case 11:
				w.outUcast = value
			case 12:
				w.outMcast = value
			case 13:
				w.outBcast = value
			}
		case 2:
			p.InMcast = row.Uint64()
		case 3:
			p.InBcast = row.Uint64()
		case 4:
			p.OutMcast = row.Uint64()
		case 5:
			p.OutBcast = row.Uint64()
		case 16:
			p.Promiscuous = row.Uint64() == 1
		case 17:
			p.ConnectorPresent = row.Uint64() == 1
		case 1:
			if s := row.String(); s != "" {
				p.Name = s
			}
		case 6:
			p.InOct = row.Uint64()
			p.CounterBits = 64
		case 10:
			p.OutOct = row.Uint64()
		case 15:
			if mbps := row.Uint64(); mbps > 0 {
				p.SpeedBps = clampInt64(mbps * 1_000_000)
			}
		case 18:
			p.Alias = row.String()
		}
	}
	collectIPv6(c, ports)
	for index := range ports {
		ports[index].PacketBits = 32
		if w := wide[index]; w != nil {
			ports[index].InPkts, ports[index].OutPkts, ports[index].PacketBits = w.in, w.out, 64
			ports[index].InUcast, ports[index].OutUcast = w.inUcast, w.outUcast
			ports[index].InMcast, ports[index].OutMcast = w.inMcast, w.outMcast
			ports[index].InBcast, ports[index].OutBcast = w.inBcast, w.outBcast
		}
		data.Ports = append(data.Ports, *ports[index])
	}
	cpu, err := c.Walk(oidHrCPU)
	if err == nil && len(cpu) > 0 {
		var sum float64
		for _, v := range cpu {
			sum += float64(v.Uint64())
		}
		avg := sum / float64(len(cpu))
		data.CPU = &avg
	}
	// Some Net-SNMP hosts list their processors without any load, but do report idle time.
	if data.CPU == nil {
		if idle, err := c.Get(oidUcdCPUIdle); err == nil && idle[oidUcdCPUIdle].Exists() {
			busy := 100 - float64(idle[oidUcdCPUIdle].Uint64())
			data.CPU = &busy
		}
	}
	return data, nil
}

// portKeys identifies each port by name, which survives the renumbering some devices do on reboot.
// A port with no name, or sharing its name, falls back to its index.
func portKeys(ports []PortData) map[int]string {
	seen := make(map[string]int, len(ports))
	for _, port := range ports {
		seen[port.Name]++
	}
	keys := make(map[int]string, len(ports))
	for _, port := range ports {
		if port.Name != "" && seen[port.Name] == 1 {
			keys[port.Index] = "name:" + port.Name
		} else {
			keys[port.Index] = "index:" + strconv.Itoa(port.Index)
		}
	}
	return keys
}

// keepPortIdentity moves a renumbered port's row to its new index before the upsert, so the port
// keeps its ID and therefore its graph history. Indexes are parked on negative values first
// because two ports can swap numbers.
func keepPortIdentity(ctx context.Context, tx pgx.Tx, deviceID string, ports []PortData, keys map[int]string) error {
	rows, err := tx.Query(ctx, `SELECT id::text, if_index, name FROM ports WHERE device_id = $1`, deviceID)
	if err != nil {
		return err
	}
	type existing struct {
		id    string
		index int
	}
	byName := map[string]existing{}
	for rows.Next() {
		var e existing
		var name string
		if err := rows.Scan(&e.id, &e.index, &name); err != nil {
			rows.Close()
			return err
		}
		byName["name:"+name] = e
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type move struct {
		id     string
		target int
	}
	var moves []move
	for _, port := range ports {
		if e, ok := byName[keys[port.Index]]; ok && e.index != port.Index {
			moves = append(moves, move{e.id, port.Index})
		}
	}
	for i, m := range moves {
		if _, err := tx.Exec(ctx, `UPDATE ports SET if_index = $2 WHERE id = $1`, m.id, -(i + 1)); err != nil {
			return err
		}
	}
	// Whatever still holds a target index is a stale row for a port that's gone.
	for _, m := range moves {
		if err := archivePorts(ctx, tx, `device_id = $1 AND if_index = $2`, deviceID, m.target); err != nil {
			return err
		}
	}
	for _, m := range moves {
		if _, err := tx.Exec(ctx, `UPDATE ports SET if_index = $2 WHERE id = $1`, m.id, m.target); err != nil {
			return err
		}
	}
	return nil
}

// ifTypePPP is a PPP session, which comes and goes, and whose interface number gets reused by others.
const ifTypePPP = 23

// archivePorts moves ports that have gone into deleted_ports, keeping their IDs and so their graphs.
// Only poll code calls this, and condition is written here rather than taken from any input.
func archivePorts(ctx context.Context, tx pgx.Tx, condition string, args ...any) error {
	_, err := tx.Exec(ctx, `
		WITH gone AS (DELETE FROM ports WHERE `+condition+` RETURNING id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu)
		INSERT INTO deleted_ports (id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu)
		SELECT id, tenant_id, device_id, if_index, name, alias, if_type, speed_bps, mac, mtu FROM gone
		ON CONFLICT (id) DO UPDATE SET if_index = EXCLUDED.if_index, name = EXCLUDED.name, alias = EXCLUDED.alias, deleted_at = now()`, args...)
	return err
}

// revivePorts gives a returning port its old ID back before the upsert, so that its history carries
// on. It also stops a port inheriting another's history through a reused interface number. A number
// held under another name normally means the port was renamed, which keeps its history, but not if
// the new name is a port seen before, or a PPP session, as those numbers belong to whoever connects.
func revivePorts(ctx context.Context, tx pgx.Tx, job Job, ports []PortData, keys map[int]string) error {
	rows, err := tx.Query(ctx, `SELECT id::text, name FROM (
		SELECT DISTINCT ON (name) id, name, deleted_at FROM deleted_ports WHERE device_id = $1 ORDER BY name, deleted_at DESC) latest`, job.ID)
	if err != nil {
		return err
	}
	removed := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		removed[name] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT if_index, name FROM ports WHERE device_id = $1`, job.ID)
	if err != nil {
		return err
	}
	holders := map[int]string{}
	live := map[string]bool{}
	for rows.Next() {
		var index int
		var name string
		if err := rows.Scan(&index, &name); err != nil {
			rows.Close()
			return err
		}
		holders[index] = name
		live[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, port := range ports {
		if !strings.HasPrefix(keys[port.Index], "name:") || live[port.Name] {
			continue
		}
		oldID, seenBefore := removed[port.Name]
		if holder, held := holders[port.Index]; held && (seenBefore || port.Type == ifTypePPP) {
			if err := archivePorts(ctx, tx, `device_id = $1 AND if_index = $2`, job.ID, port.Index); err != nil {
				return err
			}
			delete(live, holder)
			delete(holders, port.Index)
		}
		if !seenBefore {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ports (id, tenant_id, device_id, if_index, name) VALUES ($1, $2, $3, $4, $5)`, oldID, job.TenantID, job.ID, port.Index, port.Name); err != nil {
			return fmt.Errorf("bring back port %s: %w", port.Name, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deleted_ports WHERE id = $1`, oldID); err != nil {
			return err
		}
		live[port.Name] = true
	}
	return nil
}

// tableCell splits an OID such as <table>.<column>.<index>.
func tableCell(oid, table string) (column, index int, ok bool) {
	rest, found := strings.CutPrefix(oid, table+".")
	if !found {
		return 0, 0, false
	}
	columnText, indexText, found := strings.Cut(rest, ".")
	if !found {
		return 0, 0, false
	}
	column, err1 := strconv.Atoi(columnText)
	index, err2 := strconv.Atoi(indexText)
	return column, index, err1 == nil && err2 == nil
}

func clampInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

// CounterDelta returns how much a counter grew. A smaller reading on a 32-bit counter is a wrap.
// After a reboot, or on a 64-bit counter that can't plausibly wrap, it is a reset and gives no rate.
func CounterDelta(prev, cur uint64, bits int, rebooted bool) (uint64, bool) {
	if rebooted {
		return 0, false
	}
	if cur >= prev {
		return cur - prev, true
	}
	if bits == 32 {
		return (1 << 32) - prev + cur, true
	}
	return 0, false
}

type portRate struct {
	in, out, inPps, outPps                                  float64
	inErrors, outErrors, inDiscards, outDiscards            float64
	inUcast, outUcast, inMcast, outMcast, inBcast, outBcast float64
}

// rates works out each port's traffic since the last poll and updates the remembered state.
func (p *Poller) rates(deviceID string, data DeviceData, now time.Time) (map[int]portRate, bool, map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev := p.state[deviceID]
	out := make(map[int]portRate, len(data.Ports))
	rebooted := prev != nil && data.UptimeSec < prev.uptimeSec
	next := &deviceState{at: now, uptimeSec: data.UptimeSec, counters: make(map[string]counterPair, len(data.Ports)), operUp: make(map[string]bool, len(data.Ports))}
	keys := portKeys(data.Ports)
	for _, port := range data.Ports {
		key := keys[port.Index]
		next.counters[key] = counterPair{in: port.InOct, out: port.OutOct, bits: port.CounterBits, inPkts: port.InPkts, outPkts: port.OutPkts, packetBits: port.PacketBits, inErrors: port.InErrors, outErrors: port.OutErr, inDiscards: port.InDiscards, outDiscards: port.OutDiscards,
			inUcast: port.InUcast, outUcast: port.OutUcast, inMcast: port.InMcast, outMcast: port.OutMcast, inBcast: port.InBcast, outBcast: port.OutBcast}
		next.operUp[key] = port.OperUp
		if prev == nil {
			continue
		}
		last, ok := prev.counters[key]
		elapsed := now.Sub(prev.at).Seconds()
		if !ok || elapsed <= 0 || last.bits != port.CounterBits {
			continue
		}
		inDelta, inOK := CounterDelta(last.in, port.InOct, port.CounterBits, rebooted)
		outDelta, outOK := CounterDelta(last.out, port.OutOct, port.CounterBits, rebooted)
		if inOK && outOK {
			rate := portRate{in: float64(inDelta) * 8 / elapsed, out: float64(outDelta) * 8 / elapsed}
			if last.packetBits == port.PacketBits {
				inPkts, inPktsOK := CounterDelta(last.inPkts, port.InPkts, port.PacketBits, rebooted)
				outPkts, outPktsOK := CounterDelta(last.outPkts, port.OutPkts, port.PacketBits, rebooted)
				if inPktsOK && outPktsOK {
					rate.inPps, rate.outPps = float64(inPkts)/elapsed, float64(outPkts)/elapsed
				}
			}
			// These counters are 32 bits on every device that reports them.
			perSecond := func(previous, current uint64) float64 {
				delta, ok := CounterDelta(previous, current, 32, rebooted)
				if !ok {
					return 0
				}
				return float64(delta) / elapsed
			}
			rate.inErrors, rate.outErrors = perSecond(last.inErrors, port.InErrors), perSecond(last.outErrors, port.OutErr)
			rate.inDiscards, rate.outDiscards = perSecond(last.inDiscards, port.InDiscards), perSecond(last.outDiscards, port.OutDiscards)
			// These are 64 bits where the device has them, so only a fall back to zero needs care.
			perSecondWide := func(previous, current uint64) float64 {
				if current < previous {
					return 0
				}
				return float64(current-previous) / elapsed
			}
			rate.inUcast, rate.outUcast = perSecondWide(last.inUcast, port.InUcast), perSecondWide(last.outUcast, port.OutUcast)
			rate.inMcast, rate.outMcast = perSecondWide(last.inMcast, port.InMcast), perSecondWide(last.outMcast, port.OutMcast)
			rate.inBcast, rate.outBcast = perSecondWide(last.inBcast, port.InBcast), perSecondWide(last.outBcast, port.OutBcast)
			out[port.Index] = rate
		}
	}
	p.state[deviceID] = next
	var prevOper map[string]bool
	if prev != nil {
		prevOper = prev.operUp
	}
	return out, rebooted, prevOper
}

func (p *Poller) store(ctx context.Context, job Job, data DeviceData, now time.Time, elapsedMs int) error {
	rates, rebooted, prevOper := p.rates(job.ID, data, now)
	keys := portKeys(data.Ports)
	portIDs := map[int]string{}
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		var oldStatus string
		var old DeviceData
		var polledBefore bool
		if err := tx.QueryRow(ctx, `SELECT status, sys_name, sys_descr, sys_location, sys_contact, last_polled_at IS NOT NULL FROM devices WHERE id = $1`, job.ID).
			Scan(&oldStatus, &old.SysName, &old.SysDescr, &old.SysLocation, &old.SysContact, &polledBefore); err != nil {
			return err
		}
		portsBefore, err := knownPorts(ctx, tx, job.ID)
		if err != nil {
			return err
		}
		if !polledBefore {
			if err := addEvent(ctx, tx, job, "good", firstPollMessage(data)); err != nil {
				return err
			}
		}
		for _, message := range deviceChanges(old, data) {
			if err := addEvent(ctx, tx, job, "warning", message); err != nil {
				return err
			}
		}
		if err := recordPortSpeedChanges(ctx, tx, job, data.Ports); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			UPDATE devices SET status = 'up', status_reason = '', sys_name = COALESCE(NULLIF($2, ''), sys_name), sys_descr = COALESCE(NULLIF($3, ''), sys_descr), sys_location = COALESCE(NULLIF($4, ''), sys_location), sys_contact = COALESCE(NULLIF($5, ''), sys_contact),
				uptime_s = $6,
				-- A device without the standard CPU table still shows the load its own processor readings give.
				cpu_percent = COALESCE($7::float8, (SELECT avg(e.value) FROM entities e WHERE e.device_id = $1 AND e.kind = 'processor' AND e.unit = '%' AND NOT e.ignored AND e.value BETWEEN 0 AND 100 AND e.last_seen > now() - interval '15 minutes')),
				last_polled_at = $8, last_poll_ms = $9, latency_ms = $10, ping_jitter_ms = $11, ping_loss = $12,
				ping_loss_avg = CASE WHEN $12::float8 IS NULL THEN NULL ELSE COALESCE(ping_loss_avg, $12::float8) * (1 - $13::float8) + $12::float8 * $13::float8 END
			WHERE id = $1`, job.ID, data.SysName, data.SysDescr, data.SysLocation, data.SysContact, data.UptimeSec, data.CPU, now, elapsedMs, data.LatencyMs, data.PingJitterMs, data.PingLoss, pingLossWeight)
		if err != nil {
			return err
		}
		if oldStatus == "down" || oldStatus == "snmp_down" {
			if err := addEvent(ctx, tx, job, "good", "Device is back up"); err != nil {
				return err
			}
		}
		if rebooted {
			if err := addEvent(ctx, tx, job, "warning", "Device restarted"); err != nil {
				return err
			}
		}
		if err := keepPortIdentity(ctx, tx, job.ID, data.Ports, keys); err != nil {
			return err
		}
		if err := revivePorts(ctx, tx, job, data.Ports, keys); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		indexes := make([]int32, 0, len(data.Ports))
		for _, port := range data.Ports {
			rate, hasRate := rates[port.Index]
			indexes = append(indexes, int32(port.Index))
			batch.Queue(`
				INSERT INTO ports (tenant_id, device_id, if_index, name, alias, if_type, speed_bps, admin_up, oper_up, in_bps, out_bps, in_errors, out_errors, mac, mtu, last_change_at, in_pps, out_pps,
					descr, duplex, pvid, trunk, in_discards, out_discards, in_unknown, promiscuous, connector_present, has_ipv6, vlans, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $16, $17, $18, $19, $20,
					$21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $32, now())
				ON CONFLICT (device_id, if_index) DO UPDATE SET name = $4, alias = $5, if_type = $6, speed_bps = $7, admin_up = $8, oper_up = $9,
					in_errors = $12, out_errors = $13, mac = $16, mtu = $17, last_change_at = $18,
					-- The first poll after a restart has nothing to compare with, which doesn't mean the traffic stopped.
					in_bps = CASE WHEN $14 THEN $10 ELSE ports.in_bps END, out_bps = CASE WHEN $14 THEN $11 ELSE ports.out_bps END,
					in_pps = CASE WHEN $14 THEN $19 ELSE ports.in_pps END, out_pps = CASE WHEN $14 THEN $20 ELSE ports.out_pps END,
					in_errors_rate = CASE WHEN $14 THEN $33 ELSE ports.in_errors_rate END, out_errors_rate = CASE WHEN $14 THEN $34 ELSE ports.out_errors_rate END,
					in_discards_rate = CASE WHEN $14 THEN $35 ELSE ports.in_discards_rate END, out_discards_rate = CASE WHEN $14 THEN $36 ELSE ports.out_discards_rate END,
					in_ucast_rate = CASE WHEN $14 THEN $37 ELSE ports.in_ucast_rate END, out_ucast_rate = CASE WHEN $14 THEN $38 ELSE ports.out_ucast_rate END,
					in_mcast_rate = CASE WHEN $14 THEN $39 ELSE ports.in_mcast_rate END, out_mcast_rate = CASE WHEN $14 THEN $40 ELSE ports.out_mcast_rate END,
					in_bcast_rate = CASE WHEN $14 THEN $41 ELSE ports.in_bcast_rate END, out_bcast_rate = CASE WHEN $14 THEN $42 ELSE ports.out_bcast_rate END,
					descr = $21, duplex = COALESCE(NULLIF($22, ''), ports.duplex), pvid = CASE WHEN $23 > 0 THEN $23 ELSE ports.pvid END,
					trunk = CASE WHEN $31 THEN $24 ELSE ports.trunk END, vlans = CASE WHEN $31 THEN $32 ELSE ports.vlans END, in_discards = $25, out_discards = $26, in_unknown = $27,
					promiscuous = $28, connector_present = $29, has_ipv6 = $30, updated_at = now(),
					baseline_mean = CASE WHEN $14 THEN settle(ports.baseline_mean) + $15 * (GREATEST($10::double precision, $11::double precision) - settle(ports.baseline_mean)) ELSE ports.baseline_mean END,
					baseline_var = CASE WHEN $14 THEN (1 - $15) * (settle(ports.baseline_var) + $15 * power(GREATEST($10::double precision, $11::double precision) - settle(ports.baseline_mean), 2)) ELSE ports.baseline_var END,
					baseline_samples = CASE WHEN $14 THEN ports.baseline_samples + 1 ELSE ports.baseline_samples END,
					-- The level of the last few minutes, for spotting a sudden jump (DDoS detection). While a
					-- jump lasts the level is held still, for at most thirty polls: after that the new level
					-- is simply how things are now.
					pps_recent = CASE WHEN $14 AND NOT (ports.recent_samples >= 10 AND ports.recent_skips < 30 AND ($19 >= 2 * settle(ports.pps_recent) + 1000 OR $10 >= 2 * settle(ports.bps_recent) + 1000000))
						THEN settle(ports.pps_recent) + GREATEST(0.1, 1.0 / (ports.recent_samples + 1)) * ($19::double precision - settle(ports.pps_recent)) ELSE ports.pps_recent END,
					bps_recent = CASE WHEN $14 AND NOT (ports.recent_samples >= 10 AND ports.recent_skips < 30 AND ($19 >= 2 * settle(ports.pps_recent) + 1000 OR $10 >= 2 * settle(ports.bps_recent) + 1000000))
						THEN settle(ports.bps_recent) + GREATEST(0.1, 1.0 / (ports.recent_samples + 1)) * ($10::double precision - settle(ports.bps_recent)) ELSE ports.bps_recent END,
					recent_samples = CASE WHEN $14 AND NOT (ports.recent_samples >= 10 AND ports.recent_skips < 30 AND ($19 >= 2 * settle(ports.pps_recent) + 1000 OR $10 >= 2 * settle(ports.bps_recent) + 1000000)) THEN ports.recent_samples + 1 ELSE ports.recent_samples END,
					-- Counted for as long as the port stays high, so that after thirty the level follows it and
					-- isn't held again for the same jump.
					recent_skips = CASE WHEN NOT $14 THEN ports.recent_skips WHEN (ports.recent_samples >= 10 AND ($19 >= 2 * settle(ports.pps_recent) + 1000 OR $10 >= 2 * settle(ports.bps_recent) + 1000000)) THEN ports.recent_skips + 1 ELSE 0 END
				RETURNING id::text`,
				job.TenantID, job.ID, port.Index, port.Name, port.Alias, port.Type, port.SpeedBps, port.AdminUp, port.OperUp,
				rate.in, rate.out, clampInt64(port.InErrors), clampInt64(port.OutErr), hasRate, baselineWeight,
				port.MAC, port.MTU, portLastChange(port.LastChangeTicks, data.UptimeSec, now), rate.inPps, rate.outPps,
				cleanText(port.Descr), port.Duplex, port.PVID, port.Trunk, clampInt64(port.InDiscards), clampInt64(port.OutDiscards), clampInt64(port.InUnknown),
				port.Promiscuous, port.ConnectorPresent, port.HasIPv6, port.VLANsKnown, portVLANs(port.VLANs), rate.inErrors, rate.outErrors, rate.inDiscards, rate.outDiscards,
				rate.inUcast, rate.outUcast, rate.inMcast, rate.outMcast, rate.inBcast, rate.outBcast).
				QueryRow(func(row pgx.Row) error {
					var id string
					if err := row.Scan(&id); err != nil {
						return err
					}
					portIDs[port.Index] = id
					return nil
				})
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		if err := archivePorts(ctx, tx, `device_id = $1 AND NOT (if_index = ANY($2))`, job.ID, indexes); err != nil {
			return err
		}
		for _, change := range portChanges(portsBefore, data.Ports) {
			if err := addEvent(ctx, tx, job, change.severity, change.message); err != nil {
				return err
			}
		}
		hours := &pgx.Batch{}
		for _, port := range data.Ports {
			rate, hasRate := rates[port.Index]
			if !hasRate {
				continue
			}
			// The WHERE keeps fast-polled ports from writing every time, and from counting more than slow ones.
			hours.Queue(`
				INSERT INTO port_baseline_hours AS h (port_id, tenant_id, hour_of_week, mean, updated_at) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (port_id, hour_of_week) DO UPDATE SET
					mean = settle(h.mean) + $6 * ($4 - settle(h.mean)),
					variance = (1 - $6) * (settle(h.variance) + $6 * power($4 - settle(h.mean), 2)),
					samples = h.samples + 1, updated_at = $5
				WHERE h.updated_at <= $5 - interval '4 minutes'`,
				portIDs[port.Index], job.TenantID, hourOfWeek(now), max(rate.in, rate.out), now, hourBaselineWeight)
		}
		if hours.Len() > 0 {
			if err := tx.SendBatch(ctx, hours).Close(); err != nil {
				return err
			}
		}
		for _, port := range data.Ports {
			if was, known := prevOper[keys[port.Index]]; known && was != port.OperUp && port.AdminUp {
				severity, message := "serious", "Port "+port.Name+" went down"
				if port.OperUp {
					severity, message = "good", "Port "+port.Name+" came up"
				}
				if err := addEvent(ctx, tx, job, severity, message); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store poll: %w", err)
	}
	samples := buildSamples(job, data, portIDs, now, time.Duration(elapsedMs)*time.Millisecond)
	if err := p.writer.Write(ctx, samples); err != nil {
		slog.Error("write metrics", "device", job.ID, "error", err)
	}
	return nil
}

func buildSamples(job Job, data DeviceData, portIDs map[int]string, at time.Time, took time.Duration) []metrics.Sample {
	device := map[string]string{"tenant": job.TenantID, "device": job.ID}
	samples := []metrics.Sample{
		{Name: "nocone_device_up", Labels: device, Value: 1, At: at},
		{Name: "nocone_device_reachable", Labels: device, Value: 1, At: at},
		{Name: "nocone_device_poll_seconds", Labels: device, Value: took.Seconds(), At: at},
		{Name: "nocone_device_uptime_seconds", Labels: device, Value: float64(data.UptimeSec), At: at},
	}
	if data.LatencyMs != nil {
		samples = append(samples, metrics.Sample{Name: "nocone_device_latency_ms", Labels: device, Value: *data.LatencyMs, At: at})
	}
	if data.CPU != nil {
		samples = append(samples, metrics.Sample{Name: "nocone_device_cpu_percent", Labels: device, Value: *data.CPU, At: at})
	}
	for _, reading := range []struct {
		name  string
		value *float64
	}{{"nocone_device_ping_loss_percent", data.PingLoss}, {"nocone_device_ping_min_ms", data.PingMinMs}, {"nocone_device_ping_max_ms", data.PingMaxMs}, {"nocone_device_ping_jitter_ms", data.PingJitterMs}} {
		if reading.value != nil {
			samples = append(samples, metrics.Sample{Name: reading.name, Labels: device, Value: *reading.value, At: at})
		}
	}
	for i, port := range data.Ports {
		if i >= maxPortSeries {
			slog.Warn("device has more ports than get graphs", "device", job.ID, "ports", len(data.Ports), "limit", maxPortSeries)
			break
		}
		id, ok := portIDs[port.Index]
		if !ok {
			continue
		}
		labels := map[string]string{"tenant": job.TenantID, "device": job.ID, "port": id}
		samples = appendPortDetailSamples(samples, labels, port, at)
		samples = append(samples,
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: labels, Value: float64(port.InOct), At: at},
			metrics.Sample{Name: "nocone_port_in_packets_total", Labels: labels, Value: float64(port.InPkts), At: at},
			metrics.Sample{Name: "nocone_port_out_packets_total", Labels: labels, Value: float64(port.OutPkts), At: at},
			metrics.Sample{Name: "nocone_port_in_errors_total", Labels: labels, Value: float64(port.InErrors), At: at},
			metrics.Sample{Name: "nocone_port_out_errors_total", Labels: labels, Value: float64(port.OutErr), At: at},
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: labels, Value: float64(port.OutOct), At: at},
		)
	}
	return samples
}

// deviceChanges describes what differs since the last poll. A value seen for the first time isn't a
// change, and neither is a device that stopped reporting one, which usually means a partial answer.
func deviceChanges(old, now DeviceData) []string {
	var out []string
	for _, field := range []struct{ label, was, is string }{
		{"Name", old.SysName, now.SysName},
		{"Location", old.SysLocation, now.SysLocation},
		{"Contact", old.SysContact, now.SysContact},
	} {
		was, is := cleanText(field.was), cleanText(field.is)
		if was != "" && is != "" && was != is {
			out = append(out, fmt.Sprintf("%s changed from %q to %q", field.label, was, is))
		}
	}
	// The description usually holds the software version, and can run to several lines.
	if was, is := cleanText(old.SysDescr), cleanText(now.SysDescr); was != "" && is != "" && was != is {
		out = append(out, "Software or description changed to: "+shorten(is, 200))
	}
	return out
}

func shorten(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return s
}

// recordPortSpeedChanges notes a port renegotiating, which often points to a cable or a far-end fault.
func recordPortSpeedChanges(ctx context.Context, tx pgx.Tx, job Job, ports []PortData) error {
	rows, err := tx.Query(ctx, `SELECT if_index, speed_bps FROM ports WHERE device_id = $1`, job.ID)
	if err != nil {
		return err
	}
	speeds := map[int]int64{}
	for rows.Next() {
		var index int
		var speed int64
		if err := rows.Scan(&index, &speed); err != nil {
			rows.Close()
			return err
		}
		speeds[index] = speed
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, port := range ports {
		was, seen := speeds[port.Index]
		is := port.SpeedBps
		if !seen || was == is || was == 0 || is == 0 {
			continue
		}
		message := fmt.Sprintf("Port %s speed changed from %d Mb/s to %d Mb/s", cleanText(port.Name), was/1_000_000, is/1_000_000)
		if err := addEvent(ctx, tx, job, "warning", message); err != nil {
			return err
		}
	}
	return nil
}

// knownPort is a port as it stood before this poll.
type knownPort struct {
	index, kind int
	name        string
}

func knownPorts(ctx context.Context, tx pgx.Tx, deviceID string) ([]knownPort, error) {
	rows, err := tx.Query(ctx, `SELECT if_index, if_type, name FROM ports WHERE device_id = $1`, deviceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (knownPort, error) {
		var p knownPort
		err := row.Scan(&p.index, &p.kind, &p.name)
		return p, err
	})
}

type portChange struct{ severity, message string }

// maxPortChanges is how many ports get a line each from one poll. More than that means something
// happened to the device as a whole, such as a restart dropping every session.
const maxPortChanges = 20

// portChanges describes ports that appeared, went or changed identity since the last poll. A port's
// up and down changes are logged elsewhere, but a PPP session never reports those: its interface
// simply exists while the session does, and usually gets a new number when it reconnects.
func portChanges(before []knownPort, now []PortData) []portChange {
	if len(before) == 0 {
		return nil // The first poll's summary covers these.
	}
	label := func(name string, index int) string {
		if name = cleanText(name); name != "" {
			return name
		}
		return strconv.Itoa(index)
	}
	wasNamed := make(map[string]knownPort, len(before))
	wasAt := make(map[int]knownPort, len(before))
	for _, p := range before {
		wasNamed[p.name] = p
		wasAt[p.index] = p
	}
	isNamed := make(map[string]bool, len(now))
	for _, p := range now {
		isNamed[p.Name] = true
	}
	renamed := map[string]bool{}
	var out []portChange
	added, removed := 0, 0
	for _, p := range now {
		was, known := wasNamed[p.Name]
		switch {
		case known && was.index != p.Index && p.Type == ifTypePPP:
			out = append(out, portChange{"good", "Port " + label(p.Name, p.Index) + " session reconnected"})
		case known:
		case p.Type == ifTypePPP:
			added++
			out = append(out, portChange{"good", "Port " + label(p.Name, p.Index) + " session started"})
		default:
			if holder, held := wasAt[p.Index]; held && holder.kind != ifTypePPP && !isNamed[holder.name] {
				renamed[holder.name] = true
				out = append(out, portChange{"warning", "Port " + label(holder.name, holder.index) + " renamed to " + label(p.Name, p.Index)})
				continue
			}
			added++
			out = append(out, portChange{"warning", "Port " + label(p.Name, p.Index) + " added"})
		}
	}
	for _, p := range before {
		if isNamed[p.name] || renamed[p.name] {
			continue
		}
		removed++
		if p.kind == ifTypePPP {
			out = append(out, portChange{"warning", "Port " + label(p.name, p.index) + " session ended"})
		} else {
			out = append(out, portChange{"warning", "Port " + label(p.name, p.index) + " removed"})
		}
	}
	if len(out) > maxPortChanges {
		return []portChange{{"warning", fmt.Sprintf("Port list changed: %d added, %d removed, %d other", added, removed, len(out)-added-removed)}}
	}
	return out
}

func firstPollMessage(data DeviceData) string {
	if data.PingLoss != nil || (data.SysName == "" && len(data.Ports) == 0) {
		return "Device answered its first ping"
	}
	return fmt.Sprintf("Device answered its first poll: %d ports found", len(data.Ports))
}

// pingLossWeight is how much the latest poll counts towards a device's running loss. It smooths out one
// bad poll, while a device losing some pings in many polls still shows up.
const pingLossWeight = 0.2

// recordLostPings notes a whole burst going unanswered, so that an outage shows as loss on the graph.
func (p *Poller) recordLostPings(ctx context.Context, job Job, at time.Time) error {
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE devices SET ping_loss = 100, ping_jitter_ms = NULL, ping_loss_avg = COALESCE(ping_loss_avg, 100) * (1 - $2::float8) + 100 * $2::float8 WHERE id = $1`, job.ID, pingLossWeight)
		return err
	})
	if err != nil {
		return err
	}
	labels := map[string]string{"tenant": job.TenantID, "device": job.ID}
	if err := p.writer.Write(ctx, []metrics.Sample{{Name: "nocone_device_ping_loss_percent", Labels: labels, Value: 100, At: at}}); err != nil {
		slog.Error("write metrics", "device", job.ID, "error", err)
	}
	return nil
}

func addEvent(ctx context.Context, tx pgx.Tx, job Job, severity, message string) error {
	_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, $3, $4)`, job.TenantID, job.ID, severity, message)
	return err
}

func (p *Poller) markDown(ctx context.Context, job Job, reason string, at time.Time, tookMs int) error {
	return p.setFailed(ctx, job, "down", "critical", "Device stopped responding", reason, at, tookMs)
}

func (p *Poller) setFailed(ctx context.Context, job Job, status, severity, event, reason string, now time.Time, tookMs int) error {
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1`, job.ID).Scan(&old); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // deleted while the poll was running
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET status = $5, status_reason = $2, last_polled_at = $3, last_poll_ms = $4, latency_ms = NULL WHERE id = $1`,
			job.ID, reason, now, tookMs, status); err != nil {
			return err
		}
		// The last rates are no longer true, so they mustn't count as current traffic.
		if _, err := tx.Exec(ctx, `UPDATE ports SET in_bps = 0, out_bps = 0 WHERE device_id = $1`, job.ID); err != nil {
			return err
		}
		if old != status {
			return addEvent(ctx, tx, job, severity, event)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record down: %w", err)
	}
	labels := map[string]string{"tenant": job.TenantID, "device": job.ID}
	if err := p.writer.Write(ctx, []metrics.Sample{{Name: "nocone_device_up", Labels: labels, Value: 0, At: now}, {Name: "nocone_device_reachable", Labels: labels, Value: reachable(status), At: now}}); err != nil {
		slog.Error("write metrics", "device", job.ID, "error", err)
	}
	return nil
}

// reachable is 1 for a device that answers, even if only to ping, as availability and SLAs count
// it. nocone_device_up is stricter: it's 1 only when the device was polled in full.
func reachable(status string) float64 {
	if status == "snmp_down" {
		return 1
	}
	return 0
}

// Test checks that a device answers with the given credentials, before it is saved.
func Test(ctx context.Context, host string, port int, creds snmp.Credentials) (string, error) {
	if creds.Version == snmp.VersionNone {
		if up, _ := Probe(ctx, host); !up {
			return "", errors.New("no answer to ping")
		}
		return "", nil
	}
	client, err := snmp.Dial(ctx, host, port, creds, snmp.Options{Timeout: 3 * time.Second, Retries: 1})
	if err != nil {
		return "", err
	}
	defer client.Close()
	res, err := client.Get(oidSysName)
	if err != nil {
		return "", err
	}
	return res[oidSysName].String(), nil
}

// Addresses answers SNMP at host and lists the IPv4 addresses the device reports as its own, so
// that one device reached on two of its addresses can be recognised. Loopback and unset addresses
// are left out. A device that won't list its addresses still counts as answering.
func Addresses(ctx context.Context, host string, port int, creds snmp.Credentials) ([]string, error) {
	if creds.Version == snmp.VersionNone {
		_, err := Test(ctx, host, port, creds)
		return nil, err
	}
	client, err := snmp.Dial(ctx, host, port, creds, snmp.Options{Timeout: 3 * time.Second, Retries: 1})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if _, err := client.Get(oidSysName); err != nil {
		return nil, err
	}
	const ipAdEntAddr = "1.3.6.1.2.1.4.20.1.1"
	rows, err := client.Walk(ipAdEntAddr)
	if err != nil {
		return nil, nil
	}
	var out []string
	for _, row := range rows {
		addr, err := netip.ParseAddr(strings.TrimPrefix(row.OID, ipAdEntAddr+"."))
		if err != nil || !addr.Is4() || addr.IsLoopback() || addr.IsUnspecified() {
			continue
		}
		out = append(out, addr.String())
	}
	return out, nil
}

// PortCounters is one reading of a port, taken on demand.
type PortCounters struct {
	InOctets  uint64 `json:"in_octets"`
	OutOctets uint64 `json:"out_octets"`
	InPkts    uint64 `json:"in_packets"`
	OutPkts   uint64 `json:"out_packets"`
	AdminUp   bool   `json:"admin_up"`
	OperUp    bool   `json:"oper_up"`
}

// ReadPort reads one port's counters straight from the device, for watching it live. It asks for
// this port only, so that it adds almost nothing to the device's load. SNMPv1 can't carry 64-bit
// values and fails the whole request if asked, so it's only asked for the older counters.
func (p *Poller) ReadPort(ctx context.Context, deviceID string, ifIndex int) (PortCounters, error) {
	job, err := p.LoadJob(ctx, deviceID)
	if err != nil {
		return PortCounters{}, err
	}
	plain, err := p.box.Open(job.Sealed, job.ID)
	if err != nil {
		return PortCounters{}, err
	}
	var creds snmp.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return PortCounters{}, err
	}
	client, err := snmp.Dial(ctx, job.Host, job.Port, creds, snmp.Options{Timeout: 2 * time.Second, Retries: 0})
	if err != nil {
		return PortCounters{}, err
	}
	defer client.Close()
	oid := func(table string, column int) string { return fmt.Sprintf("%s.%d.%d", table, column, ifIndex) }
	narrow := []string{oid(oidIfTable, 7), oid(oidIfTable, 8), oid(oidIfTable, 10), oid(oidIfTable, 11), oid(oidIfTable, 12), oid(oidIfTable, 16), oid(oidIfTable, 17), oid(oidIfTable, 18)}
	res, err := client.Get(narrow...)
	if err != nil {
		return PortCounters{}, err
	}
	out := PortCounters{
		AdminUp:   res[narrow[0]].Uint64() == 1,
		OperUp:    res[narrow[1]].Uint64() == 1,
		InOctets:  res[narrow[2]].Uint64(),
		InPkts:    res[narrow[3]].Uint64() + res[narrow[4]].Uint64(),
		OutOctets: res[narrow[5]].Uint64(),
		OutPkts:   res[narrow[6]].Uint64() + res[narrow[7]].Uint64(),
	}
	if creds.Version == "1" {
		return out, nil
	}
	wide := []string{oid(oidIfXTable, 6), oid(oidIfXTable, 7), oid(oidIfXTable, 8), oid(oidIfXTable, 9), oid(oidIfXTable, 10), oid(oidIfXTable, 11), oid(oidIfXTable, 12), oid(oidIfXTable, 13)}
	x, err := client.Get(wide...)
	if err != nil || !x[wide[0]].Exists() || x[wide[0]].Value == nil {
		// An agent without the newer table still gave a good reading above.
		return out, nil
	}
	out.InOctets = x[wide[0]].Uint64()
	out.OutOctets = x[wide[4]].Uint64()
	if x[wide[1]].Exists() && x[wide[1]].Value != nil {
		out.InPkts = x[wide[1]].Uint64() + x[wide[2]].Uint64() + x[wide[3]].Uint64()
		out.OutPkts = x[wide[5]].Uint64() + x[wide[6]].Uint64() + x[wide[7]].Uint64()
	}
	return out, nil
}

// appendPortDetailSamples adds a port's finer counters. Most ports never see a discard or a collision,
// so counters are only stored once they've moved, which saves storing thousands of zeros.
func appendPortDetailSamples(samples []metrics.Sample, labels map[string]string, port PortData, at time.Time) []metrics.Sample {
	add := func(name string, value uint64) {
		if value > 0 {
			samples = append(samples, metrics.Sample{Name: name, Labels: labels, Value: float64(value), At: at})
		}
	}
	add("nocone_port_in_ucast_total", port.InUcast)
	add("nocone_port_out_ucast_total", port.OutUcast)
	add("nocone_port_in_mcast_total", port.InMcast)
	add("nocone_port_out_mcast_total", port.OutMcast)
	add("nocone_port_in_bcast_total", port.InBcast)
	add("nocone_port_out_bcast_total", port.OutBcast)
	add("nocone_port_in_discards_total", port.InDiscards)
	add("nocone_port_out_discards_total", port.OutDiscards)
	add("nocone_port_in_ipv6_octets_total", port.IP6In)
	add("nocone_port_out_ipv6_octets_total", port.IP6Out)
	for kind, value := range port.Ethernet {
		if value > 0 {
			with := make(map[string]string, len(labels)+1)
			for k, v := range labels {
				with[k] = v
			}
			with["kind"] = kind
			samples = append(samples, metrics.Sample{Name: "nocone_port_ethernet_errors_total", Labels: with, Value: float64(value), At: at})
		}
	}
	return samples
}

// portVLANs is never nil, so that the column always holds a list.
func portVLANs(list []device.PortVLAN) []device.PortVLAN {
	if list == nil {
		return []device.PortVLAN{}
	}
	return list
}

// OIDReading is what a device answered for one OID.
type OIDReading struct {
	Text     string  `json:"text"`
	Number   float64 `json:"number"`
	IsNumber bool    `json:"is_number"`
	Type     string  `json:"type"`
}

// ErrNoSuchOID means the device answered, but has nothing at that OID.
var ErrNoSuchOID = errors.New("no such OID")

// ReadOID reads one OID from a device straight away, so a custom OID can be tried before it's saved.
func (p *Poller) ReadOID(ctx context.Context, deviceID, oid string) (OIDReading, error) {
	job, err := p.LoadJob(ctx, deviceID)
	if err != nil {
		return OIDReading{}, err
	}
	plain, err := p.box.Open(job.Sealed, job.ID)
	if err != nil {
		return OIDReading{}, err
	}
	var creds snmp.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return OIDReading{}, err
	}
	client, err := snmp.Dial(ctx, job.Host, job.Port, creds, snmp.Options{Timeout: 2 * time.Second, Retries: 1})
	if err != nil {
		return OIDReading{}, err
	}
	defer client.Close()
	res, err := client.Get(oid)
	if err != nil {
		return OIDReading{}, err
	}
	v, ok := res[oid]
	if !ok || !v.Exists() {
		return OIDReading{}, ErrNoSuchOID
	}
	text, number, isNumber := profile.Reading(v)
	return OIDReading{Text: text, Number: number, IsNumber: isNumber, Type: v.Type.String()}, nil
}

// hostUptimeAgent is true for server agents, Net-SNMP and Windows, whose own uptime isn't the host's.
func hostUptimeAgent(sysObjectID string) bool {
	return strings.HasPrefix(sysObjectID, "1.3.6.1.4.1.8072.") || strings.HasPrefix(sysObjectID, "1.3.6.1.4.1.311.")
}

// Package poller schedules and runs SNMP polls of every device.
package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/secret"
	"github.com/Pingomni/nocone/internal/snmp"
)

const (
	oidSysDescr    = "1.3.6.1.2.1.1.1.0"
	oidSysUpTime   = "1.3.6.1.2.1.1.3.0"
	oidSysContact  = "1.3.6.1.2.1.1.4.0"
	oidSysName     = "1.3.6.1.2.1.1.5.0"
	oidSysLocation = "1.3.6.1.2.1.1.6.0"
	oidIfDescr     = "1.3.6.1.2.1.2.2.1.2"
	oidIfType      = "1.3.6.1.2.1.2.2.1.3"
	oidIfSpeed     = "1.3.6.1.2.1.2.2.1.5"
	oidIfAdmin     = "1.3.6.1.2.1.2.2.1.7"
	oidIfOper      = "1.3.6.1.2.1.2.2.1.8"
	oidIfInOct     = "1.3.6.1.2.1.2.2.1.10"
	oidIfInErr     = "1.3.6.1.2.1.2.2.1.14"
	oidIfOutOct    = "1.3.6.1.2.1.2.2.1.16"
	oidIfOutErr    = "1.3.6.1.2.1.2.2.1.20"
	oidIfName      = "1.3.6.1.2.1.31.1.1.1.1"
	oidIfHCIn      = "1.3.6.1.2.1.31.1.1.1.6"
	oidIfHCOut     = "1.3.6.1.2.1.31.1.1.1.10"
	oidIfHighSpeed = "1.3.6.1.2.1.31.1.1.1.15"
	oidIfAlias     = "1.3.6.1.2.1.31.1.1.1.18"
	oidHrCPU       = "1.3.6.1.2.1.25.3.3.1.2"
)

const unreachableReason = "The device didn't answer SNMP. Check that it's online and that its address and credentials are right."

// Writer stores samples.
type Writer interface {
	Write(ctx context.Context, samples []metrics.Sample) error
}

// Poller finds due devices and polls them with a bounded worker pool.
type Poller struct {
	pool    *pgxpool.Pool
	box     *secret.Box
	writer  Writer
	slots   chan struct{}
	timeout time.Duration
	retries int

	mu    sync.Mutex
	state map[string]*deviceState
}

// deviceState remembers the previous counters so rates can be calculated.
type deviceState struct {
	at        time.Time
	uptimeSec int64
	counters  map[int]counterPair
	operUp    map[int]bool
}

type counterPair struct {
	in, out uint64
	bits    int
}

// Options tunes a Poller.
type Options struct {
	Workers int
	Timeout time.Duration
	Retries int
}

// New creates a Poller.
func New(pool *pgxpool.Pool, box *secret.Box, writer Writer, opts Options) *Poller {
	if opts.Workers == 0 {
		opts.Workers = 64
	}
	if opts.Timeout == 0 {
		opts.Timeout = 3 * time.Second
	}
	if opts.Retries == 0 {
		opts.Retries = 1
	}
	return &Poller{pool: pool, box: box, writer: writer, slots: make(chan struct{}, opts.Workers),
		timeout: opts.Timeout, retries: opts.Retries, state: map[string]*deviceState{}}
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
				SELECT id FROM devices WHERE next_poll_at <= now()
				ORDER BY next_poll_at LIMIT 1000 FOR UPDATE SKIP LOCKED
			)
			UPDATE devices d SET next_poll_at = now() + make_interval(secs => d.poll_interval_s)
			FROM due WHERE d.id = due.id
			RETURNING d.id::text, d.tenant_id::text, d.host, d.port, d.poll_interval_s, d.snmp_secret`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j Job
			if err := rows.Scan(&j.ID, &j.TenantID, &j.Host, &j.Port, &j.Interval, &j.Sealed); err != nil {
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
		return tx.QueryRow(ctx, `SELECT id::text, tenant_id::text, host, port, poll_interval_s, snmp_secret FROM devices WHERE id = $1`, deviceID).
			Scan(&j.ID, &j.TenantID, &j.Host, &j.Port, &j.Interval, &j.Sealed)
	})
	return j, err
}

// Poll collects one device and stores the results. An unreachable device is recorded as down,
// which is a normal outcome and not an error.
func (p *Poller) Poll(ctx context.Context, job Job) error {
	started := time.Now()
	plain, err := p.box.Open(job.Sealed, job.ID)
	if err != nil {
		return p.markDown(ctx, job, "Stored credentials can't be read. Re-enter them.", started)
	}
	var creds snmp.Credentials
	if err := json.Unmarshal(plain, &creds); err != nil {
		return p.markDown(ctx, job, "Stored credentials can't be read. Re-enter them.", started)
	}
	client, err := snmp.Dial(ctx, job.Host, job.Port, creds, snmp.Options{Timeout: p.timeout, Retries: p.retries})
	if err != nil {
		slog.Debug("open connection", "device", job.ID, "error", err)
		return p.markDown(ctx, job, unreachableReason, started)
	}
	defer client.Close()
	result, err := collect(client)
	if err != nil {
		slog.Debug("collect", "device", job.ID, "error", err)
		return p.markDown(ctx, job, unreachableReason, started)
	}
	return p.store(ctx, job, result, started)
}

// DeviceData is everything collected in one poll.
type DeviceData struct {
	SysName, SysDescr, SysLocation, SysContact string
	UptimeSec                                  int64
	CPU                                        *float64
	Ports                                      []PortData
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
}

func collect(c *snmp.Client) (DeviceData, error) {
	sys, err := c.Get(oidSysDescr, oidSysUpTime, oidSysContact, oidSysName, oidSysLocation)
	if err != nil {
		return DeviceData{}, err
	}
	data := DeviceData{
		SysDescr:    sys[oidSysDescr].String(),
		SysContact:  sys[oidSysContact].String(),
		SysName:     sys[oidSysName].String(),
		SysLocation: sys[oidSysLocation].String(),
		UptimeSec:   int64(sys[oidSysUpTime].Uint64() / 100),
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
	columns := []struct {
		oid string
		set func(*PortData, snmp.Var)
	}{
		{oidIfDescr, func(p *PortData, v snmp.Var) {
			if p.Name == "" {
				p.Name = v.String()
			}
		}},
		{oidIfType, func(p *PortData, v snmp.Var) { p.Type = int(v.Uint64()) }},
		{oidIfSpeed, func(p *PortData, v snmp.Var) { p.SpeedBps = clampInt64(v.Uint64()) }},
		{oidIfAdmin, func(p *PortData, v snmp.Var) { p.AdminUp = v.Uint64() == 1 }},
		{oidIfOper, func(p *PortData, v snmp.Var) { p.OperUp = v.Uint64() == 1 }},
		{oidIfInOct, func(p *PortData, v snmp.Var) { p.InOct = v.Uint64() }},
		{oidIfOutOct, func(p *PortData, v snmp.Var) { p.OutOct = v.Uint64() }},
		{oidIfInErr, func(p *PortData, v snmp.Var) { p.InErrors = v.Uint64() }},
		{oidIfOutErr, func(p *PortData, v snmp.Var) { p.OutErr = v.Uint64() }},
		{oidIfName, func(p *PortData, v snmp.Var) {
			if s := v.String(); s != "" {
				p.Name = s
			}
		}},
		{oidIfAlias, func(p *PortData, v snmp.Var) { p.Alias = v.String() }},
		// 64-bit counters and high-speed values replace the 32-bit ones where the device has them.
		{oidIfHCIn, func(p *PortData, v snmp.Var) { p.InOct = v.Uint64(); p.CounterBits = 64 }},
		{oidIfHCOut, func(p *PortData, v snmp.Var) { p.OutOct = v.Uint64() }},
		{oidIfHighSpeed, func(p *PortData, v snmp.Var) {
			if mbps := v.Uint64(); mbps > 0 {
				p.SpeedBps = clampInt64(mbps * 1_000_000)
			}
		}},
	}
	for _, col := range columns {
		rows, err := c.Walk(col.oid)
		if err != nil {
			return DeviceData{}, fmt.Errorf("walk %s: %w", col.oid, err)
		}
		for _, row := range rows {
			if index, ok := lastIndex(row.OID); ok {
				col.set(at(index), row)
			}
		}
	}
	for index := range ports {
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
	return data, nil
}

func lastIndex(oid string) (int, bool) {
	i := strings.LastIndexByte(oid, '.')
	if i < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(oid[i+1:])
	return n, err == nil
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

type portRate struct{ in, out float64 }

// rates works out each port's traffic since the last poll and updates the remembered state.
func (p *Poller) rates(deviceID string, data DeviceData, now time.Time) (map[int]portRate, bool, map[int]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev := p.state[deviceID]
	out := make(map[int]portRate, len(data.Ports))
	rebooted := prev != nil && data.UptimeSec < prev.uptimeSec
	next := &deviceState{at: now, uptimeSec: data.UptimeSec, counters: make(map[int]counterPair, len(data.Ports)), operUp: make(map[int]bool, len(data.Ports))}
	for _, port := range data.Ports {
		next.counters[port.Index] = counterPair{in: port.InOct, out: port.OutOct, bits: port.CounterBits}
		next.operUp[port.Index] = port.OperUp
		if prev == nil {
			continue
		}
		last, ok := prev.counters[port.Index]
		elapsed := now.Sub(prev.at).Seconds()
		if !ok || elapsed <= 0 || last.bits != port.CounterBits {
			continue
		}
		inDelta, inOK := CounterDelta(last.in, port.InOct, port.CounterBits, rebooted)
		outDelta, outOK := CounterDelta(last.out, port.OutOct, port.CounterBits, rebooted)
		if inOK && outOK {
			out[port.Index] = portRate{in: float64(inDelta) * 8 / elapsed, out: float64(outDelta) * 8 / elapsed}
		}
	}
	p.state[deviceID] = next
	var prevOper map[int]bool
	if prev != nil {
		prevOper = prev.operUp
	}
	return out, rebooted, prevOper
}

func (p *Poller) store(ctx context.Context, job Job, data DeviceData, started time.Time) error {
	now := time.Now()
	rates, rebooted, prevOper := p.rates(job.ID, data, now)
	elapsedMs := int(time.Since(started).Milliseconds())
	portIDs := map[int]string{}
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		var oldStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1`, job.ID).Scan(&oldStatus); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE devices SET status = 'up', status_reason = '', sys_name = $2, sys_descr = $3, sys_location = $4, sys_contact = $5,
				uptime_s = $6, cpu_percent = $7, last_polled_at = $8, last_poll_ms = $9
			WHERE id = $1`, job.ID, data.SysName, data.SysDescr, data.SysLocation, data.SysContact, data.UptimeSec, data.CPU, now, elapsedMs)
		if err != nil {
			return err
		}
		if oldStatus == "down" {
			if err := addEvent(ctx, tx, job, "good", "Device is back up"); err != nil {
				return err
			}
		}
		if rebooted {
			if err := addEvent(ctx, tx, job, "warning", "Device restarted"); err != nil {
				return err
			}
		}
		batch := &pgx.Batch{}
		indexes := make([]int32, 0, len(data.Ports))
		for _, port := range data.Ports {
			rate := rates[port.Index]
			indexes = append(indexes, int32(port.Index))
			batch.Queue(`
				INSERT INTO ports (tenant_id, device_id, if_index, name, alias, if_type, speed_bps, admin_up, oper_up, in_bps, out_bps, in_errors, out_errors, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now())
				ON CONFLICT (device_id, if_index) DO UPDATE SET name = $4, alias = $5, if_type = $6, speed_bps = $7, admin_up = $8, oper_up = $9,
					in_bps = $10, out_bps = $11, in_errors = $12, out_errors = $13, updated_at = now()
				RETURNING id::text`,
				job.TenantID, job.ID, port.Index, port.Name, port.Alias, port.Type, port.SpeedBps, port.AdminUp, port.OperUp,
				rate.in, rate.out, clampInt64(port.InErrors), clampInt64(port.OutErr)).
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
		if _, err := tx.Exec(ctx, `DELETE FROM ports WHERE device_id = $1 AND NOT (if_index = ANY($2))`, job.ID, indexes); err != nil {
			return err
		}
		for _, port := range data.Ports {
			if was, known := prevOper[port.Index]; known && was != port.OperUp && port.AdminUp {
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
	samples := buildSamples(job, data, portIDs, now, time.Since(started))
	if err := p.writer.Write(ctx, samples); err != nil {
		slog.Error("write metrics", "device", job.ID, "error", err)
	}
	return nil
}

func buildSamples(job Job, data DeviceData, portIDs map[int]string, at time.Time, took time.Duration) []metrics.Sample {
	device := map[string]string{"tenant": job.TenantID, "device": job.ID}
	samples := []metrics.Sample{
		{Name: "nocone_device_up", Labels: device, Value: 1, At: at},
		{Name: "nocone_device_poll_seconds", Labels: device, Value: took.Seconds(), At: at},
	}
	if data.CPU != nil {
		samples = append(samples, metrics.Sample{Name: "nocone_device_cpu_percent", Labels: device, Value: *data.CPU, At: at})
	}
	for _, port := range data.Ports {
		id, ok := portIDs[port.Index]
		if !ok {
			continue
		}
		labels := map[string]string{"tenant": job.TenantID, "device": job.ID, "port": id}
		samples = append(samples,
			metrics.Sample{Name: "nocone_port_in_octets_total", Labels: labels, Value: float64(port.InOct), At: at},
			metrics.Sample{Name: "nocone_port_out_octets_total", Labels: labels, Value: float64(port.OutOct), At: at},
		)
	}
	return samples
}

func addEvent(ctx context.Context, tx pgx.Tx, job Job, severity, message string) error {
	_, err := tx.Exec(ctx, `INSERT INTO device_events (tenant_id, device_id, severity, message) VALUES ($1, $2, $3, $4)`, job.TenantID, job.ID, severity, message)
	return err
}

func (p *Poller) markDown(ctx context.Context, job Job, reason string, started time.Time) error {
	now := time.Now()
	err := db.InTenant(ctx, p.pool, job.TenantID, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1`, job.ID).Scan(&old); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // deleted while the poll was running
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET status = 'down', status_reason = $2, last_polled_at = $3, last_poll_ms = $4 WHERE id = $1`,
			job.ID, reason, now, int(time.Since(started).Milliseconds())); err != nil {
			return err
		}
		// The last rates are no longer true, so they mustn't count as current traffic.
		if _, err := tx.Exec(ctx, `UPDATE ports SET in_bps = 0, out_bps = 0 WHERE device_id = $1`, job.ID); err != nil {
			return err
		}
		if old != "down" {
			return addEvent(ctx, tx, job, "critical", "Device stopped responding")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record down: %w", err)
	}
	labels := map[string]string{"tenant": job.TenantID, "device": job.ID}
	if err := p.writer.Write(ctx, []metrics.Sample{{Name: "nocone_device_up", Labels: labels, Value: 0, At: now}}); err != nil {
		slog.Error("write metrics", "device", job.ID, "error", err)
	}
	return nil
}

// Test checks that a device answers with the given credentials, before it is saved.
func Test(ctx context.Context, host string, port int, creds snmp.Credentials) (string, error) {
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

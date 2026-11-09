package flow

import (
	"context"
	"log/slog"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

const (
	// keepPerMinute is how many conversations each device keeps per minute. The rest are added up.
	keepPerMinute = 100
	// maxLivePerDevice bounds memory if an exporter reports endless addresses, as during a scan.
	maxLivePerDevice = 20000
	maxExporters     = 10000
	other            = "other"
)

// Resolver finds which device an address belongs to.
type Resolver func(ctx context.Context, ip string) (tenantID, deviceID string, ok bool)

type key struct {
	src, dst string
	protocol uint8
	dstPort  uint16
}

type totals struct{ bytes, packets uint64 }

type deviceFlows struct {
	tenantID string
	flows    map[key]*totals
}

// Collector receives flows and writes each device's top talkers once a minute.
type Collector struct {
	pool    *pgxpool.Pool
	resolve Resolver

	mu       sync.Mutex
	decoders map[string]*Decoder
	devices  map[string]*deviceFlows
	// Dropped counts packets from unknown sources or that couldn't be read.
	Dropped atomic.Uint64
	ddos    *DDoS
}

// WatchForDDoS passes every record to a DDoS detector as well.
func (c *Collector) WatchForDDoS(d *DDoS) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ddos = d
}

// NewCollector creates a Collector.
func NewCollector(pool *pgxpool.Pool, resolve Resolver) *Collector {
	return &Collector{pool: pool, resolve: resolve, decoders: map[string]*Decoder{}, devices: map[string]*deviceFlows{}}
}

// Serve listens until ctx is cancelled, writing a minute's totals as each one ends.
func (c *Collector) Serve(ctx context.Context, addr string) error {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if err := c.Flush(ctx, now.Add(-time.Minute)); err != nil && ctx.Err() == nil {
					slog.Error("write flows", "error", err)
				}
			}
		}
	}()
	defer wg.Wait()
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		udp, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		c.Handle(ctx, buf[:n], udp.IP.String())
	}
}

// Handle takes one packet. NetFlow has no authentication, so anything claiming to come from a
// known device is believed: exporters should only be able to reach this port from trusted networks.
func (c *Collector) Handle(ctx context.Context, packet []byte, source string) {
	tenantID, deviceID, ok := c.resolve(ctx, source)
	if !ok {
		c.Dropped.Add(1)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	decoder, ok := c.decoders[source]
	if !ok {
		if len(c.decoders) >= maxExporters {
			c.Dropped.Add(1)
			return
		}
		decoder = NewDecoder()
		c.decoders[source] = decoder
	}
	records, err := decoder.Decode(packet)
	if err != nil {
		c.Dropped.Add(1)
	}
	if c.ddos != nil && len(records) > 0 {
		c.ddos.Observe(tenantID, deviceID, records)
	}
	device, ok := c.devices[deviceID]
	if !ok {
		device = &deviceFlows{tenantID: tenantID, flows: map[key]*totals{}}
		c.devices[deviceID] = device
	}
	for _, r := range records {
		if !r.Src.IsValid() || !r.Dst.IsValid() {
			continue
		}
		k := key{r.Src.Unmap().String(), r.Dst.Unmap().String(), r.Protocol, r.DstPort}
		t, ok := device.flows[k]
		if !ok {
			if len(device.flows) >= maxLivePerDevice {
				k = key{src: other, dst: other}
				t = device.flows[k]
			}
			if t == nil {
				t = &totals{}
				device.flows[k] = t
			}
		}
		t.bytes = addCapped(t.bytes, r.Bytes)
		t.packets = addCapped(t.packets, r.Packets)
	}
}

// addCapped keeps totals within what the database's bigint can hold, whatever a packet claims.
func addCapped(a, b uint64) uint64 {
	const limit = 1 << 62
	if b >= limit || a >= limit-b {
		return limit
	}
	return a + b
}

// Flush writes the current totals, as belonging to the minute of at, and starts again.
func (c *Collector) Flush(ctx context.Context, at time.Time) error {
	c.mu.Lock()
	devices := c.devices
	c.devices = map[string]*deviceFlows{}
	c.mu.Unlock()
	minute := at.Truncate(time.Minute)
	var firstErr error
	for deviceID, device := range devices {
		if len(device.flows) == 0 {
			continue
		}
		err := db.InTenant(ctx, c.pool, device.tenantID, func(tx pgx.Tx) error {
			batch := &pgx.Batch{}
			for k, t := range top(device.flows) {
				batch.Queue(`
					INSERT INTO flow_minutes (tenant_id, device_id, minute, src, dst, protocol, dst_port, bytes, packets)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
					ON CONFLICT (device_id, minute, src, dst, protocol, dst_port)
					DO UPDATE SET bytes = LEAST(flow_minutes.bytes + EXCLUDED.bytes, 4611686018427387904), packets = LEAST(flow_minutes.packets + EXCLUDED.packets, 4611686018427387904)`,
					device.tenantID, deviceID, minute, k.src, k.dst, int(k.protocol), int(k.dstPort), int64(t.bytes), int64(t.packets))
			}
			return tx.SendBatch(ctx, batch).Close()
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// top keeps the biggest conversations and adds the rest into one row.
func top(flows map[key]*totals) map[key]*totals {
	if len(flows) <= keepPerMinute {
		return flows
	}
	keys := make([]key, 0, len(flows))
	for k := range flows {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return flows[keys[i]].bytes > flows[keys[j]].bytes })
	out := make(map[key]*totals, keepPerMinute+1)
	rest := &totals{}
	for i, k := range keys {
		if i < keepPerMinute && k.src != other {
			out[k] = flows[k]
			continue
		}
		rest.bytes = addCapped(rest.bytes, flows[k].bytes)
		rest.packets = addCapped(rest.packets, flows[k].packets)
	}
	if rest.bytes > 0 || rest.packets > 0 {
		out[key{src: other, dst: other}] = rest
	}
	return out
}

// Prune removes minutes older than keep.
func Prune(ctx context.Context, pool *pgxpool.Pool, keep time.Duration, now time.Time) error {
	return db.AsSystem(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM flow_minutes WHERE minute < $1`, now.Add(-keep))
		return err
	})
}

// Talker is one row of a top talkers report.
type Talker struct {
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	Protocol int    `json:"protocol"`
	DstPort  int    `json:"dst_port"`
	Bytes    int64  `json:"bytes"`
	Packets  int64  `json:"packets"`
}

// TopTalkers returns a device's biggest conversations since a time. Scoped users are limited by
// the database's row policy.
func TopTalkers(ctx context.Context, pool *pgxpool.Pool, tenantID, deviceID string, since time.Time, limit int) ([]Talker, error) {
	out := []Talker{}
	err := db.InTenant(ctx, pool, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT src, dst, protocol, dst_port, LEAST(sum(bytes), 9000000000000000000)::bigint, LEAST(sum(packets), 9000000000000000000)::bigint
			FROM flow_minutes WHERE ($1 = '' OR device_id::text = $1) AND minute >= $2
			GROUP BY src, dst, protocol, dst_port ORDER BY 5 DESC LIMIT $3`, deviceID, since, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Talker
			if err := rows.Scan(&t.Src, &t.Dst, &t.Protocol, &t.DstPort, &t.Bytes, &t.Packets); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

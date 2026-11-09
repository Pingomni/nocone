// Package gnmi receives streaming telemetry from devices over gNMI, and stores it as metrics.
package gnmi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"hash/fnv"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/secret"
)

const (
	// DefaultPath is interface counters, in the OpenConfig model most vendors support.
	DefaultPath = "/interfaces/interface/state/counters"
	sampleEvery = 30 * time.Second
	flushEvery  = 15 * time.Second
	reconcile   = 30 * time.Second
	maxBackoff  = 2 * time.Minute
	// maxSeries bounds what one device can add to the metric store, however much it sends.
	maxSeries = 5000
	maxPaths  = 20
	// maxPending bounds the values one device can have waiting between flushes, and maxPathText the
	// length of a path it sends, so a device can't grow the shared poller's memory or the metric
	// store's labels however fast or long it streams.
	maxPending  = 4 * maxSeries
	maxPathText = 512
)

// Writer stores samples.
type Writer interface {
	Write(ctx context.Context, samples []metrics.Sample) error
}

// Credentials are a device's gNMI login.
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Target is a device to stream from.
type Target struct {
	DeviceID, TenantID, Address string
	Paths                       []string
	Creds                       Credentials
}

// CheckAddress refuses what can't be dialled, and is shared with the API that takes the setting.
func CheckAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return errors.New("enter the address as host:port")
	}
	return nil
}

// ParsePath turns /a/b[name=x]/c into its gNMI form.
func ParsePath(text string) (*pb.Path, error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") || len(text) > 512 {
		return nil, fmt.Errorf("path %q must start with /", text)
	}
	path := &pb.Path{}
	for _, part := range strings.Split(strings.Trim(text, "/"), "/") {
		if part == "" {
			continue
		}
		name, rest, hasKey := strings.Cut(part, "[")
		elem := &pb.PathElem{Name: name}
		if name == "" {
			return nil, fmt.Errorf("path %q has an empty part", text)
		}
		if hasKey {
			if !strings.HasSuffix(rest, "]") {
				return nil, fmt.Errorf("path %q has an unfinished key", text)
			}
			key, value, ok := strings.Cut(strings.TrimSuffix(rest, "]"), "=")
			if !ok || key == "" {
				return nil, fmt.Errorf("path %q has a key without a value", text)
			}
			elem.Key = map[string]string{key: value}
		}
		path.Elem = append(path.Elem, elem)
	}
	return path, nil
}

func pathText(prefix, path *pb.Path) string {
	var b strings.Builder
	for _, p := range []*pb.Path{prefix, path} {
		for _, elem := range p.GetElem() {
			b.WriteByte('/')
			b.WriteString(elem.GetName())
			keys := make([]string, 0, len(elem.GetKey()))
			for k := range elem.GetKey() {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "[%s=%s]", k, elem.GetKey()[k])
			}
		}
	}
	return b.String()
}

// numeric reads a value as a number. Text and structures have no place in the metric store.
func numeric(v *pb.TypedValue) (float64, bool) {
	var n float64
	switch val := v.GetValue().(type) {
	case *pb.TypedValue_IntVal:
		n = float64(val.IntVal)
	case *pb.TypedValue_UintVal:
		n = float64(val.UintVal)
	case *pb.TypedValue_DoubleVal:
		n = val.DoubleVal
	case *pb.TypedValue_FloatVal: //nolint:staticcheck // older devices still send this
		n = float64(val.FloatVal) //nolint:staticcheck
	case *pb.TypedValue_BoolVal:
		if val.BoolVal {
			n = 1
		}
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

// Collector keeps a subscription open to each target. With several servers, a database lock per
// target makes sure that only one of them streams it, and another takes over if that one stops.
type Collector struct {
	pool   *pgxpool.Pool
	box    *secret.Box
	writer Writer
	dial   func(address string) []grpc.DialOption
}

// NewCollector creates a Collector that checks devices' certificates against a CA file. Each login
// holds a password, so checking is only skipped if skipVerify explicitly says so.
func NewCollector(pool *pgxpool.Pool, box *secret.Box, writer Writer, caFile string, skipVerify bool) (*Collector, error) {
	settings := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: skipVerify} //nolint:gosec // chosen by the operator
	if caFile != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read gNMI CA: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return nil, errors.New("the gNMI CA file holds no certificates")
		}
		settings.RootCAs = roots
	}
	return &Collector{pool: pool, box: box, writer: writer, dial: func(string) []grpc.DialOption {
		return []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(settings))}
	}}, nil
}

// usePlaintext turns TLS off, for tests.
func (c *Collector) usePlaintext() {
	c.dial = func(string) []grpc.DialOption {
		return []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	}
}

// Run manages subscriptions until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) {
	running := map[string]context.CancelFunc{}
	versions := map[string]string{}
	var wg sync.WaitGroup
	defer func() {
		for _, stop := range running {
			stop()
		}
		wg.Wait()
	}()
	ticker := time.NewTicker(reconcile)
	defer ticker.Stop()
	for {
		targets, err := c.load(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("load gNMI targets", "error", err)
		} else {
			wanted := map[string]bool{}
			for _, target := range targets {
				version := fmt.Sprint(target.Address, target.Paths, target.Creds)
				wanted[target.DeviceID] = true
				if versions[target.DeviceID] == version {
					continue
				}
				if stop, ok := running[target.DeviceID]; ok {
					stop()
				}
				streamCtx, stop := context.WithCancel(ctx)
				running[target.DeviceID], versions[target.DeviceID] = stop, version
				wg.Add(1)
				go func() {
					defer wg.Done()
					c.keepStreaming(streamCtx, target)
				}()
			}
			for id, stop := range running {
				if !wanted[id] {
					stop()
					delete(running, id)
					delete(versions, id)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Collector) load(ctx context.Context) ([]Target, error) {
	var out []Target
	err := db.AsSystem(ctx, c.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT device_id::text, tenant_id::text, address, secret, paths FROM gnmi_targets WHERE `+db.TenantActive)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Target
			var sealed []byte
			if err := rows.Scan(&t.DeviceID, &t.TenantID, &t.Address, &sealed, &t.Paths); err != nil {
				return err
			}
			plain, err := c.box.Open(sealed, "gnmi:"+t.DeviceID)
			if err != nil {
				slog.Error("read gNMI credentials", "device", t.DeviceID, "error", err)
				continue
			}
			if err := json.Unmarshal(plain, &t.Creds); err != nil {
				slog.Error("read gNMI credentials", "device", t.DeviceID, "error", err)
				continue
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

func lockKey(deviceID string) int64 {
	h := fnv.New64a()
	h.Write([]byte("gnmi:" + deviceID))
	return int64(h.Sum64()) //nolint:gosec // any 64 bits will do
}

func (c *Collector) keepStreaming(ctx context.Context, t Target) {
	backoff := time.Second
	for ctx.Err() == nil {
		held, err := c.withLock(ctx, t, func() error { return c.Stream(ctx, t) })
		switch {
		case ctx.Err() != nil:
			return
		case !held: // another server has it
			backoff = reconcile
		case err != nil:
			slog.Warn("gNMI stream ended", "device", t.DeviceID, "error", err)
			c.record(ctx, t, "failed", err.Error(), false)
			backoff = min(backoff*2, maxBackoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// withLock runs fn only if this server takes the target's lock. A lock belongs to its own
// connection, so it goes when the server does.
func (c *Collector) withLock(ctx context.Context, t Target, fn func() error) (bool, error) {
	held, err := db.WithLock(ctx, c.pool, lockKey(t.DeviceID), fn)
	if err != nil {
		return true, err
	}
	return held, nil
}

func (c *Collector) record(ctx context.Context, t Target, status, detail string, updated bool) {
	if c.pool == nil {
		return
	}
	if len(detail) > 500 {
		detail = detail[:500]
	}
	err := db.InTenant(ctx, c.pool, t.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE gnmi_targets SET status = $2, detail = $3, last_update = CASE WHEN $4 THEN now() ELSE last_update END WHERE device_id = $1`, t.DeviceID, status, detail, updated)
		return err
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("record gNMI status", "device", t.DeviceID, "error", err)
	}
}

// Stream subscribes and stores what arrives, until the stream ends or ctx is cancelled.
func (c *Collector) Stream(ctx context.Context, t Target) error {
	subscriptions := make([]*pb.Subscription, 0, len(t.Paths))
	for _, text := range t.Paths {
		path, err := ParsePath(text)
		if err != nil {
			return err
		}
		subscriptions = append(subscriptions, &pb.Subscription{Path: path, Mode: pb.SubscriptionMode_SAMPLE, SampleInterval: uint64(sampleEvery.Nanoseconds())})
	}
	// The address is the tenant's, so it's held to the tenant's address policy.
	options := append(c.dial(t.Address), grpc.WithContextDialer(func(dctx context.Context, addr string) (net.Conn, error) {
		return netguard.TargetDialer(netguard.ForTenant(dctx, t.TenantID), "tcp", addr)
	}))
	conn, err := grpc.NewClient(t.Address, options...)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()
	streamCtx := metadata.AppendToOutgoingContext(ctx, "username", t.Creds.Username, "password", t.Creds.Password)
	stream, err := pb.NewGNMIClient(conn).Subscribe(streamCtx)
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	if err := stream.Send(&pb.SubscribeRequest{Request: &pb.SubscribeRequest_Subscribe{Subscribe: &pb.SubscriptionList{
		Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_JSON, Subscription: subscriptions,
	}}}); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	return c.receive(ctx, t, stream)
}

type receiver interface {
	Recv() (*pb.SubscribeResponse, error)
}

func (c *Collector) receive(ctx context.Context, t Target, stream receiver) error {
	seen := map[string]bool{}
	var mu sync.Mutex
	var pending []metrics.Sample
	flush := func() {
		mu.Lock()
		batch := pending
		pending = nil
		mu.Unlock()
		if len(batch) == 0 {
			return
		}
		if err := c.writer.Write(ctx, batch); err != nil {
			slog.Error("write gNMI metrics", "device", t.DeviceID, "error", err)
		}
		c.record(ctx, t, "streaming", "", true)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(flushEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				flush()
			}
		}
	}()
	defer flush()
	c.record(ctx, t, "streaming", "", false)
	warned, warnedPending := false, false
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return errors.New("the device closed the stream")
		}
		if err != nil {
			return err
		}
		update := response.GetUpdate()
		if update == nil {
			continue
		}
		at := time.Unix(0, update.GetTimestamp())
		// A device with a wrong or missing clock shouldn't scatter points through history.
		if update.GetTimestamp() <= 0 || time.Since(at).Abs() > time.Hour {
			at = time.Now()
		}
		mu.Lock()
		for _, u := range update.GetUpdate() {
			value, ok := numeric(u.GetVal())
			if !ok {
				continue
			}
			path := pathText(update.GetPrefix(), u.GetPath())
			if len(path) > maxPathText {
				continue
			}
			if len(pending) >= maxPending {
				if !warnedPending {
					slog.Warn("device sends gNMI values faster than they are kept", "device", t.DeviceID, "limit", maxPending)
					warnedPending = true
				}
				continue
			}
			if !seen[path] {
				if len(seen) >= maxSeries {
					if !warned {
						slog.Warn("device sends more gNMI values than are kept", "device", t.DeviceID, "limit", maxSeries)
						warned = true
					}
					continue
				}
				seen[path] = true
			}
			pending = append(pending, metrics.Sample{
				Name:   "nocone_gnmi_value",
				Labels: map[string]string{"tenant": t.TenantID, "device": t.DeviceID, "path": path},
				Value:  value, At: at,
			})
		}
		mu.Unlock()
	}
}

// Store is the API's side of gNMI targets.
type Store struct {
	pool *pgxpool.Pool
	box  *secret.Box
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, box *secret.Box) *Store { return &Store{pool: pool, box: box} }

// TargetInfo describes a target without its credentials.
type TargetInfo struct {
	Address    string     `json:"address"`
	Username   string     `json:"username"`
	Paths      []string   `json:"paths"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
	LastUpdate *time.Time `json:"last_update"`
}

// Save sets a device's target. Credentials must be given every time, so a changed address can't
// send old ones somewhere new.
func (s *Store) Save(ctx context.Context, tenantID, deviceID, address string, creds Credentials, paths []string) error {
	if err := CheckAddress(address); err != nil {
		return err
	}
	if creds.Username == "" || creds.Password == "" {
		return errors.New("enter the username and password")
	}
	if len(paths) == 0 {
		paths = []string{DefaultPath}
	}
	if len(paths) > maxPaths {
		return fmt.Errorf("at most %d paths", maxPaths)
	}
	for _, path := range paths {
		if _, err := ParsePath(path); err != nil {
			return err
		}
	}
	plain, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	sealed, err := s.box.Seal(plain, "gnmi:"+deviceID)
	if err != nil {
		return err
	}
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO gnmi_targets (device_id, tenant_id, address, secret, paths) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (device_id) DO UPDATE SET address = $3, secret = $4, paths = $5, status = 'waiting', detail = '', updated_at = now()`,
			deviceID, tenantID, address, sealed, paths)
		return err
	})
}

// Get returns a device's target, or nil if it has none.
func (s *Store) Get(ctx context.Context, tenantID, deviceID string) (*TargetInfo, error) {
	var info TargetInfo
	var sealed []byte
	err := db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT address, secret, paths, status, detail, last_update FROM gnmi_targets WHERE device_id = $1`, deviceID).
			Scan(&info.Address, &sealed, &info.Paths, &info.Status, &info.Detail, &info.LastUpdate)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if plain, err := s.box.Open(sealed, "gnmi:"+deviceID); err == nil {
		var creds Credentials
		if json.Unmarshal(plain, &creds) == nil {
			info.Username = creds.Username
		}
	}
	return &info, nil
}

// Delete stops streaming from a device.
func (s *Store) Delete(ctx context.Context, tenantID, deviceID string) error {
	return db.InTenant(ctx, s.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM gnmi_targets WHERE device_id = $1`, deviceID)
		return err
	})
}

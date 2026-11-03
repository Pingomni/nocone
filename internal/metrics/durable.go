package metrics

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	retries       = 2
	retryDelay    = 200 * time.Millisecond
	replayEvery   = 5 * time.Second
	replayPerTick = 200
)

// Writer stores samples.
type Writer interface {
	Write(ctx context.Context, samples []Sample) error
}

// Durable keeps samples when the metric store is down, on disk up to a limit, and sends them
// when it returns. Samples carry their own timestamps, so graphs fill in afterwards.
type Durable struct {
	client   *Client
	dir      string
	maxBytes int64

	mu   sync.Mutex
	used int64
	// Spooled and Dropped count batches kept on disk and lost to the limit.
	Spooled, Dropped atomic.Uint64
}

// NewDurable creates a Durable that spools to dir.
func NewDurable(client *Client, dir string, maxBytes int64) (*Durable, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create metric spool: %w", err)
	}
	d := &Durable{client: client, dir: dir, maxBytes: maxBytes}
	for _, file := range d.files() {
		if info, err := os.Stat(file); err == nil {
			d.used += info.Size()
		}
	}
	return d, nil
}

// Write sends samples, retrying briefly, and otherwise keeps them for later. Only a sample that
// can't be kept is an error.
func (d *Durable) Write(ctx context.Context, samples []Sample) error {
	if len(samples) == 0 {
		return nil
	}
	var b bytes.Buffer
	for _, s := range samples {
		encodeSample(&b, s)
	}
	data := b.Bytes()
	// While older samples wait, a failing store is known, so don't hold up a poll retrying.
	attempts := retries + 1
	if d.pending() {
		attempts = 1
	}
	var err error
	for attempt := range attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(retryDelay):
			}
		}
		if ctx.Err() != nil {
			break
		}
		if err = d.client.send(ctx, data); err == nil || errors.Is(err, errRejected) {
			return err
		}
	}
	return d.spool(data)
}

func (d *Durable) pending() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.used > 0
}

func (d *Durable) files() []string {
	files, err := filepath.Glob(filepath.Join(d.dir, "*.prom"))
	if err != nil {
		return nil
	}
	sort.Strings(files)
	return files
}

// spool keeps a batch, through a temporary file so that a crash can't leave half of one.
func (d *Durable) spool(data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropOldest(int64(len(data)))
	if d.used+int64(len(data)) > d.maxBytes {
		d.Dropped.Add(1)
		return errors.New("metric store unavailable and the spool is full")
	}
	name := filepath.Join(d.dir, fmt.Sprintf("%020d.prom", time.Now().UnixNano()))
	if err := os.WriteFile(name+".tmp", data, 0o600); err != nil {
		return fmt.Errorf("spool metrics: %w", err)
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		return fmt.Errorf("spool metrics: %w", err)
	}
	d.used += int64(len(data))
	d.Spooled.Add(1)
	return nil
}

// dropOldest makes room. The oldest points matter least, once an outage runs past the limit.
func (d *Durable) dropOldest(need int64) {
	for _, file := range d.files() {
		if d.used+need <= d.maxBytes {
			return
		}
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		if err := os.Remove(file); err == nil {
			d.used -= info.Size()
			d.Dropped.Add(1)
			slog.Warn("metric spool full, dropped the oldest batch")
		}
	}
}

// Run replays spooled batches, oldest first, until ctx is cancelled.
func (d *Durable) Run(ctx context.Context) {
	ticker := time.NewTicker(replayEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.Replay(ctx)
		}
	}
}

// Replay sends what's waiting, stopping at the first failure so that order is kept.
func (d *Durable) Replay(ctx context.Context) {
	for i, file := range d.files() {
		if i >= replayPerTick {
			return
		}
		data, err := os.ReadFile(file)
		if err != nil {
			slog.Error("read metric spool", "error", err)
			continue
		}
		err = d.client.send(ctx, data)
		if err != nil && !errors.Is(err, errRejected) {
			return
		}
		if err != nil {
			slog.Error("metric store refused a spooled batch, discarding it", "error", err)
		}
		d.mu.Lock()
		if removeErr := os.Remove(file); removeErr == nil {
			d.used -= int64(len(data))
		}
		d.mu.Unlock()
	}
}

// errRejected means the store answered and refused the data, so sending it again can't help.
var errRejected = errors.New("metric store rejected the data")

func (c *Client) send(ctx context.Context, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/import/prometheus", bytes.NewReader(data))
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("write metrics: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		if res.StatusCode/100 == 4 {
			return fmt.Errorf("%w: status %d: %s", errRejected, res.StatusCode, body)
		}
		return fmt.Errorf("write metrics: status %d: %s", res.StatusCode, body)
	}
	return nil
}

package support

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/capture"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/netguard"
	"github.com/Pingomni/nocone/internal/snmp"
)

const (
	captureTime  = 10 * time.Minute
	captureLimit = 400_000 // values; a recording this size is about 5 MB gzipped
)

// Capture is the state of a device's recording.
type Capture struct {
	Status      string     `json:"status"`
	Error       string     `json:"error,omitempty"`
	Note        string     `json:"note,omitempty"`
	Values      int        `json:"values"`
	RequestedBy string     `json:"requested_by"`
	StartedAt   time.Time  `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at"`
}

// settle turns a recording that has been "running" for longer than one can run into a failed one:
// the server was restarted under it.
func settle(c Capture) *Capture {
	if c.Status == "running" && time.Since(c.StartedAt) > captureTime+time.Minute {
		c.Status, c.Error = "failed", "The recording was interrupted, most likely by a restart. Start it again."
	}
	return &c
}

// ErrBusy means the device is already being recorded.
var ErrBusy = errors.New("a recording is already running")

// Refusal is a reason a device can't be recorded that the person asking can act on.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Dialer opens a device for reading. Tests replace it.
type Dialer func(ctx context.Context, host string, port int, creds snmp.Credentials) (capture.Walker, func(), error)

// Captures records devices in the background and keeps the results.
type Captures struct {
	pool    *pgxpool.Pool
	devices *device.Store
	base    context.Context
	wg      sync.WaitGroup
	Dial    Dialer
}

// NewCaptures creates the recorder. Recordings stop when base ends.
func NewCaptures(base context.Context, pool *pgxpool.Pool, devices *device.Store) *Captures {
	return &Captures{pool: pool, devices: devices, base: base, Dial: func(ctx context.Context, host string, port int, creds snmp.Credentials) (capture.Walker, func(), error) {
		client, err := snmp.Dial(ctx, host, port, creds, snmp.Options{Timeout: 5 * time.Second, Retries: 1})
		if err != nil {
			return nil, nil, err
		}
		return client, func() { _ = client.Close() }, nil
	}}
}

// Wait returns when no recording is running, for a clean shutdown and for tests.
func (c *Captures) Wait() { c.wg.Wait() }

// Start begins recording a device and returns at once. The result is read with Status.
func (c *Captures) Start(ctx context.Context, tenantID, deviceID, requestedBy string) error {
	d, err := c.devices.Get(ctx, tenantID, deviceID)
	if err != nil {
		return err
	}
	if d.CollectorSite != "" {
		return Refusal("A remote collector polls this device, so the server can't reach it. Run `nocone capture` on the collector's machine instead.")
	}
	if d.SNMPVersion == "none" {
		return Refusal("This device is only pinged. There is nothing to record without SNMP.")
	}
	target, creds, err := c.devices.Credentials(ctx, tenantID, deviceID)
	if err != nil {
		return err
	}
	err = db.InTenant(ctx, c.pool, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO device_captures (device_id, tenant_id, status, requested_by) VALUES ($1, $2, 'running', $3)
			ON CONFLICT (device_id) DO UPDATE SET status = 'running', error = '', note = '', value_count = 0, data = NULL,
				requested_by = EXCLUDED.requested_by, started_at = now(), finished_at = NULL
			WHERE device_captures.status <> 'running' OR device_captures.started_at < now() - make_interval(secs => $4)`,
			deviceID, tenantID, requestedBy, (captureTime + time.Minute).Seconds())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrBusy
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.run(tenantID, deviceID, target.Host, target.Port, creds)
	}()
	return nil
}

func (c *Captures) run(tenantID, deviceID, host string, port int, creds snmp.Credentials) {
	// The tenant's address policy applies here as it does to polling.
	ctx, cancel := context.WithTimeout(netguard.ForTenant(c.base, tenantID), captureTime)
	defer cancel()
	var packed bytes.Buffer
	values, note, err := c.record(ctx, host, port, creds, &packed)
	status, errText := "done", ""
	var data []byte
	if err != nil {
		status, errText = "failed", err.Error()
	} else {
		data = packed.Bytes()
	}
	// The recording's own time may be used up, and its result still has to be stored.
	save, done := context.WithTimeout(context.WithoutCancel(c.base), 30*time.Second)
	defer done()
	err = db.InTenant(save, c.pool, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(save, `UPDATE device_captures SET status = $2, error = $3, note = $4, value_count = $5, data = $6, finished_at = now() WHERE device_id = $1`,
			deviceID, status, errText, note, values, data)
		return err
	})
	if err != nil {
		slog.Error("store device recording", "device", deviceID, "error", err)
	}
}

func (c *Captures) record(ctx context.Context, host string, port int, creds snmp.Credentials, out *bytes.Buffer) (int, string, error) {
	walker, closeFn, err := c.Dial(ctx, host, port, creds)
	if err != nil {
		return 0, "", fmt.Errorf("The device couldn't be reached: %w", err)
	}
	defer closeFn()
	zipped := gzip.NewWriter(out)
	values, failed, err := capture.RecordPartial(walker, capture.SupportRoots, zipped, captureLimit)
	if err != nil {
		return 0, "", err
	}
	if err := zipped.Close(); err != nil {
		return 0, "", err
	}
	if values == 0 {
		return 0, "", errors.New("The device didn't answer. Check that it is up and that its SNMP settings still work.")
	}
	note := ""
	if len(failed) > 0 {
		note = fmt.Sprintf("%d of %d parts could not be read and were left out: %s", len(failed), len(capture.SupportRoots), strings.Join(failed, "; "))
		if len(note) > 1000 {
			note = note[:1000] + "…"
		}
	}
	return values, note, nil
}

// Status returns a device's recording, or nil if none was ever started.
func (c *Captures) Status(ctx context.Context, tenantID, deviceID string) (*Capture, error) {
	var out *Capture
	err := db.InTenant(ctx, c.pool, tenantID, func(tx pgx.Tx) error {
		var cp Capture
		err := tx.QueryRow(ctx, `SELECT status, error, note, value_count, requested_by, started_at, finished_at FROM device_captures WHERE device_id = $1`, deviceID).
			Scan(&cp.Status, &cp.Error, &cp.Note, &cp.Values, &cp.RequestedBy, &cp.StartedAt, &cp.FinishedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = settle(cp)
		return nil
	})
	return out, err
}

// Data returns a finished recording, gzipped, or device.ErrNotFound.
func (c *Captures) Data(ctx context.Context, tenantID, deviceID string) ([]byte, error) {
	var data []byte
	err := db.InTenant(ctx, c.pool, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT data FROM device_captures WHERE device_id = $1 AND status = 'done' AND data IS NOT NULL`, deviceID).Scan(&data)
		if errors.Is(err, pgx.ErrNoRows) {
			return device.ErrNotFound
		}
		return err
	})
	return data, err
}

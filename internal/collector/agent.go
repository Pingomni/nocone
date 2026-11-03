package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/profile"
)

const (
	claimEvery    = 5 * time.Second
	workers       = 32
	flushEvery    = 2 * time.Second
	maxSpoolFiles = 20000 // about two weeks of a 100-device site's batches
	replayPerTick = 20
)

// errRefused means the server will never accept this request, so retrying can't help.
var errRefused = errors.New("server refused the data")

// Agent runs at a remote site. It keeps polling through an outage from its last known device
// list, holds the results on disk, and sends them in order once the link is back.
type Agent struct {
	server, token, spool string
	client               *http.Client
	collector            *poller.Collector

	mu      sync.Mutex
	targets map[string]*cached
	pending []poller.Result
}

type cached struct {
	target poller.Target
	due    time.Time
}

// NewAgent creates an Agent. spool is a directory for results that can't be sent yet.
func NewAgent(server, token, spool string, lib *profile.Library, client *http.Client) (*Agent, error) {
	if err := os.MkdirAll(spool, 0o700); err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	return &Agent{server: server, token: token, spool: spool, client: client,
		collector: poller.NewCollector(0, 0, lib), targets: map[string]*cached{}}, nil
}

// Run works until ctx is cancelled, saving anything unsent to disk on the way out.
func (a *Agent) Run(ctx context.Context) {
	claims := time.NewTicker(claimEvery)
	defer claims.Stop()
	flushes := time.NewTicker(flushEvery)
	defer flushes.Stop()
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		a.spoolPending()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-claims.C:
			for _, target := range a.nextTargets(ctx) {
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() { <-slots }()
					pollCtx, cancel := context.WithTimeout(ctx, target.Deadline())
					defer cancel()
					a.add(a.collector.Collect(pollCtx, target))
				}()
			}
		case <-flushes.C:
			a.Flush(ctx)
		}
	}
}

// nextTargets asks the server for work. If the server can't be reached, it falls back to the
// last known list on the same schedule, so an outage doesn't stop monitoring.
func (a *Agent) nextTargets(ctx context.Context) []poller.Target {
	claimed, err := a.Claim(ctx)
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		for _, t := range claimed {
			a.targets[t.ID] = &cached{target: t, due: now.Add(time.Duration(t.Interval) * time.Second)}
		}
		return claimed
	}
	slog.Warn("can't reach the server, using the last known device list", "error", err)
	var due []poller.Target
	for _, c := range a.targets {
		if !now.Before(c.due) {
			c.due = now.Add(time.Duration(c.target.Interval) * time.Second)
			due = append(due, c.target)
		}
	}
	return due
}

func (a *Agent) add(r poller.Result) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = append(a.pending, r)
}

func (a *Agent) request(ctx context.Context, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.server+"/api/v1/collector/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusRequestEntityTooLarge {
		return fmt.Errorf("%w: status %d", errRefused, res.StatusCode)
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("server answered with status %d", res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
	}
	return nil
}

// Claim asks the server for due devices.
func (a *Agent) Claim(ctx context.Context) ([]poller.Target, error) {
	var out struct {
		Targets []poller.Target `json:"targets"`
	}
	if err := a.request(ctx, "claim", map[string]int{"limit": 500}, &out); err != nil {
		return nil, err
	}
	return out.Targets, nil
}

// Flush sends buffered results oldest first, so that newer state never lands before older.
func (a *Agent) Flush(ctx context.Context) {
	if !a.replay(ctx) {
		a.spoolPending()
		return
	}
	a.mu.Lock()
	batch := a.pending
	a.pending = nil
	a.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	err := a.request(ctx, "results", map[string]any{"results": batch}, nil)
	if errors.Is(err, errRefused) {
		slog.Error("server refused results, discarding them", "count", len(batch), "error", err)
	} else if err != nil {
		slog.Warn("can't send results, keeping them on disk", "count", len(batch), "error", err)
		a.write(batch)
	}
}

// replay sends spooled files. It reports whether the spool is now empty.
func (a *Agent) replay(ctx context.Context) bool {
	files := a.spoolFiles()
	for i, file := range files {
		if i >= replayPerTick {
			return false
		}
		data, err := os.ReadFile(file)
		if err != nil {
			slog.Error("read spool", "file", file, "error", err)
			continue
		}
		var batch []poller.Result
		if err := json.Unmarshal(data, &batch); err != nil {
			slog.Error("discard unreadable spool file", "file", file, "error", err)
			os.Remove(file)
			continue
		}
		err = a.request(ctx, "results", map[string]any{"results": batch}, nil)
		if err != nil && !errors.Is(err, errRefused) {
			return false
		}
		if err != nil {
			slog.Error("server refused spooled results, discarding them", "file", file, "error", err)
		}
		os.Remove(file)
	}
	return true
}

func (a *Agent) spoolPending() {
	a.mu.Lock()
	batch := a.pending
	a.pending = nil
	a.mu.Unlock()
	if len(batch) > 0 {
		a.write(batch)
	}
}

func (a *Agent) spoolFiles() []string {
	files, err := filepath.Glob(filepath.Join(a.spool, "*.json"))
	if err != nil {
		return nil
	}
	sort.Strings(files)
	return files
}

// write saves a batch through a temporary file, so that a crash can't leave half a file to replay.
func (a *Agent) write(batch []poller.Result) {
	data, err := json.Marshal(batch)
	if err != nil {
		slog.Error("encode results", "error", err)
		return
	}
	name := filepath.Join(a.spool, fmt.Sprintf("%020d.json", time.Now().UnixNano()))
	if err := os.WriteFile(name+".tmp", data, 0o600); err != nil {
		slog.Error("write spool", "error", err)
		return
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		slog.Error("finish spool file", "error", err)
		return
	}
	// A very long outage drops the oldest rather than filling the disk.
	files := a.spoolFiles()
	for i := 0; i < len(files)-maxSpoolFiles; i++ {
		slog.Warn("spool full, dropping oldest results", "file", files[i])
		os.Remove(files[i])
	}
}

// Spooled reports how many batches are waiting on disk.
func (a *Agent) Spooled() int { return len(a.spoolFiles()) }

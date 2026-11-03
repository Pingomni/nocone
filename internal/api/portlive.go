package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/poller"
)

const (
	// liveMinInterval is the fastest a device is asked about one port. Everyone watching shares the
	// answer, so however many people watch, or however fast they ask, the device sees no more than this.
	liveMinInterval = 900 * time.Millisecond
	// liveMaxConcurrent limits reads across the installation, so that live views can't crowd out polling.
	liveMaxConcurrent = 16
	liveKeep          = 2 * time.Minute
)

// PortReader takes one reading of a port from its device.
type PortReader interface {
	ReadPort(ctx context.Context, deviceID string, ifIndex int) (poller.PortCounters, error)
}

// UsePortReader attaches what reads a port live. Without it, live views are off.
func (s *Server) UsePortReader(reader PortReader) { s.portReader = reader }

type liveReading struct {
	mu      sync.Mutex
	at      time.Time
	counter poller.PortCounters
	err     error
}

// liveCache holds the latest reading of each watched port.
type liveCache struct {
	mu      sync.Mutex
	entries map[string]*liveReading
	slots   chan struct{}
}

func newLiveCache() *liveCache {
	return &liveCache{entries: map[string]*liveReading{}, slots: make(chan struct{}, liveMaxConcurrent)}
}

func (c *liveCache) entry(key string, now time.Time) *liveReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if e.mu.TryLock() {
			old := now.Sub(e.at) > liveKeep
			e.mu.Unlock()
			if old && k != key {
				delete(c.entries, k)
			}
		}
	}
	e := c.entries[key]
	if e == nil {
		e = &liveReading{}
		c.entries[key] = e
	}
	return e
}

// LiveAnswer is what a live view receives. Rates are worked out by the viewer, from two of these.
type LiveAnswer struct {
	At time.Time `json:"at"`
	poller.PortCounters
}

func (s *Server) handlePortLive(w http.ResponseWriter, r *http.Request) {
	if s.portReader == nil {
		writeError(w, http.StatusNotFound, "Live view isn't available on this server.")
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	d, err := s.devices.Get(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "get device", err)
		return
	}
	if d.CollectorSite != "" {
		writeError(w, http.StatusConflict, "This device is polled from a remote site, which this server can't reach directly, so there's no live view.")
		return
	}
	// The port must be on this device, and the device's own list decides that.
	portID := chi.URLParam(r, "portID")
	ports, err := s.devices.Ports(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "list ports", err)
		return
	}
	ifIndex := -1
	for _, p := range ports {
		if p.ID == portID {
			ifIndex = p.IfIndex
			break
		}
	}
	if ifIndex < 0 {
		writeError(w, http.StatusNotFound, "Port not found.")
		return
	}

	reading := s.live.entry(portID, time.Now())
	reading.mu.Lock()
	defer reading.mu.Unlock()
	if time.Since(reading.at) >= liveMinInterval {
		select {
		case s.live.slots <- struct{}{}:
		default:
			writeError(w, http.StatusServiceUnavailable, "Too many live views are running. Try again shortly.")
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Second)
		reading.counter, reading.err = s.portReader.ReadPort(ctx, id, ifIndex)
		cancel()
		<-s.live.slots
		reading.at = time.Now()
	}
	if reading.err != nil {
		slog.Debug("read port live", "device", id, "error", reading.err)
		writeError(w, http.StatusBadGateway, "The device didn't answer.")
		return
	}
	writeJSON(w, http.StatusOK, LiveAnswer{At: reading.at, PortCounters: reading.counter})
}

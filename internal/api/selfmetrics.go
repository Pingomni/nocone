package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/db"
)

// ExposeMetrics turns on the Prometheus endpoint, protected by a bearer token.
func (s *Server) ExposeMetrics(token string, pool *pgxpool.Pool) {
	s.metricsToken = token
	s.pool = pool
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (s *Server) countRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.requests.Add(1)
		if rec.status >= 500 {
			s.serverErrors.Add(1)
		}
	})
}

// handleReady answers load balancers: this instance can serve only if its database answers.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "Database unavailable.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.metricsToken == "" {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(given), []byte(s.metricsToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "A valid token is required.")
		return
	}
	var b strings.Builder
	metric := func(name, kind, help string, value float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, kind, name, value)
	}
	metric("nocone_http_requests_total", "counter", "HTTP requests served.", float64(s.requests.Load()))
	metric("nocone_http_server_errors_total", "counter", "HTTP responses with a 5xx status.", float64(s.serverErrors.Load()))
	metric("nocone_goroutines", "gauge", "Goroutines running.", float64(runtime.NumGoroutine()))
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	metric("nocone_memory_alloc_bytes", "gauge", "Heap memory in use.", float64(mem.Alloc))

	if s.pool != nil {
		stats := s.pool.Stat()
		metric("nocone_db_connections_in_use", "gauge", "Database connections in use.", float64(stats.AcquiredConns()))
		var devices, down, late, firing, queued, failed float64
		err := db.AsSystem(r.Context(), s.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), `
				SELECT (SELECT count(*) FROM devices),
				       (SELECT count(*) FROM devices WHERE status IN ('down', 'snmp_down')),
				       (SELECT count(*) FROM devices WHERE next_poll_at < now() - interval '30 seconds'),
				       (SELECT count(*) FROM alerts WHERE state = 'firing'),
				       (SELECT count(*) FROM notifications WHERE sent_at IS NULL AND failed_at IS NULL),
				       (SELECT count(*) FROM notifications WHERE failed_at IS NOT NULL)`).
				Scan(&devices, &down, &late, &firing, &queued, &failed)
		})
		if err != nil {
			slog.Error("read self metrics", "error", err)
			writeError(w, http.StatusInternalServerError, "Metrics are unavailable.")
			return
		}
		metric("nocone_devices", "gauge", "Monitored devices.", devices)
		metric("nocone_devices_down", "gauge", "Devices not answering.", down)
		metric("nocone_polls_late", "gauge", "Devices more than 30 seconds overdue for a poll.", late)
		metric("nocone_alerts_firing", "gauge", "Alerts firing.", firing)
		metric("nocone_notifications_queued", "gauge", "Notifications waiting to send.", queued)
		metric("nocone_notifications_failed", "gauge", "Notifications that ran out of retries.", failed)
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	_, _ = w.Write([]byte(b.String()))
}

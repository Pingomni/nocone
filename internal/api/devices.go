package api

import (
	"context"
	"errors"
	"fmt"
	"github.com/Pingomni/nocone/internal/netguard"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/checks"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/device"
	"github.com/Pingomni/nocone/internal/discovery"
	"github.com/Pingomni/nocone/internal/flow"
	"github.com/Pingomni/nocone/internal/ingest"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/poller"
	"github.com/Pingomni/nocone/internal/snmp"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var ranges = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "2d": 2 * 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "90d": 90 * 24 * time.Hour, "1y": 365 * 24 * time.Hour, "3y": 3 * 365 * 24 * time.Hour,
}

func (s *Server) deviceRoutes(r chi.Router) {
	r.Get("/overview", s.handleOverview)
	r.Get("/overview/traffic", s.handleOverviewTraffic)
	r.Get("/overview/role-traffic", s.handleRoleTraffic)
	r.Get("/overview/alert-history", s.handleAlertBuckets)
	r.Get("/overview/alerts-raised", s.handleAlertsRaised)
	r.Get("/devices", s.handleListDevices)
	r.Get("/ports", s.handleAllPorts)
	r.Get("/events", s.handleAllEvents)
	r.Get("/search", s.handleSearch)
	r.Get("/locate", s.handleLocate)
	r.Get("/collector-sites", s.handleCollectorSites)
	r.Get("/flows", s.handleFleetFlows)
	r.Get("/connections", s.handleConnections)
	r.Get("/history/start", s.handleHistoryStart)
	r.Get("/maintenance-windows", s.handleListWindows)
	r.With(requirePermission(auth.PermMaintenance), requireUnscoped).Post("/maintenance-windows", s.handleCreateWindow)
	r.With(requirePermission(auth.PermMaintenance), requireUnscoped, validParam("windowID")).Delete("/maintenance-windows/{windowID}", s.handleDeleteWindow)
	r.Get("/reports/summary", s.handleReport("summary"))
	r.Get("/reports/availability", s.handleReport("availability"))
	r.Get("/reports/downtime", s.handleDowntimeCalendar)
	r.Get("/reports/monthly", s.handleMonthlyReport)
	r.Get("/reports/capacity", s.handleReport("capacity"))
	r.Get("/reports/billing", s.handleReport("billing"))
	s.customReportRoutes(r)
	r.Get("/logs", s.handleLogs)
	r.Get("/logs/events", s.handleEventLog)
	r.Get("/logs/syslog", s.handleSyslogLog)
	r.Get("/logs/alerts", s.handleAlertLog)
	r.Get("/traps", s.handleTraps)
	r.Get("/checks", s.handleListChecks)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped).Post("/checks", s.handleCreateCheck)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped, validParam("checkID")).Delete("/checks/{checkID}", s.handleDeleteCheck)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped).Post("/checks/test", s.handleTestCheck)
	r.With(validParam("checkID")).Get("/checks/{checkID}", s.handleCheckHistory)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped, validParam("checkID")).Put("/checks/{checkID}", s.handleSaveCheck)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped, validParam("checkID")).Put("/checks/{checkID}/enabled", s.handleEnableCheck)
	r.With(requirePermission(auth.PermChecksManage), requireUnscoped, validParam("checkID")).Post("/checks/{checkID}/run", s.handleRunCheck)
	r.Get("/entities", s.handleAllEntities)
	r.Get("/account/dashboard", s.handleGetDashboard)
	r.Put("/account/dashboard", s.handleSaveDashboard)
	r.Get("/topology", s.handleTopology)
	r.Get("/profiles", s.handleProfiles)
	r.Get("/discovery", s.handleDiscoveryJobs)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/discovery", s.handleDiscoveryStart)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/discovery/neighbours", s.handleDiscoveryNeighbours)
	r.Get("/discovery/schedules", s.handleDiscoverySchedules)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/discovery/schedules", s.handleAddDiscoverySchedule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("scheduleID")).Put("/discovery/schedules/{scheduleID}", s.handleUpdateDiscoverySchedule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("scheduleID")).Delete("/discovery/schedules/{scheduleID}", s.handleDeleteDiscoverySchedule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("scheduleID")).Post("/discovery/schedules/{scheduleID}/run", s.handleRunDiscoverySchedule)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/devices", s.handleAddDevice)
	r.Route("/devices/{id}", func(r chi.Router) {
		r.Use(validDeviceID)
		r.Get("/flows", s.handleDeviceFlows)
		r.Get("/", s.handleGetDevice)
		r.Get("/ports", s.handleDevicePorts)
		r.Get("/events", s.handleDeviceEvents)
		r.Get("/entities", s.handleDeviceEntities)
		r.Get("/metrics", s.handleDeviceMetrics)
		r.Get("/ports/graphs", s.handlePortGraphs)
		r.Get("/ports/deleted", s.handleDeletedPorts)
		r.With(requirePermission(auth.PermDevicesManage), validParam("portID")).Delete("/ports/deleted/{portID}", s.handleForgetPort)
		r.With(validParam("portID")).Get("/ports/{portID}/live", s.handlePortLive)
		r.With(requirePermission(auth.PermDevicesManage), validParam("portID")).Put("/ports/{portID}/ignored", s.handlePortIgnored)
		r.With(requirePermission(auth.PermDevicesManage)).Put("/collection", s.handleDeviceCollection)
		r.Get("/collection", s.handleDeviceTables)
		r.With(requirePermission(auth.PermDevicesManage), validParam("entityID")).Put("/entities/{entityID}/limits", s.handleEntityLimits)
		r.Get("/telemetry", s.handleDeviceTelemetry)
		r.Get("/notes", s.handleDeviceNotes)
		r.With(requirePermission(auth.PermDevicesManage)).Put("/notes", s.handleSaveDeviceNotes)
		r.With(requirePermission(auth.PermDevicesManage)).Put("/fields", s.handleSetDeviceFields)
		r.With(requirePermission(auth.PermDevicesManage)).Patch("/", s.handleUpdateDevice)
		r.With(requirePermission(auth.PermDevicesPoll)).Post("/poll", s.handlePollNow)
		r.With(requirePermission(auth.PermAgentReport)).Post("/agent", s.handleAgentReport)
		r.With(requirePermission(auth.PermMaintenance)).Post("/maintenance", s.handleMaintenance)
		r.With(requirePermission(auth.PermDevicesManage)).Delete("/", s.handleDeleteDevice)
	})
}

// requireUnscoped blocks adding devices for users limited to device groups, because a new device
// belongs to no group yet and they couldn't see it.
func requireUnscoped(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if userFrom(r.Context()).Scoped {
			writeError(w, http.StatusForbidden, "Your access is limited to certain device groups, so an administrator needs to add this.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validDeviceID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !uuidPattern.MatchString(chi.URLParam(r, "id")) {
			writeError(w, http.StatusNotFound, "Device not found.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Device not found.")
		return
	}
	if !errors.Is(err, context.Canceled) { // the browser moved on, which isn't a fault
		slog.Error(what, "error", err)
	}
	writeError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	overview, err := s.devices.GetOverview(r.Context(), user.TenantID)
	if err != nil {
		s.fail(w, "overview", err)
		return
	}
	// The disk belongs to the whole installation, so only those who look after it are told.
	if user.PlatformAdmin {
		writeJSON(w, http.StatusOK, struct {
			device.Overview
			DiskLow *diskWarning `json:"disk_low"`
		}{overview, s.lowDisk(r.Context())})
		return
	}
	writeJSON(w, http.StatusOK, overview)
}

// diskWarning says the metric store is close to the point where it stops recording graphs.
type diskWarning struct {
	FreeBytes  int64 `json:"free_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
}

const (
	diskWarnMargin = 4 << 30
	diskCheckEvery = time.Minute
)

// lowDisk reads the store's free space at most once a minute, however many pages are open.
func (s *Server) lowDisk(ctx context.Context) *diskWarning {
	if s.metrics == nil {
		return nil
	}
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if time.Since(s.diskCheckedAt) < diskCheckEvery {
		return s.diskWarning
	}
	s.diskCheckedAt = time.Now()
	limited, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	free, limit, err := s.metrics.FreeDisk(limited)
	if err != nil {
		slog.Warn("read metric store disk space", "error", err)
		return s.diskWarning
	}
	s.diskWarning = nil
	if free < limit+diskWarnMargin {
		s.diskWarning = &diskWarning{FreeBytes: free, LimitBytes: limit}
		slog.Warn("metric store disk is nearly full", "free_bytes", free, "stops_recording_at", limit)
	}
	return s.diskWarning
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.devices.List(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list devices", err)
		return
	}
	writeJSON(w, http.StatusOK, paginate(w, r, devices))
}

func notAnsweringMessage(host string, port int, version string) string {
	if version == snmp.VersionNone {
		return fmt.Sprintf("%s didn't answer ping. Check the address and firewall.", host)
	}
	return fmt.Sprintf("%s:%d didn't answer SNMP. Check the address, credentials and firewall.", host, port)
}

// whyNotAnswering says what a failed SNMP test points to, as no answer looks the same for a wrong
// community, SNMP switched off and an address the device doesn't allow.
func whyNotAnswering(r *http.Request, host string, port int, version string, err error) string {
	message := notAnsweringMessage(host, port, version)
	if version == snmp.VersionNone {
		return message
	}
	if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(err.Error(), "connection refused") {
		return fmt.Sprintf("%s refuses SNMP on port %d, so SNMP is switched off there or uses another port. Sending traps is a separate setting on most devices.", host, port)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	if up, _ := poller.Probe(ctx, host); up {
		return fmt.Sprintf("%s answers ping, but not SNMP v%s on port %d. Check that SNMP is switched on there (sending traps is a separate setting), that it allows this server's address, and that the credentials and version match exactly.", host, version, port)
	}
	return message
}

func (s *Server) handleAddDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		device.NewDevice
		// Force saves a device that didn't answer the test, such as one not deployed yet.
		Force bool `json:"force"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := req.Normalize(); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if !s.knownSite(w, r, req.CollectorSite) {
		return
	}
	if !allowedTarget(w, r, req.Host, req.CollectorSite) {
		return
	}
	// The server may have no route to a device at a remote site, so its collector proves it instead.
	if !req.Force && req.CollectorSite == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, err := poller.Test(ctx, req.Host, req.Port, req.SNMP); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":       whyNotAnswering(r, req.Host, req.Port, req.SNMP.Version, err),
				"can_force":   true,
				"test_detail": err.Error(),
			})
			return
		}
	}
	user := userFrom(r.Context())
	created, err := s.devices.Add(r.Context(), user, clientOf(r).IP, req.NewDevice)
	if errors.Is(err, device.ErrDuplicate) {
		writeError(w, http.StatusConflict, "This address and port are already being monitored.")
		return
	}
	if err != nil {
		s.fail(w, "add device", err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		device.DeviceUpdate
		Force bool `json:"force"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := req.Normalize(); err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	existing, creds, err := s.devices.Credentials(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "read device", err)
		return
	}
	if req.SNMP != nil {
		creds = *req.SNMP
	}
	changed := req.SNMP != nil || req.Host != existing.Host || req.Port != existing.Port
	site := existing.CollectorSite
	if req.CollectorSite != nil {
		site = strings.TrimSpace(*req.CollectorSite)
		if site != existing.CollectorSite && !s.knownSite(w, r, site) {
			return
		}
	}
	if req.Host != existing.Host && !allowedTarget(w, r, req.Host, site) {
		return
	}
	if changed && !req.Force && site == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, err := poller.Test(ctx, req.Host, req.Port, creds); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":     whyNotAnswering(r, req.Host, req.Port, creds.Version, err),
				"can_force": true,
			})
			return
		}
	}
	if req.ParentID != nil && *req.ParentID != "" && !uuidPattern.MatchString(*req.ParentID) {
		writeError(w, http.StatusBadRequest, "Unknown parent device.")
		return
	}
	updated, err := s.devices.Update(r.Context(), user, clientOf(r).IP, id, req.DeviceUpdate)
	if errors.Is(err, device.ErrParentLoop) {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if errors.Is(err, device.ErrDuplicate) {
		writeError(w, http.StatusConflict, "This address and port are already being monitored.")
		return
	}
	if err != nil {
		s.fail(w, "update device", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	d, err := s.devices.Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		s.fail(w, "get device", err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.devices.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id")); err != nil {
		s.fail(w, "delete device", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePollNow(w http.ResponseWriter, r *http.Request) {
	if err := s.devices.PollNow(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id")); err != nil {
		s.fail(w, "poll now", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleDevicePorts(w http.ResponseWriter, r *http.Request) {
	ports, err := s.devices.Ports(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		s.fail(w, "list ports", err)
		return
	}
	writeJSON(w, http.StatusOK, ports)
}

func (s *Server) handleDeviceEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.devices.Events(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"), 20)
	if err != nil {
		s.fail(w, "list events", err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

const (
	maxGraphPoints = 1500
	maxGraphSpan   = 20 * 365 * 24 * time.Hour
)

// window returns the query span, the step between points, and a rate window wide enough to
// always include two samples of a device polled once a minute.
func window(r *http.Request) (start, end time.Time, step, rate time.Duration, ok bool) {
	q := r.URL.Query()
	points := 240
	if v, err := strconv.Atoi(q.Get("points")); err == nil && v >= 30 {
		points = min(v, maxGraphPoints)
	}
	end = time.Now()
	if q.Get("from") != "" || q.Get("to") != "" {
		from, errFrom := strconv.ParseInt(q.Get("from"), 10, 64)
		to, errTo := strconv.ParseInt(q.Get("to"), 10, 64)
		if errFrom != nil || errTo != nil || from <= 0 || from >= to {
			return start, end, 0, 0, false
		}
		start = time.Unix(from, 0)
		if chosen := time.Unix(to, 0); chosen.Before(end) {
			end = chosen
		}
		if !start.Before(end) || end.Sub(start) > maxGraphSpan {
			return start, end, 0, 0, false
		}
	} else {
		name := q.Get("range")
		if name == "" {
			name = "24h"
		}
		span, known := ranges[name]
		if !known {
			return start, end, 0, 0, false
		}
		start = end.Add(-span)
	}
	step = max(end.Sub(start)/time.Duration(points), 15*time.Second)
	return start, end, step, max(step, 3*time.Minute), true
}

// handleHistoryStart says when monitoring began, which is as far back as there's anything to show.
func (s *Server) handleHistoryStart(w http.ResponseWriter, r *http.Request) {
	var started *time.Time
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT min(created_at) FROM devices`).Scan(&started)
	})
	if err != nil {
		s.fail(w, "read when history starts", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"start": started})
}

// The labels below hold only IDs that have been validated or come from the session, so
// no user text ever reaches a metric query.
func trafficQueries(selector string, rate time.Duration) []metrics.NamedQuery {
	seconds := int(rate.Seconds())
	return []metrics.NamedQuery{
		{Name: "Inbound", Query: fmt.Sprintf(`sum(rate(nocone_port_in_octets_total{%s}[%ds])) * 8`, selector, seconds)},
		{Name: "Outbound", Query: fmt.Sprintf(`sum(rate(nocone_port_out_octets_total{%s}[%ds])) * 8`, selector, seconds)},
	}
}

func (s *Server) writeRange(w http.ResponseWriter, r *http.Request, queries []metrics.NamedQuery, start, end time.Time, step time.Duration) {
	result, err := s.metrics.QueryRange(r.Context(), queries, start, end, step)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("query metrics", "error", err)
		}
		writeError(w, http.StatusBadGateway, "Metrics are unavailable right now.")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// AlertBucket counts the alerts that started firing in one period.
type AlertBucket struct {
	At       time.Time `json:"at"`
	Warning  int       `json:"warning"`
	Serious  int       `json:"serious"`
	Critical int       `json:"critical"`
}

// alertBuckets is 12 periods of 2 hours. Periods with no alerts are included, so a quiet time shows as one.
func alertBuckets(now time.Time) []AlertBucket {
	const period = 2 * time.Hour
	last := now.Truncate(period)
	out := make([]AlertBucket, 12)
	for i := range out {
		out[i].At = last.Add(time.Duration(i-11) * period)
	}
	return out
}

// handleAlertsRaised counts the alerts that started firing in each part of any period, for its graph.
func (s *Server) handleAlertsRaised(w http.ResponseWriter, r *http.Request) {
	start, end, step, _, ok := window(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	// Alerts are rare, so anything finer than this would only be single spikes.
	step = max(step, 10*time.Minute)
	seconds := int64(step.Seconds())
	first := start.Unix() - start.Unix()%seconds
	points := int((end.Unix()-first)/seconds) + 1
	times := make([]int64, points)
	for i := range times {
		times[i] = first + int64(i)*seconds
	}
	names := []string{"Warning", "Serious", "Critical"}
	counts := map[string][]float64{"warning": make([]float64, points), "serious": make([]float64, points), "critical": make([]float64, points)}
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT severity, fired_at FROM alerts WHERE fired_at >= $1 AND fired_at <= $2`, time.Unix(first, 0), end)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var severity string
			var at time.Time
			if err := rows.Scan(&severity, &at); err != nil {
				return err
			}
			if list, known := counts[severity]; known {
				if i := (at.Unix() - first) / seconds; i >= 0 && int(i) < points {
					list[i]++
				}
			}
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, "read alerts raised", err)
		return
	}
	result := metrics.RangeResult{Times: times}
	for _, name := range names {
		list := counts[strings.ToLower(name)]
		values := make([]*float64, points)
		for i := range list {
			values[i] = &list[i]
		}
		result.Series = append(result.Series, metrics.Series{Name: name, Values: values})
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleAlertBuckets(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	buckets := alertBuckets(time.Now())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT severity, fired_at FROM alerts WHERE fired_at >= $1`, buckets[0].At)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var severity string
			var at time.Time
			if err := rows.Scan(&severity, &at); err != nil {
				return err
			}
			index := int(at.Sub(buckets[0].At) / (2 * time.Hour))
			if index < 0 || index >= len(buckets) {
				continue
			}
			switch severity {
			case "critical":
				buckets[index].Critical++
			case "serious":
				buckets[index].Serious++
			default:
				buckets[index].Warning++
			}
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, "read alert history", err)
		return
	}
	writeJSON(w, http.StatusOK, buckets)
}

// handleRoleTraffic graphs the ports described UPLINK: or EX:, added together.
func (s *Server) handleRoleTraffic(w http.ResponseWriter, r *http.Request) {
	start, end, step, rate, ok := window(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	role := r.URL.Query().Get("role")
	if _, known := device.PortRoles[role]; !known {
		writeError(w, http.StatusBadRequest, "Unknown kind of port.")
		return
	}
	user := userFrom(r.Context())
	ids, _, err := s.devices.RolePorts(r.Context(), user.TenantID, role)
	if err != nil {
		s.fail(w, "list role ports", err)
		return
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, metrics.RangeResult{Times: []int64{}, Series: []metrics.Series{}})
		return
	}
	// IDs come from the database, are UUIDs, and were read under this user's limits.
	selector := fmt.Sprintf(`tenant="%s",port=~"%s"`, user.TenantID, strings.Join(ids, "|"))
	seconds := int(rate.Seconds())
	s.writeRange(w, r, []metrics.NamedQuery{
		{Name: "Inbound", Query: fmt.Sprintf(`sum(rate(nocone_port_in_octets_total{%s}[%ds])) * 8`, selector, seconds)},
		{Name: "Outbound", Query: fmt.Sprintf(`sum(rate(nocone_port_out_octets_total{%s}[%ds])) * 8`, selector, seconds)},
	}, start, end, step)
}

func (s *Server) handleOverviewTraffic(w http.ResponseWriter, r *http.Request) {
	start, end, step, rate, ok := window(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	user := userFrom(r.Context())
	selector := fmt.Sprintf(`tenant="%s"`, user.TenantID)
	if user.Scoped {
		// Metrics live outside PostgreSQL, so a scoped user's limit must be added to the query.
		ids, err := s.devices.VisibleDeviceIDs(r.Context(), user.TenantID)
		if err != nil {
			s.fail(w, "list visible devices", err)
			return
		}
		if len(ids) == 0 {
			writeJSON(w, http.StatusOK, metrics.RangeResult{Times: []int64{}, Series: []metrics.Series{}})
			return
		}
		selector += fmt.Sprintf(`,device=~"%s"`, strings.Join(ids, "|"))
	}
	s.writeRange(w, r, trafficQueries(selector, rate), start, end, step)
}

func (s *Server) handleDeviceMetrics(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	start, end, step, rate, ok := window(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	selector := fmt.Sprintf(`tenant="%s",device="%s"`, user.TenantID, id)
	switch r.URL.Query().Get("kind") {
	case "", "traffic":
		if port := r.URL.Query().Get("port"); port != "" {
			if !uuidPattern.MatchString(port) {
				writeError(w, http.StatusBadRequest, "Unknown port.")
				return
			}
			selector += fmt.Sprintf(`,port="%s"`, port)
		}
		queries := trafficQueries(selector, rate)
		if r.URL.Query().Get("compare") == "1" {
			offset := int(end.Sub(start).Seconds())
			for _, q := range trafficQueries(selector, rate) {
				queries = append(queries, metrics.NamedQuery{Name: q.Name + ", previous period", Query: strings.Replace(q.Query, "s])", fmt.Sprintf("s] offset %ds)", offset), 1)})
			}
		}
		s.writeRange(w, r, queries, start, end, step)
	case "cpu":
		query := fmt.Sprintf(`avg_over_time(nocone_device_cpu_percent{%s}[%ds])`, selector, int(rate.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "CPU", Query: query}}, start, end, step)
	case "latency":
		query := fmt.Sprintf(`avg_over_time(nocone_device_latency_ms{%s}[%ds])`, selector, int(rate.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Latency", Query: query}}, start, end, step)
	case "ping":
		seconds := int(rate.Seconds())
		s.writeRange(w, r, []metrics.NamedQuery{
			{Name: "Best", Query: fmt.Sprintf(`min_over_time(nocone_device_ping_min_ms{%s}[%ds])`, selector, seconds)},
			{Name: "Average", Query: fmt.Sprintf(`avg_over_time(nocone_device_latency_ms{%s}[%ds])`, selector, seconds)},
			{Name: "Worst", Query: fmt.Sprintf(`max_over_time(nocone_device_ping_max_ms{%s}[%ds])`, selector, seconds)},
		}, start, end, step)
	case "ping_loss":
		query := fmt.Sprintf(`avg_over_time(nocone_device_ping_loss_percent{%s}[%ds])`, selector, int(rate.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Packet loss", Query: query}}, start, end, step)
	case "ping_jitter":
		query := fmt.Sprintf(`avg_over_time(nocone_device_ping_jitter_ms{%s}[%ds])`, selector, int(rate.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Jitter", Query: query}}, start, end, step)
	case "entity":
		entity := r.URL.Query().Get("entity")
		if !uuidPattern.MatchString(entity) {
			writeError(w, http.StatusBadRequest, "Unknown item.")
			return
		}
		ok, err := s.devices.EntityBelongs(r.Context(), user.TenantID, id, entity)
		if err != nil {
			s.fail(w, "check entity", err)
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, "Not found.")
			return
		}
		// Entities can be collected every 5 minutes, so the window must span at least that.
		window := max(rate, 11*time.Minute)
		query := fmt.Sprintf(`avg_over_time(nocone_entity_value{%s,entity="%s"}[%ds])`, selector, entity, int(window.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Value", Query: query}}, start, end, step)
	case "unicast", "nonunicast", "discards", "ipv6", "pktsize", "percent", "ethernet", "fdb":
		port := r.URL.Query().Get("port")
		if !uuidPattern.MatchString(port) {
			writeError(w, http.StatusBadRequest, "Unknown port.")
			return
		}
		s.writePortMetric(w, r, r.URL.Query().Get("kind"), id, port, fmt.Sprintf(`%s,port="%s"`, selector, port), start, end, step, rate)
	case "packets", "errors":
		port := r.URL.Query().Get("port")
		if !uuidPattern.MatchString(port) {
			writeError(w, http.StatusBadRequest, "Unknown port.")
			return
		}
		metric := r.URL.Query().Get("kind") // one of the two above, so safe to place in a query
		portSelector := fmt.Sprintf(`%s,port="%s"`, selector, port)
		seconds := int(rate.Seconds())
		s.writeRange(w, r, []metrics.NamedQuery{
			{Name: "In", Query: fmt.Sprintf(`sum(rate(nocone_port_in_%s_total{%s}[%ds]))`, metric, portSelector, seconds)},
			{Name: "Out", Query: fmt.Sprintf(`sum(rate(nocone_port_out_%s_total{%s}[%ds]))`, metric, portSelector, seconds)},
		}, start, end, step)
	case "availability":
		// The share of polls answered, so one missed poll shows as a dip rather than a gap.
		query := fmt.Sprintf(`avg_over_time(nocone_device_up{%s}[%ds]) * 100`, selector, int(max(rate, 11*time.Minute).Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Availability", Query: query}}, start, end, step)
	case "uptime":
		query := fmt.Sprintf(`last_over_time(nocone_device_uptime_seconds{%s}[%ds]) / 86400`, selector, int(max(rate, 11*time.Minute).Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Uptime", Query: query}}, start, end, step)
	case "poll":
		query := fmt.Sprintf(`avg_over_time(nocone_device_poll_seconds{%s}[%ds])`, selector, int(rate.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Poll time", Query: query}}, start, end, step)
	case "entities":
		ids := strings.Split(r.URL.Query().Get("ids"), ",")
		if len(ids) == 0 || len(ids) > maxGraphEntities {
			writeError(w, http.StatusBadRequest, "Choose between 1 and 12 items.")
			return
		}
		names, err := s.entityNames(r.Context(), user.TenantID, id)
		if err != nil {
			s.fail(w, "list entities", err)
			return
		}
		window := max(rate, 11*time.Minute)
		queries := make([]metrics.NamedQuery, 0, len(ids))
		for _, entity := range ids {
			// Checking against this device's own list also keeps anything else out of the query.
			name, ok := names[entity]
			if !ok {
				writeError(w, http.StatusNotFound, "Not found.")
				return
			}
			queries = append(queries, metrics.NamedQuery{Name: name, Query: fmt.Sprintf(`avg_over_time(nocone_entity_value{%s,entity="%s"}[%ds])`, selector, entity, int(window.Seconds()))})
		}
		s.writeRange(w, r, queries, start, end, step)
	case "gnmi":
		path := r.URL.Query().Get("path")
		if path == "" || len(path) > maxTelemetryPath {
			writeError(w, http.StatusBadRequest, "Unknown path.")
			return
		}
		// Streams can pause between changes, so the window must span more than one graph step.
		window := max(rate, 5*time.Minute)
		query := fmt.Sprintf(`avg_over_time(nocone_gnmi_value{%s,path=%s}[%ds])`, selector, strconv.Quote(path), int(window.Seconds()))
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "Value", Query: query}}, start, end, step)
	default:
		writeError(w, http.StatusBadRequest, "Unknown metric.")
	}
}

const maxGraphEntities = 12

func (s *Server) entityNames(ctx context.Context, tenantID, deviceID string) (map[string]string, error) {
	entities, err := s.devices.Entities(ctx, tenantID, deviceID)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(entities))
	for _, e := range entities {
		names[e.ID] = e.Name
	}
	return names, nil
}

// PortGraphs is every port's traffic in one answer, so that a page of small graphs is one request
// and not one for each port.
type PortGraphs struct {
	Times []int64                    `json:"times"`
	Ports map[string]PortGraphSeries `json:"ports"`
}

// PortGraphSeries is one port's traffic in bits per second.
type PortGraphSeries struct {
	In  []*float64 `json:"in"`
	Out []*float64 `json:"out"`
}

// portGraphPoints is plenty for a graph a hundred or so pixels wide.
const portGraphPoints = 72

// portGraphMetric names what to read for a graph of every port. Traffic is in bits per second.
func portGraphMetric(name string) (in, out, scale string, known bool) {
	switch name {
	case "", "traffic":
		return "nocone_port_in_octets_total", "nocone_port_out_octets_total", " * 8", true
	case "unicast":
		return "nocone_port_in_ucast_total", "nocone_port_out_ucast_total", "", true
	case "nonunicast":
		return "nocone_port_in_(mcast|bcast)_total", "nocone_port_out_(mcast|bcast)_total", "", true
	case "errors":
		return "nocone_port_in_errors_total", "nocone_port_out_errors_total", "", true
	case "discards":
		return "nocone_port_in_discards_total", "nocone_port_out_discards_total", "", true
	}
	return "", "", "", false
}

func (s *Server) handlePortGraphs(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	start, end, _, rate, ok := window(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	step := max(end.Sub(start)/portGraphPoints, time.Minute)
	seconds := int(max(rate, step).Seconds())
	selector := fmt.Sprintf(`tenant="%s",device="%s"`, user.TenantID, id)
	inMetric, outMetric, scale, known := portGraphMetric(r.URL.Query().Get("metric"))
	if !known {
		writeError(w, http.StatusBadRequest, "Unknown graph.")
		return
	}
	query := func(metric string) string {
		return fmt.Sprintf(`sum by (port) (rate({__name__=~"%s",%s}[%ds]))%s`, metric, selector, seconds, scale)
	}
	times, in, err := s.metrics.QueryGrouped(r.Context(), query(inMetric), "port", start, end, step)
	if err != nil {
		s.fail(w, "read port graphs", err)
		return
	}
	_, out, err := s.metrics.QueryGrouped(r.Context(), query(outMetric), "port", start, end, step)
	if err != nil {
		s.fail(w, "read port graphs", err)
		return
	}
	ports := make(map[string]PortGraphSeries, len(in))
	for port, values := range in {
		ports[port] = PortGraphSeries{In: values, Out: out[port]}
	}
	writeJSON(w, http.StatusOK, PortGraphs{Times: times, Ports: ports})
}

func (s *Server) handleDeviceEntities(w http.ResponseWriter, r *http.Request) {
	entities, err := s.devices.Entities(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		s.fail(w, "list entities", err)
		return
	}
	writeJSON(w, http.StatusOK, entities)
}

func (s *Server) dbPool() *pgxpool.Pool { return s.pool }

// handleAgentReport stores what an installed agent saw. Only agent-owned keys can be written,
// so an agent can't overwrite data from SNMP.
func (s *Server) handleAgentReport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []device.AgentItem `json:"items"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Items) > 2000 {
		writeError(w, http.StatusBadRequest, "A report can hold at most 2000 items.")
		return
	}
	tenantID, deviceID := userFrom(r.Context()).TenantID, chi.URLParam(r, "id")
	ids, err := s.devices.StoreAgentReport(r.Context(), tenantID, deviceID, req.Items)
	if err != nil {
		s.fail(w, "store agent report", err)
		return
	}
	// What the agent measures is kept as history too, so it has graphs and rules can look back over it.
	if s.metrics != nil && len(ids) > 0 {
		at := time.Now()
		samples := make([]metrics.Sample, 0, len(ids))
		for _, item := range req.Items {
			if id, ok := ids[item.Key]; ok && item.Value != nil && !math.IsNaN(*item.Value) && !math.IsInf(*item.Value, 0) {
				samples = append(samples, metrics.Sample{Name: "nocone_entity_value", Labels: map[string]string{"tenant": tenantID, "device": deviceID, "entity": id}, Value: *item.Value, At: at})
			}
		}
		if err := s.metrics.Write(r.Context(), samples); err != nil {
			slog.Warn("keep agent measures as history", "device", deviceID, "error", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	severity, err := strconv.Atoi(r.URL.Query().Get("severity"))
	if err != nil || severity < 0 || severity > 7 {
		severity = 7
	}
	deviceID := r.URL.Query().Get("device")
	if deviceID != "" && !uuidPattern.MatchString(deviceID) {
		writeError(w, http.StatusBadRequest, "Unknown device.")
		return
	}
	logs, err := s.logs().Recent(r.Context(), userFrom(r.Context()).TenantID, ingest.LogFilter{Query: r.URL.Query().Get("q"), MaxSeverity: severity, DeviceID: deviceID, Limit: 500})
	if err != nil {
		s.fail(w, "search logs", err)
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleListWindows(w http.ResponseWriter, r *http.Request) {
	windows, err := s.devices.Windows(r.Context(), userFrom(r.Context()).TenantID, time.Now())
	if err != nil {
		s.fail(w, "list maintenance windows", err)
		return
	}
	writeJSON(w, http.StatusOK, windows)
}

func (s *Server) handleCreateWindow(w http.ResponseWriter, r *http.Request) {
	var req device.NewWindow
	if !decodeJSON(w, r, &req) {
		return
	}
	for _, id := range []string{req.DeviceID, req.GroupID} {
		if id != "" && !uuidPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "That device or group doesn't exist.")
			return
		}
	}
	id, err := s.devices.CreateWindow(r.Context(), userFrom(r.Context()), clientOf(r).IP, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteWindow(w http.ResponseWriter, r *http.Request) {
	err := s.devices.DeleteWindow(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "windowID"))
	if errors.Is(err, device.ErrWindowNotFound) {
		writeError(w, http.StatusNotFound, "That window no longer exists.")
		return
	}
	if err != nil {
		s.fail(w, "delete maintenance window", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	connections, err := s.devices.Connections(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list connections", err)
		return
	}
	writeJSON(w, http.StatusOK, connections)
}

func (s *Server) handleDeletedPorts(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	ports, err := s.devices.DeletedPorts(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "list deleted ports", err)
		return
	}
	writeJSON(w, http.StatusOK, ports)
}

func (s *Server) handleEntityLimits(w http.ResponseWriter, r *http.Request) {
	var input device.EntityLimits
	if !decodeJSON(w, r, &input) {
		return
	}
	// In order from lowest to highest, for any that are set.
	ordered := []*float64{input.Low, input.WarnLow, input.WarnHigh, input.High}
	var last *float64
	for _, limit := range ordered {
		if limit == nil {
			continue
		}
		if last != nil && *last >= *limit {
			writeError(w, http.StatusBadRequest, "Limits have to go up from low to high.")
			return
		}
		last = limit
	}
	err := s.devices.SetEntityLimits(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), chi.URLParam(r, "entityID"), input)
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That reading doesn't exist.")
		return
	}
	if err != nil {
		s.fail(w, "set reading limits", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePortIgnored(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Ignored bool `json:"ignored"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	err := s.devices.SetPortIgnored(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), chi.URLParam(r, "portID"), input.Ignored)
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That port doesn't exist.")
		return
	}
	if err != nil {
		s.fail(w, "ignore port", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var entityKindName = regexp.MustCompile(`^([a-z0-9_]{1,40}|table:[a-z0-9][a-z0-9-]{0,60})$`)

// handleDeviceTables lists the tables read from a device and what each last gave, so that one can be
// switched off by itself.
func (s *Server) handleDeviceTables(w http.ResponseWriter, r *http.Request) {
	tables, err := s.devices.Tables(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That device doesn't exist.")
		return
	}
	if err != nil {
		s.fail(w, "list device tables", err)
		return
	}
	writeJSON(w, http.StatusOK, tables)
}

func (s *Server) handleDeviceCollection(w http.ResponseWriter, r *http.Request) {
	var input struct {
		DisabledKinds []string `json:"disabled_kinds"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len(input.DisabledKinds) > 100 {
		writeError(w, http.StatusBadRequest, "That's too many.")
		return
	}
	kinds := []string{}
	for _, kind := range input.DisabledKinds {
		if !entityKindName.MatchString(kind) {
			writeError(w, http.StatusBadRequest, "Unknown kind of data.")
			return
		}
		kinds = append(kinds, kind)
	}
	err := s.devices.SetDisabledKinds(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), kinds)
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That device doesn't exist.")
		return
	}
	if err != nil {
		s.fail(w, "set device collection", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleForgetPort(w http.ResponseWriter, r *http.Request) {
	err := s.devices.ForgetDeletedPort(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), chi.URLParam(r, "portID"))
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That port isn't in the list.")
		return
	}
	if err != nil {
		s.fail(w, "forget port", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeviceNotes(w http.ResponseWriter, r *http.Request) {
	notes, err := s.devices.Notes(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if errors.Is(err, device.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Device not found.")
		return
	}
	if err != nil {
		s.fail(w, "read notes", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"notes": notes})
}

func (s *Server) handleSaveDeviceNotes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notes string `json:"notes"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.devices.SaveNotes(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), req.Notes)
	switch {
	case errors.Is(err, device.ErrNotFound):
		writeError(w, http.StatusNotFound, "Device not found.")
	case err != nil:
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleFleetFlows adds up every device the user may see. A flow crossing several exporters counts
// once for each, as there's no reliable way to tell they're the same traffic.
func (s *Server) handleFleetFlows(w http.ResponseWriter, r *http.Request) {
	hours, err := strconv.Atoi(r.URL.Query().Get("hours"))
	if err != nil || hours < 1 || hours > 168 {
		hours = 24
	}
	talkers, err := flow.TopTalkers(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, "", time.Now().Add(-time.Duration(hours)*time.Hour), 50)
	if err != nil {
		s.fail(w, "read flows", err)
		return
	}
	writeJSON(w, http.StatusOK, talkers)
}

func (s *Server) handleDeviceFlows(w http.ResponseWriter, r *http.Request) {
	hours, err := strconv.Atoi(r.URL.Query().Get("hours"))
	if err != nil || hours < 1 || hours > 168 {
		hours = 1
	}
	talkers, err := flow.TopTalkers(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"), time.Now().Add(-time.Duration(hours)*time.Hour), 50)
	if err != nil {
		s.fail(w, "read flows", err)
		return
	}
	writeJSON(w, http.StatusOK, talkers)
}

func (s *Server) handleTraps(w http.ResponseWriter, r *http.Request) {
	traps, err := ingest.ListTraps(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, 500)
	if err != nil {
		s.fail(w, "list traps", err)
		return
	}
	writeJSON(w, http.StatusOK, traps)
}

func (s *Server) handleListChecks(w http.ResponseWriter, r *http.Request) {
	list, err := s.checks.List(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list checks", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateCheck(w http.ResponseWriter, r *http.Request) {
	var c checks.Check
	if !decodeJSON(w, r, &c) {
		return
	}
	err := s.checks.Create(r.Context(), userFrom(r.Context()), clientOf(r).IP, c)
	var form auth.FormError
	if errors.As(err, &form) {
		writeError(w, http.StatusBadRequest, form.Error())
		return
	}
	if err != nil {
		s.fail(w, "create check", err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// checkError answers for what the check handlers have in common.
func (s *Server) checkError(w http.ResponseWriter, what string, err error) {
	var form auth.FormError
	switch {
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.Is(err, checks.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found.")
	default:
		s.fail(w, what, err)
	}
}

func (s *Server) handleTestCheck(w http.ResponseWriter, r *http.Request) {
	var c checks.Check
	if !decodeJSON(w, r, &c) {
		return
	}
	result, err := s.checks.Test(r.Context(), userFrom(r.Context()), c)
	if err != nil {
		s.checkError(w, "test check", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": result.OK, "detail": result.Detail, "latency_ms": float64(result.Latency.Microseconds()) / 1000, "cert_expires": result.CertExpires, "info": result.Web})
}

func (s *Server) handleCheckHistory(w http.ResponseWriter, r *http.Request) {
	history, err := s.checks.History(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "checkID"))
	if err != nil {
		s.checkError(w, "read check history", err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func (s *Server) handleSaveCheck(w http.ResponseWriter, r *http.Request) {
	var c checks.Check
	if !decodeJSON(w, r, &c) {
		return
	}
	if err := s.checks.Update(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "checkID"), c); err != nil {
		s.checkError(w, "update check", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEnableCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.checks.SetEnabled(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "checkID"), req.Enabled); err != nil {
		s.checkError(w, "pause check", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunCheck(w http.ResponseWriter, r *http.Request) {
	if err := s.checks.RunNow(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "checkID")); err != nil {
		s.checkError(w, "run check", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleDeleteCheck(w http.ResponseWriter, r *http.Request) {
	err := s.checks.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "checkID"))
	if errors.Is(err, checks.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err != nil {
		s.fail(w, "delete check", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAllEntities(w http.ResponseWriter, r *http.Request) {
	entities, err := s.devices.AllEntities(r.Context(), userFrom(r.Context()).TenantID, r.URL.Query().Get("kind"), r.URL.Query().Get("state"))
	if err != nil {
		s.fail(w, "list entities", err)
		return
	}
	writeJSON(w, http.StatusOK, paginate(w, r, entities))
}

func (s *Server) handleGetDashboard(w http.ResponseWriter, r *http.Request) {
	layout, err := s.devices.Dashboard(r.Context(), userFrom(r.Context()))
	if err != nil {
		s.fail(w, "read dashboard", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(layout)
}

func (s *Server) handleSaveDashboard(w http.ResponseWriter, r *http.Request) {
	var layout []struct {
		ID     string `json:"id"`
		Widget string `json:"widget"`
		X      int    `json:"x"`
		Y      int    `json:"y"`
		W      int    `json:"w"`
		H      int    `json:"h"`
	}
	if !decodeJSON(w, r, &layout) {
		return
	}
	if len(layout) > 40 {
		writeError(w, http.StatusBadRequest, "A dashboard can have at most 40 widgets.")
		return
	}
	if err := s.devices.SaveDashboard(r.Context(), userFrom(r.Context()), layout); err != nil {
		s.fail(w, "save dashboard", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAllPorts(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state != "" && state != "up" && state != "down" && state != "disabled" {
		writeError(w, http.StatusBadRequest, "Unknown port state.")
		return
	}
	kind, duplex := r.URL.Query().Get("kind"), r.URL.Query().Get("duplex")
	if !oneOf(kind, "physical", "virtual", "vlan") || !oneOf(duplex, "full", "half") {
		writeError(w, http.StatusBadRequest, "Unknown filter.")
		return
	}
	speedBps, _ := strconv.ParseInt(r.URL.Query().Get("speed"), 10, 64)
	ports, err := s.devices.AllPorts(r.Context(), userFrom(r.Context()).TenantID, device.PortFilter{Query: r.URL.Query().Get("q"), State: state, Limit: 5000, Kind: kind, Duplex: duplex, SpeedBps: speedBps, Problems: r.URL.Query().Get("problems") == "1"})
	if err != nil {
		s.fail(w, "list all ports", err)
		return
	}
	if r.URL.Query().Get("limit") == "" {
		q := r.URL.Query()
		q.Set("limit", "500")
		r.URL.RawQuery = q.Encode()
	}
	writeJSON(w, http.StatusOK, paginate(w, r, ports))
}

func (s *Server) handleAllEvents(w http.ResponseWriter, r *http.Request) {
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if err != nil {
		before = 0
	}
	events, err := s.devices.AllEvents(r.Context(), userFrom(r.Context()).TenantID, before, 100)
	if err != nil {
		s.fail(w, "list events", err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

// knownSite refuses a site with no collector: a device given one would wait forever for a poll that can't come.
func (s *Server) knownSite(w http.ResponseWriter, r *http.Request, site string) bool {
	site = strings.TrimSpace(site)
	if site == "" {
		return true
	}
	sites, err := s.devices.CollectorSites(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "read collector sites", err)
		return false
	}
	if !slices.Contains(sites, site) {
		writeError(w, http.StatusBadRequest, "There's no remote collector at "+site+". Add one first, or poll from this server.")
		return false
	}
	return true
}

func (s *Server) handleCollectorSites(w http.ResponseWriter, r *http.Request) {
	sites, err := s.devices.CollectorSites(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "read collector sites", err)
		return
	}
	writeJSON(w, http.StatusOK, sites)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	results, err := s.devices.Search(r.Context(), userFrom(r.Context()).TenantID, r.URL.Query().Get("q"))
	if err != nil {
		s.fail(w, "search", err)
		return
	}
	writeJSON(w, http.StatusOK, results)
}

func (s *Server) handleLocate(w http.ResponseWriter, r *http.Request) {
	result, err := s.devices.Locate(r.Context(), userFrom(r.Context()).TenantID, r.URL.Query().Get("q"))
	if err != nil {
		s.fail(w, "locate", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	topo, err := s.devices.GetTopology(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "build topology", err)
		return
	}
	writeJSON(w, http.StatusOK, topo)
}

func (s *Server) handleProfiles(w http.ResponseWriter, _ *http.Request) {
	type row struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Vendor     string   `json:"vendor"`
		Type       string   `json:"type"`
		Items      int      `json:"items"`
		Provenance []string `json:"provenance"`
	}
	out := []row{}
	if s.profiles != nil {
		for _, p := range s.profiles.All() {
			out = append(out, row{p.ID, p.Name, p.Vendor, p.Type, len(s.profiles.Effective(p)), p.Provenance})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDiscoveryJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.discovery.Jobs(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list discovery", err)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Server) handleDiscoveryStart(w http.ResponseWriter, r *http.Request) {
	var req discovery.Request
	if !decodeJSON(w, r, &req) {
		return
	}
	s.startDiscovery(w, r, func() (string, error) {
		return s.discovery.Start(r.Context(), userFrom(r.Context()), clientOf(r).IP, req)
	})
}

func (s *Server) handleDiscoveryNeighbours(w http.ResponseWriter, r *http.Request) {
	var req discovery.Request
	if !decodeJSON(w, r, &req) {
		return
	}
	s.startDiscovery(w, r, func() (string, error) {
		return s.discovery.StartNeighbours(r.Context(), userFrom(r.Context()), clientOf(r).IP, req)
	})
}

func (s *Server) handleDiscoverySchedules(w http.ResponseWriter, r *http.Request) {
	list, err := s.discovery.Schedules(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list discovery schedules", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAddDiscoverySchedule(w http.ResponseWriter, r *http.Request) {
	var req discovery.ScheduleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.discovery.AddSchedule(r.Context(), userFrom(r.Context()), clientOf(r).IP, req)
	if !s.scheduleError(w, "add discovery schedule", err) {
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	}
}

func (s *Server) handleUpdateDiscoverySchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EveryMinutes int  `json:"every_minutes"`
		Enabled      bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.discovery.UpdateSchedule(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "scheduleID"), req.EveryMinutes, req.Enabled)
	if !s.scheduleError(w, "update discovery schedule", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleDeleteDiscoverySchedule(w http.ResponseWriter, r *http.Request) {
	err := s.discovery.DeleteSchedule(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "scheduleID"))
	if !s.scheduleError(w, "delete discovery schedule", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleRunDiscoverySchedule(w http.ResponseWriter, r *http.Request) {
	id, err := s.discovery.RunNow(r.Context(), userFrom(r.Context()), chi.URLParam(r, "scheduleID"))
	if !s.scheduleError(w, "run discovery schedule", err) {
		writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
	}
}

// scheduleError writes the answer for a failed schedule call, and reports whether there was one.
func (s *Server) scheduleError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.Is(err, discovery.ErrUnknownSchedule):
		writeError(w, http.StatusNotFound, "Not found.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) startDiscovery(w http.ResponseWriter, _ *http.Request, start func() (string, error)) {
	id, err := start()
	var form auth.FormError
	if errors.As(err, &form) {
		writeError(w, http.StatusBadRequest, form.Error())
		return
	}
	if err != nil {
		s.fail(w, "start discovery", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
}

// paginate applies optional limit and offset parameters and reports the full size in a header.
func paginate[T any](w http.ResponseWriter, r *http.Request, items []T) []T {
	w.Header().Set("X-Total-Count", strconv.Itoa(len(items)))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = min(max(offset, 0), len(items))
	items = items[offset:]
	if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && limit >= 0 && limit < len(items) {
		items = items[:limit]
	}
	return items
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	first := s[0]
	if first >= 'a' && first <= 'z' {
		return string(first-32) + s[1:]
	}
	return s
}

// allowedTarget refuses a device address the tenant may not reach from this server, saying why,
// even when the reachability test is skipped. A device at a remote site is reached from there.
func allowedTarget(w http.ResponseWriter, r *http.Request, host, site string) bool {
	if site != "" {
		return true
	}
	if _, err := netguard.Target(r.Context(), host); errors.Is(err, netguard.ErrBlocked) {
		writeError(w, http.StatusBadRequest, "That address belongs to this server's own network. Ask the platform administrator if this tenant should monitor it.")
		return false
	}
	return true
}

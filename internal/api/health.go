package api

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/buildinfo"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/support"
)

// UseSupport attaches the record of what goes wrong in this installation, and device recordings.
func (s *Server) UseSupport(recorder *faults.Recorder, captures *support.Captures) {
	s.recorder = recorder
	s.captures = captures
}

// healthRoutes are for platform administrators: what went wrong belongs to the whole installation.
func (s *Server) healthRoutes(r chi.Router) {
	r.Get("/platform/health", s.handleHealth)
	r.Get("/platform/health/fixed", s.handleHealthFixed)
	r.Post("/platform/health/faults/resolve", s.handleResolveFault)
	r.With(validParam("faultID")).Post("/platform/health/faults/{faultID}/resolve", s.handleResolveFault)
	r.With(validParam("reportID")).Post("/platform/health/reports/{reportID}/close", s.handleCloseReport)
	r.Get("/platform/health/support-file", s.handleSupportFile)
}

// reportRoutes are open to everyone signed in: anyone can hit a problem and say so.
func (s *Server) reportRoutes(r chi.Router) {
	r.Post("/client-errors", s.handleClientError)
	r.Post("/problem-reports", s.handleProblemReport)
	r.Get("/devices/unsupported", s.handleUnsupportedDevices)
	r.With(validDeviceID).Get("/devices/{id}/capture", s.handleCaptureStatus)
	r.With(validDeviceID, requirePermission(auth.PermDevicesManage)).Post("/devices/{id}/capture/run", s.handleCaptureStart)
	r.With(validDeviceID, requirePermission(auth.PermDevicesManage)).Get("/devices/{id}/capture/download", s.handleCaptureDownload)
}

// recoverer turns a panic in a request into a 500 and a log record with the stack, which the
// recorder keeps. The server carries on with other requests.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			caught := recover()
			if caught == nil {
				return
			}
			if caught == http.ErrAbortHandler { // the connection is gone; the standard library expects this one back
				panic(caught)
			}
			route := r.Method + " " + r.URL.Path
			if pattern := chi.RouteContext(r.Context()); pattern != nil && pattern.RoutePattern() != "" {
				route = r.Method + " " + pattern.RoutePattern()
			}
			slog.Error("request crashed", "route", route, "panic", fmt.Sprint(caught), "stack", string(debug.Stack()))
			if r.Header.Get("Connection") != "Upgrade" {
				writeError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// What was logged in the last few seconds is still in memory.
	if s.recorder != nil {
		s.recorder.Flush(ctx, s.pool)
	}
	open, err := faults.List(ctx, s.pool, false, 500)
	if err != nil {
		s.fail(w, "list recorded faults", err)
		return
	}
	reports, err := faults.Reports(ctx, s.pool, false, 200)
	if err != nil {
		s.fail(w, "list problem reports", err)
		return
	}
	models, err := support.Models(ctx, s.pool)
	if err != nil {
		s.fail(w, "list device models", err)
		return
	}
	unsupported := []support.Model{}
	for _, m := range models {
		if !m.Supported {
			unsupported = append(unsupported, m)
		}
	}
	if open == nil {
		open = []faults.Fault{}
	}
	if reports == nil {
		reports = []faults.Report{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": buildinfo.Version, "started_at": s.startedAt, "recording": s.recorder != nil,
		"faults": open, "reports": reports, "unsupported": unsupported,
	})
}

func (s *Server) handleHealthFixed(w http.ResponseWriter, r *http.Request) {
	fixed, err := faults.List(r.Context(), s.pool, true, 200)
	if err != nil {
		s.fail(w, "list fixed faults", err)
		return
	}
	closed, err := faults.Reports(r.Context(), s.pool, true, 100)
	if err != nil {
		s.fail(w, "list closed reports", err)
		return
	}
	if fixed == nil {
		fixed = []faults.Fault{}
	}
	if closed == nil {
		closed = []faults.Report{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"faults": fixed, "reports": closed})
}

func (s *Server) handleResolveFault(w http.ResponseWriter, r *http.Request) {
	_, err := faults.Resolve(r.Context(), s.pool, chi.URLParam(r, "faultID"))
	if errors.Is(err, faults.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That one is already marked fixed, or is gone.")
		return
	}
	if err != nil {
		s.fail(w, "mark fault fixed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCloseReport(w http.ResponseWriter, r *http.Request) {
	err := faults.CloseReport(r.Context(), s.pool, chi.URLParam(r, "reportID"))
	if errors.Is(err, faults.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That report is already closed, or is gone.")
		return
	}
	if err != nil {
		s.fail(w, "close problem report", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSupportFile builds the file an administrator sends to support. It is built in memory first,
// so a failure halfway gives an error and not half a zip.
func (s *Server) handleSupportFile(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	opts := support.Options{Settings: s.liveSettings(r.Context()), StartedAt: s.startedAt, Checks: s.supportChecks(r.Context())}
	if s.recorder != nil {
		s.recorder.Flush(r.Context(), s.pool)
		opts.Recent = s.recorder.Recent()
	}
	var file bytes.Buffer
	if err := support.Bundle(r.Context(), s.pool, &file, opts); err != nil {
		s.fail(w, "build support file", err)
		return
	}
	err := db.InTenant(r.Context(), s.pool, user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "support.file", "", clientOf(r).IP, nil)
	})
	if err != nil {
		s.fail(w, "record support file", err)
		return
	}
	name := "nocone-support-" + time.Now().UTC().Format("20060102-1504") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(file.Bytes())
}

// handleClientError records an error from someone's browser. Who they are isn't kept: the fault
// matters, not the person.
func (s *Server) handleClientError(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Message string `json:"message"`
		Stack   string `json:"stack"`
		Page    string `json:"page"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" || len(req.Message) > 2000 || len(req.Stack) > 20000 || len(req.Page) > 500 {
		writeError(w, http.StatusBadRequest, "That isn't an error report.")
		return
	}
	if s.recorder != nil {
		// The first lines of the stack tell two errors with the same message apart.
		where := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Stack), req.Message)), "\n", 3)
		if len(where) > 2 {
			where = where[:2]
		}
		detail := "Page: " + faults.Normalize(req.Page) + "\nBrowser: " + r.UserAgent() + "\nVersion: " + buildinfo.Version + "\n\n" + req.Stack
		s.recorder.Record(faults.Browser, "error", req.Message+"\x00"+strings.Join(where, "\n"), req.Message, detail)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleProblemReport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Description string `json:"description"`
		Page        string `json:"page"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Description = strings.TrimSpace(req.Description)
	if req.Description == "" {
		writeError(w, http.StatusBadRequest, "Say what went wrong, in a sentence or two.")
		return
	}
	if len(req.Description) > 4000 {
		writeError(w, http.StatusBadRequest, "That's too long. Keep it under 4,000 characters.")
		return
	}
	user := userFrom(r.Context())
	if err := faults.AddReport(r.Context(), s.pool, user.TenantID, user.Username, req.Description, req.Page, r.UserAgent()); err != nil {
		s.fail(w, "store problem report", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUnsupportedDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := support.Unsupported(r.Context(), s.pool, userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list unsupported devices", err)
		return
	}
	writeJSON(w, http.StatusOK, devices)
}

func (s *Server) needCaptures(w http.ResponseWriter) bool {
	if s.captures == nil {
		writeError(w, http.StatusServiceUnavailable, "Recordings aren't available on this server.")
		return false
	}
	return true
}

func (s *Server) handleCaptureStatus(w http.ResponseWriter, r *http.Request) {
	if !s.needCaptures(w) {
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	unsupported, err := support.IsUnsupported(r.Context(), s.pool, user.TenantID, id)
	if err != nil {
		s.fail(w, "check device support", err)
		return
	}
	status, err := s.captures.Status(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "get device recording", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unsupported": unsupported, "capture": status})
}

func (s *Server) handleCaptureStart(w http.ResponseWriter, r *http.Request) {
	if !s.needCaptures(w) {
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	err := s.captures.Start(r.Context(), user.TenantID, id, user.Username)
	var refusal support.Refusal
	switch {
	case errors.As(err, &refusal):
		writeError(w, http.StatusConflict, refusal.Error())
		return
	case errors.Is(err, support.ErrBusy):
		writeError(w, http.StatusConflict, "This device is already being recorded.")
		return
	case err != nil:
		s.fail(w, "start device recording", err)
		return
	}
	err = db.InTenant(r.Context(), s.pool, user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "device.capture", id, clientOf(r).IP, nil)
	})
	if err != nil {
		slog.Error("record device recording", "error", err)
	}
	status, err := s.captures.Status(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "get device recording", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"unsupported": true, "capture": status})
}

func (s *Server) handleCaptureDownload(w http.ResponseWriter, r *http.Request) {
	if !s.needCaptures(w) {
		return
	}
	user := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	if _, err := s.devices.Get(r.Context(), user.TenantID, id); err != nil {
		s.fail(w, "get device", err)
		return
	}
	data, err := s.captures.Data(r.Context(), user.TenantID, id)
	if err != nil {
		s.fail(w, "read device recording", err)
		return
	}
	// The name says nothing about whose device it was.
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="nocone-device-`+id[:8]+`.snmprec.gz"`)
	_, _ = w.Write(data)
}

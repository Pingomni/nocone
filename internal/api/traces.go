package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/metrics"
	"github.com/Pingomni/nocone/internal/trace"
)

// How long each span is, and it decides how many points a graph gets.
var traceRanges = map[string]time.Duration{"5m": 5 * time.Minute, "15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func (s *Server) traceRoutes(r chi.Router) {
	r.Route("/traces", func(r chi.Router) {
		// A path's hops show the whole network's routes, so these are for users who can see all of it.
		r.Use(requireUnscoped)
		manage := requirePermission(auth.PermTraceManage)
		r.Get("/", s.handleListTraces)
		r.With(manage).Post("/", s.handleSaveTrace)
		r.With(manage).Post("/once", s.handleTraceOnce)
		r.With(validParam("traceID")).Get("/{traceID}", s.handleGetTrace)
		r.With(validParam("traceID")).Get("/{traceID}/series", s.handleTraceSeries)
		r.With(manage, validParam("traceID")).Put("/{traceID}", s.handleSaveTrace)
		r.With(manage, validParam("traceID")).Delete("/{traceID}", s.handleDeleteTrace)
		r.With(manage, validParam("traceID")).Post("/{traceID}/run", s.handleRunTrace)
	})
}

func (s *Server) traceStore() *trace.Store { return trace.NewStore(s.dbPool()) }

func (s *Server) traceError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, trace.ErrNotFound):
		writeError(w, http.StatusNotFound, "That path no longer exists.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, action, err)
	}
}

func (s *Server) handleListTraces(w http.ResponseWriter, r *http.Request) {
	tenant := userFrom(r.Context()).TenantID
	list, err := s.traceStore().List(r.Context(), tenant)
	if err != nil {
		s.traceError(w, "list paths", err)
		return
	}
	reply := struct {
		Targets []trace.Target        `json:"targets"`
		Times   []int64               `json:"times"`
		Latency map[string][]*float64 `json:"latency"`
	}{Targets: list, Times: []int64{}, Latency: map[string][]*float64{}}
	if len(list) > 0 && s.metrics != nil {
		end := time.Now()
		// A missing line isn't worth failing the page for.
		query := fmt.Sprintf(`avg_over_time(nocone_trace_final_ms{tenant="%s"}[60s])`, tenant)
		if times, values, err := s.metrics.QueryGrouped(r.Context(), query, "target", end.Add(-time.Hour), end, time.Minute); err == nil {
			reply.Times, reply.Latency = times, values
		} else {
			slog.Warn("read path latency", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

func (s *Server) handleSaveTrace(w http.ResponseWriter, r *http.Request) {
	var in trace.Target
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.traceStore().Save(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "traceID"), in)
	if err != nil {
		s.traceError(w, "save path", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (s *Server) handleDeleteTrace(w http.ResponseWriter, r *http.Request) {
	if err := s.traceStore().Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "traceID")); err != nil {
		s.traceError(w, "delete path", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunTrace(w http.ResponseWriter, r *http.Request) {
	if err := s.traceStore().RunNow(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "traceID")); err != nil {
		s.traceError(w, "run path", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// hopValue is the latest number a query gives for each hop.
func hopValue(values map[string][]*float64, hop int) *float64 {
	series := values[strconv.Itoa(hop)]
	for i := len(series) - 1; i >= 0; i-- {
		if series[i] != nil {
			return series[i]
		}
	}
	return nil
}

// overSpan replaces each hop's recent numbers with those for a longer span, from the metric store.
func (s *Server) overSpan(r *http.Request, tenant, id string, hops []trace.HopStat, span time.Duration) ([]trace.HopStat, error) {
	seconds := int(span.Seconds())
	selector := fmt.Sprintf(`{tenant="%s",target="%s"}`, tenant, id)
	end := time.Now()
	read := func(query string) (map[string][]*float64, error) {
		_, values, err := s.metrics.QueryGrouped(r.Context(), query, "hop", end.Add(-time.Minute), end, time.Minute)
		return values, err
	}
	avg, err := read(fmt.Sprintf(`avg_over_time(nocone_trace_rtt_ms%s[%ds])`, selector, seconds))
	if err != nil {
		return hops, err
	}
	low, err := read(fmt.Sprintf(`min_over_time(nocone_trace_rtt_ms%s[%ds])`, selector, seconds))
	if err != nil {
		return hops, err
	}
	high, err := read(fmt.Sprintf(`max_over_time(nocone_trace_rtt_ms%s[%ds])`, selector, seconds))
	if err != nil {
		return hops, err
	}
	sent, err := read(fmt.Sprintf(`count_over_time(nocone_trace_lost%s[%ds])`, selector, seconds))
	if err != nil {
		return hops, err
	}
	lost, err := read(fmt.Sprintf(`sum_over_time(nocone_trace_lost%s[%ds])`, selector, seconds))
	if err != nil {
		return hops, err
	}
	out := make([]trace.HopStat, len(hops))
	for i, h := range hops {
		h.Avg, h.Min, h.Max = hopValue(avg, h.Hop), hopValue(low, h.Hop), hopValue(high, h.Hop)
		h.Sent, h.Lost, h.Loss = 0, 0, 0
		if v := hopValue(sent, h.Hop); v != nil {
			h.Sent = int(*v)
		}
		if v := hopValue(lost, h.Hop); v != nil {
			h.Lost = int(*v)
		}
		if h.Sent > 0 {
			h.Loss = float64(h.Lost) / float64(h.Sent) * 100
		}
		out[i] = h
	}
	return out, nil
}

func (s *Server) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	tenant, id := userFrom(r.Context()).TenantID, chi.URLParam(r, "traceID")
	target, hops, changes, err := s.traceStore().Get(r.Context(), tenant, id)
	if err != nil {
		s.traceError(w, "read path", err)
		return
	}
	span := r.URL.Query().Get("range")
	notice := ""
	if length, known := traceRanges[span]; known && s.metrics != nil {
		wide, err := s.overSpan(r, tenant, id, hops, length)
		if err != nil {
			slog.Warn("read path history", "path", id, "error", err)
			notice = "History couldn't be read, so these are the most recent samples."
		} else {
			hops = wide
		}
	} else if span != "" && !known {
		writeError(w, http.StatusBadRequest, "Unknown time range.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"target": target, "hops": hops, "changes": changes, "notice": notice,
		"diagnosis": trace.Diagnose(hops, target.Reached, target.LossWarn, target.LatencyWarn),
	})
}

func (s *Server) handleTraceSeries(w http.ResponseWriter, r *http.Request) {
	tenant, id := userFrom(r.Context()).TenantID, chi.URLParam(r, "traceID")
	target, _, _, err := s.traceStore().Get(r.Context(), tenant, id)
	if err != nil {
		s.traceError(w, "read path", err)
		return
	}
	end := time.Now()
	start := end.Add(-time.Hour)
	step := time.Duration(0)
	if span, known := traceRanges[r.URL.Query().Get("range")]; known {
		start, step = end.Add(-span), span/300
	} else if r.URL.Query().Get("range") != "" || r.URL.Query().Get("from") != "" {
		var ok bool
		if start, end, step, _, ok = window(r); !ok {
			writeError(w, http.StatusBadRequest, "Unknown time range.")
			return
		}
	} else {
		step = time.Hour / 300
	}
	hop, err := strconv.Atoi(r.URL.Query().Get("hop"))
	if err != nil || hop < 1 || hop > 64 {
		writeError(w, http.StatusBadRequest, "Unknown hop.")
		return
	}
	step = max(step, time.Duration(target.Interval)*time.Second)
	seconds := int(step.Seconds())
	selector := fmt.Sprintf(`{tenant="%s",target="%s",hop="%d"}`, tenant, id, hop)
	result, err := s.metrics.QueryRange(r.Context(), []metrics.NamedQuery{
		{Name: "Average latency", Query: fmt.Sprintf(`avg_over_time(nocone_trace_rtt_ms%s[%ds])`, selector, seconds)},
		{Name: "Worst latency", Query: fmt.Sprintf(`max_over_time(nocone_trace_rtt_ms%s[%ds])`, selector, seconds)},
		{Name: "Packet loss", Query: fmt.Sprintf(`avg_over_time(nocone_trace_lost%s[%ds]) * 100`, selector, seconds)},
	}, start, end, step)
	if err != nil {
		s.fail(w, "read path history", err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTraceOnce(w http.ResponseWriter, r *http.Request) {
	var in trace.Target
	if !decodeJSON(w, r, &in) {
		return
	}
	engine := s.traceEngine
	if engine == nil {
		engine = trace.Engine{}
	}
	hops, diagnosis, address, err := trace.Once(r.Context(), engine, net.DefaultResolver, in, 3)
	if err != nil {
		s.traceError(w, "trace", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hops": hops, "diagnosis": diagnosis, "address": address})
}

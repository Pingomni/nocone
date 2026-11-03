package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/billing"
)

func (s *Server) billRoutes(r chi.Router) {
	// A bill can cover ports a scoped user can't see, so bills are for everyone else.
	r.With(requireUnscoped).Get("/bills", s.handleListBills)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped).Post("/bills", s.handleCreateBill)
	r.With(requireUnscoped, validParam("billID")).Get("/bills/{billID}", s.handleGetBill)
	r.With(requireUnscoped, validParam("billID")).Get("/bills/{billID}/samples", s.handleBillSamples)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("billID")).Put("/bills/{billID}", s.handleUpdateBill)
	r.With(requirePermission(auth.PermDevicesManage), requireUnscoped, validParam("billID")).Delete("/bills/{billID}", s.handleDeleteBill)
}

func (s *Server) billError(w http.ResponseWriter, action string, err error) {
	if errors.Is(err, billing.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That bill no longer exists.")
		return
	}
	var form auth.FormError
	if errors.As(err, &form) {
		writeError(w, http.StatusBadRequest, form.Error())
		return
	}
	s.fail(w, action, err)
}

func (s *Server) handleListBills(w http.ResponseWriter, r *http.Request) {
	bills, err := billing.NewStore(s.dbPool()).List(r.Context(), userFrom(r.Context()).TenantID, time.Now())
	if err != nil {
		s.billError(w, "list bills", err)
		return
	}
	writeJSON(w, http.StatusOK, bills)
}

func (s *Server) handleGetBill(w http.ResponseWriter, r *http.Request) {
	bill, periods, err := billing.NewStore(s.dbPool()).Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "billID"), time.Now())
	if err != nil {
		s.billError(w, "get bill", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bill": bill, "periods": periods})
}

// handleBillSamples gives a period's traffic for a graph, in bits per second. Passing at chooses the
// period holding that moment.
func (s *Server) handleBillSamples(w http.ResponseWriter, r *http.Request) {
	at := time.Now()
	if text := r.URL.Query().Get("at"); text != "" {
		parsed, err := time.Parse(time.RFC3339, text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "That time isn't valid.")
			return
		}
		at = parsed
	}
	bill, samples, err := billing.NewStore(s.dbPool()).Samples(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "billID"), at)
	if err != nil {
		s.billError(w, "read bill samples", err)
		return
	}
	u := billing.Measure(samples, bill.Basis)
	times := make([]int64, len(samples))
	in := make([]*float64, len(samples))
	out := make([]*float64, len(samples))
	in95 := make([]*float64, len(samples))
	out95 := make([]*float64, len(samples))
	for i, sample := range samples {
		inRate, outRate := sample.InBytes*8/billing.SampleSeconds, sample.OutBytes*8/billing.SampleSeconds
		times[i], in[i], out[i], in95[i], out95[i] = sample.At.Unix(), &inRate, &outRate, &u.In95Bps, &u.Out95Bps
	}
	writeJSON(w, http.StatusOK, map[string]any{"period_start": bill.PeriodStart, "period_end": bill.PeriodEnd, "times": times, "series": []map[string]any{
		{"name": "In", "values": in}, {"name": "Out", "values": out}, {"name": "95th in", "values": in95}, {"name": "95th out", "values": out95},
	}})
}

func (s *Server) handleCreateBill(w http.ResponseWriter, r *http.Request) {
	var input billing.Input
	if !decodeJSON(w, r, &input) {
		return
	}
	if err := input.Validate(); err != nil {
		s.billError(w, "validate bill", err)
		return
	}
	id, err := billing.NewStore(s.dbPool()).Create(r.Context(), userFrom(r.Context()), clientOf(r).IP, input)
	if err != nil {
		s.billError(w, "create bill", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleUpdateBill(w http.ResponseWriter, r *http.Request) {
	var input billing.Input
	if !decodeJSON(w, r, &input) {
		return
	}
	if err := input.Validate(); err != nil {
		s.billError(w, "validate bill", err)
		return
	}
	if err := billing.NewStore(s.dbPool()).Update(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "billID"), input); err != nil {
		s.billError(w, "update bill", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteBill(w http.ResponseWriter, r *http.Request) {
	if err := billing.NewStore(s.dbPool()).Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "billID")); err != nil {
		s.billError(w, "delete bill", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

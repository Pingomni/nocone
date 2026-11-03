package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/poller"
)

// UseCollectors attaches remote collectors.
func (s *Server) UseCollectors(store *collector.Store) { s.sites = store }

type collectorKey struct{}

func (s *Server) requireCollector(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.sites == nil {
			writeError(w, http.StatusNotFound, "Not found.")
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeError(w, http.StatusUnauthorized, "A collector token is required.")
			return
		}
		who, err := s.sites.Authenticate(r.Context(), token)
		if errors.Is(err, collector.ErrUnknown) {
			writeError(w, http.StatusUnauthorized, "That collector token isn't valid.")
			return
		}
		if err != nil {
			slog.Error("authenticate collector", "error", err)
			writeError(w, http.StatusInternalServerError, "Couldn't check the token.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), collectorKey{}, who)))
	})
}

func (s *Server) handleCollectorClaim(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Limit int `json:"limit"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Limit < 1 || req.Limit > 1000 {
		req.Limit = 200
	}
	targets, err := s.sites.Claim(r.Context(), r.Context().Value(collectorKey{}).(collector.Identity), req.Limit)
	if err != nil {
		slog.Error("collector claim", "error", err)
		writeError(w, http.StatusInternalServerError, "Couldn't hand out work.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": targets})
}

func (s *Server) handleCollectorResults(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Results []poller.Result `json:"results"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if !decodeLargeJSON(w, r, &req) {
		return
	}
	applied, err := s.sites.ApplyResults(r.Context(), r.Context().Value(collectorKey{}).(collector.Identity), req.Results)
	if err != nil {
		slog.Error("collector results", "error", err)
		writeError(w, http.StatusInternalServerError, "Couldn't store results.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"applied": applied})
}

func (s *Server) handleListCollectors(w http.ResponseWriter, r *http.Request) {
	list, err := s.sites.List(r.Context(), userFrom(r.Context()).TenantID)
	if err != nil {
		s.fail(w, "list collectors", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateCollector(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Site string `json:"site"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	token, err := s.sites.Create(r.Context(), userFrom(r.Context()), clientOf(r).IP, req.Name, req.Site)
	if err != nil {
		accountError(w, "create collector", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"token": token})
}

func (s *Server) handleDeleteCollector(w http.ResponseWriter, r *http.Request) {
	err := s.sites.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "collectorID"))
	if errors.Is(err, collector.ErrUnknown) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err != nil {
		s.fail(w, "delete collector", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

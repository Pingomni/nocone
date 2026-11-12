package api

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/webpush"
)

// UsePush gives the server the notifications people receive in the installed app.
func (s *Server) UsePush(service *webpush.Service) { s.push = service }

// pushRoutes are each person's own: which of their browsers get notifications.
func (s *Server) pushRoutes(r chi.Router) {
	own := r.With(s.needPush)
	own.Get("/push", s.handlePush)
	own.Post("/push/devices", s.handlePushSubscribe)
	own.Post("/push/devices/remove", s.handlePushRemove)
	own.Post("/push/test", s.handlePushTest)
}

func (s *Server) needPush(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.push == nil {
			writeError(w, http.StatusServiceUnavailable, "App notifications aren't available on this server.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) pushError(w http.ResponseWriter, what string, err error) bool {
	var invalid webpush.Invalid
	switch {
	case err == nil:
		return false
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Error())
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	key, err := s.push.PublicKey(r.Context())
	if s.pushError(w, "push key", err) {
		return
	}
	devices, err := s.push.Devices(r.Context(), user.TenantID, user.ID)
	if s.pushError(w, "push devices", err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"public_key": key, "devices": devices})
}

// origin is where the browser has the app open. sameOrigin has already checked that a stated
// origin is this server's own.
func origin(r *http.Request, secure bool) string {
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err == nil && u.Host == r.Host {
			return u.Scheme + "://" + u.Host
		}
	}
	if secure {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	var req webpush.Subscription
	if !decodeJSON(w, r, &req) {
		return
	}
	user := userFrom(r.Context())
	if s.pushError(w, "push subscribe", s.push.Subscribe(r.Context(), user.TenantID, user.ID, origin(r, s.cookieSecure), req)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePushRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       string `json:"id"`
		Endpoint string `json:"endpoint"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ID == "" && req.Endpoint == "" {
		writeError(w, http.StatusBadRequest, "Say which browser to remove.")
		return
	}
	user := userFrom(r.Context())
	if s.pushError(w, "push remove", s.push.Remove(r.Context(), user.TenantID, user.ID, req.ID, req.Endpoint)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := s.push.SendToUser(r.Context(), user.TenantID, user.ID, webpush.Notification{
		Title: branding.Name(), Body: "Notifications are working on this device.", Path: "/account", Tag: "test",
	})
	if errors.Is(err, webpush.ErrNobody) {
		writeError(w, http.StatusBadRequest, "Notifications aren't on in any of your browsers yet.")
		return
	}
	if err != nil {
		// What went wrong is in words already, with no address in it.
		writeError(w, http.StatusBadGateway, "The test couldn't be sent: "+err.Error()+".")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

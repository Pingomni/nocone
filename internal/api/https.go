package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/webtls"
)

// UseWebTLS lets the settings page change the certificate the web interface serves.
func (s *Server) UseWebTLS(m *webtls.Manager) { s.webTLS = m }

func (s *Server) httpsRoutes(r chi.Router) {
	r.Get("/platform/https", s.handleHTTPS)
	r.Post("/platform/https/letsencrypt", s.handleHTTPSLetsEncrypt)
	r.Post("/platform/https/own", s.handleHTTPSOwn)
	r.Post("/platform/https/self-signed", s.handleHTTPSSelfSigned)
	r.Post("/platform/https/installed", s.handleHTTPSInstalled)
}

func (s *Server) handleHTTPS(w http.ResponseWriter, r *http.Request) {
	if s.webTLS == nil {
		// Something in front of NOCOne, such as nginx, serves HTTPS, or nothing does.
		writeJSON(w, http.StatusOK, map[string]any{"managed": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"managed": true, "info": s.webTLS.Info()})
}

func (s *Server) httpsError(w http.ResponseWriter, action string, err error) {
	var user webtls.UserError
	if errors.As(err, &user) {
		writeError(w, http.StatusBadRequest, user.Error())
		return
	}
	s.fail(w, action, err)
}

func (s *Server) httpsManaged(w http.ResponseWriter) bool {
	if s.webTLS == nil {
		writeError(w, http.StatusConflict, "HTTPS is served in front of NOCOne on this server, so its certificate is set there.")
		return false
	}
	return true
}

func (s *Server) handleHTTPSLetsEncrypt(w http.ResponseWriter, r *http.Request) {
	if !s.httpsManaged(w) {
		return
	}
	var in struct {
		Domain string `json:"domain"`
		Email  string `json:"email"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := s.webTLS.LetsEncrypt(r.Context(), in.Domain, in.Email); err != nil {
		s.httpsError(w, "ask let's encrypt", err)
		return
	}
	s.auditSystem(r, "settings.https", "letsencrypt", map[string]any{"domain": in.Domain})
	writeJSON(w, http.StatusAccepted, s.webTLS.Info())
}

func (s *Server) handleHTTPSOwn(w http.ResponseWriter, r *http.Request) {
	if !s.httpsManaged(w) {
		return
	}
	var in struct {
		Cert   string `json:"cert_pem"`
		Key    string `json:"key_pem"`
		Domain string `json:"domain"`
	}
	if !decodeLargeJSON(w, r, &in, 1<<20) {
		return
	}
	cert, err := s.webTLS.UseOwn(r.Context(), in.Cert, in.Key, in.Domain)
	if err != nil {
		s.httpsError(w, "use own certificate", err)
		return
	}
	// The record names the certificate, never the key.
	s.auditSystem(r, "settings.https", "uploaded", map[string]any{"names": cert.Names, "fingerprint": cert.Fingerprint})
	writeJSON(w, http.StatusOK, s.webTLS.Info())
}

func (s *Server) handleHTTPSSelfSigned(w http.ResponseWriter, r *http.Request) {
	if !s.httpsManaged(w) {
		return
	}
	var in struct {
		Domain string `json:"domain"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	cert, err := s.webTLS.SelfSigned(r.Context(), in.Domain)
	if err != nil {
		s.httpsError(w, "make self-signed certificate", err)
		return
	}
	s.auditSystem(r, "settings.https", "self_signed", map[string]any{"names": cert.Names})
	writeJSON(w, http.StatusOK, s.webTLS.Info())
}

func (s *Server) handleHTTPSInstalled(w http.ResponseWriter, r *http.Request) {
	if !s.httpsManaged(w) {
		return
	}
	if err := s.webTLS.UseInstalled(r.Context()); err != nil {
		s.httpsError(w, "use installed certificate", err)
		return
	}
	s.auditSystem(r, "settings.https", "installed", nil)
	writeJSON(w, http.StatusOK, s.webTLS.Info())
}

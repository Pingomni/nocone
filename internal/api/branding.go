package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/db"
)

// handleBranding tells anyone, signed in or not, how this installation presents itself: the
// sign-in page needs it.
func (s *Server) handleBranding(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, branding.Current())
}

// handleBrandingLogo serves the installation's logo. It is an image someone uploaded, so it goes
// out with the type its bytes were checked to be, and as a download nothing can run.
func (s *Server) handleBrandingLogo(w http.ResponseWriter, r *http.Request) {
	data, kind, err := branding.Logo(r.Context(), s.dbPool())
	if err != nil {
		s.fail(w, "read logo", err)
		return
	}
	if len(data) == 0 || kind == "" {
		writeError(w, http.StatusNotFound, "No logo is set.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// The address carries the brand's version, so a stored copy is never out of date.
	h.Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (s *Server) handleSaveBranding(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		Accent     string `json:"accent"`
		LoginNote  string `json:"login_note"`
		SupportURL string `json:"support_url"`
		// Logo is a new image in base64. Empty keeps the stored one.
		Logo       string `json:"logo"`
		RemoveLogo bool   `json:"remove_logo"`
	}
	if !decodeLargeJSON(w, r, &req, 1<<20) {
		return
	}
	in := branding.Input{Name: req.Name, Accent: req.Accent, LoginNote: req.LoginNote, SupportURL: req.SupportURL, RemoveLogo: req.RemoveLogo}
	if req.Logo != "" {
		data, err := base64.StdEncoding.DecodeString(req.Logo)
		if err != nil || len(data) == 0 {
			writeError(w, http.StatusBadRequest, "The logo couldn't be read.")
			return
		}
		in.Logo = data
	}
	if err := branding.Save(r.Context(), s.dbPool(), in); err != nil {
		var invalid branding.Invalid
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, invalid.Error())
			return
		}
		s.fail(w, "save branding", err)
		return
	}
	user := userFrom(r.Context())
	now := branding.Current()
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "installation.branding", now.Name, clientOf(r).IP,
			map[string]any{"name": now.Name, "accent": now.Accent, "login_note": now.LoginNote, "support_url": now.SupportURL, "logo": now.HasLogo})
	})
	if err != nil {
		s.fail(w, "audit branding", err)
		return
	}
	writeJSON(w, http.StatusOK, now)
}

package api

import (
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/db"
)

// A user limited to some devices can have some of them as view only. Every change aimed at one
// device, whichever route makes it, passes through here: the device's own pages, and alerts and
// problems about it. Reading stays open; row-level security already decides what they can see.
var (
	devicePath  = regexp.MustCompile(`^/api/v1/devices/([0-9a-fA-F-]{36})(?:/|$)`)
	alertPath   = regexp.MustCompile(`^/api/v1/alerts/([0-9a-fA-F-]{36})/`)
	problemPath = regexp.MustCompile(`^/api/v1/problems/([0-9a-fA-F-]{36})/`)
)

func (s *Server) guardViewOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r.Context())
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions || !user.Scoped || len(user.ViewOnly) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		var query, id string
		if m := devicePath.FindStringSubmatch(r.URL.Path); m != nil {
			query, id = `SELECT $1::uuid`, m[1]
		} else if m := alertPath.FindStringSubmatch(r.URL.Path); m != nil {
			query, id = `SELECT device_id FROM alerts WHERE id = $1`, m[1]
		} else if m := problemPath.FindStringSubmatch(r.URL.Path); m != nil {
			query, id = `SELECT device_id FROM problems WHERE id = $1`, m[1]
		} else {
			next.ServeHTTP(w, r)
			return
		}
		groups, devices := user.FullAccess()
		full := true
		err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
			var deviceID *string
			if err := tx.QueryRow(r.Context(), `SELECT (`+query+`)::text`, id).Scan(&deviceID); err != nil || deviceID == nil {
				return nil // not about one device, or not visible: the route answers that
			}
			return tx.QueryRow(r.Context(), `
				SELECT COALESCE($1::uuid = ANY ($3::uuid[]), false)
				    OR EXISTS (SELECT 1 FROM device_group_members m WHERE m.device_id = $1::uuid AND m.group_id = ANY ($2::uuid[]))`,
				*deviceID, groups, devices).Scan(&full)
		})
		if err != nil {
			s.fail(w, "check device access", err)
			return
		}
		if !full {
			writeError(w, http.StatusForbidden, "You can view this device, but not change it.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/db"
	"github.com/Pingomni/nocone/internal/sources"
)

// UseSources gives the server the store of measures read from web APIs and Prometheus.
func (s *Server) UseSources(store *sources.Store) { s.sources = store }

func (s *Server) sourceRoutes(r chi.Router) {
	r.With(s.needSources).Get("/metric-sources", s.handleListSources)
	manage := r.With(s.needSources, requirePermission(auth.PermDevicesManage), requireUnscoped)
	manage.Post("/metric-sources", s.handleSaveSource)
	manage.Post("/metric-sources/try", s.handleTrySource)
	manage.With(validParam("sourceID")).Put("/metric-sources/{sourceID}", s.handleSaveSource)
	manage.With(validParam("sourceID")).Delete("/metric-sources/{sourceID}", s.handleDeleteSource)

	r.Get("/alert-variables", s.handleListVariables)
	rules := r.With(requirePermission(auth.PermAlertRules), requireUnscoped)
	rules.Post("/alert-variables", s.handleSaveVariable)
	rules.With(validParam("variableID")).Put("/alert-variables/{variableID}", s.handleSaveVariable)
	rules.With(validParam("variableID")).Delete("/alert-variables/{variableID}", s.handleDeleteVariable)
}

func (s *Server) needSources(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.sources == nil {
			writeError(w, http.StatusServiceUnavailable, "Custom metrics aren't available on this server.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) sourceError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.Is(err, sources.ErrNotFound):
		writeError(w, http.StatusNotFound, "That source doesn't exist.")
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.sources.List(r.Context(), userFrom(r.Context()).TenantID)
	if !s.sourceError(w, "list metric sources", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleSaveSource(w http.ResponseWriter, r *http.Request) {
	var in sources.Input
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.sources.Save(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "sourceID"), in)
	if !s.sourceError(w, "save metric source", err) {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handleTrySource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		sources.Input
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ID != "" && !uuidPattern.MatchString(req.ID) {
		writeError(w, http.StatusBadRequest, "That source doesn't exist.")
		return
	}
	readings, problems, err := s.sources.Try(r.Context(), userFrom(r.Context()).TenantID, req.ID, req.Input)
	var form auth.FormError
	switch {
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case err != nil:
		// Not reaching the address is an answer to show, not a failure of this server.
		writeJSON(w, http.StatusOK, map[string]any{"readings": []sources.Reading{}, "problems": []string{strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."}})
	default:
		if problems == nil {
			problems = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"readings": readings, "problems": problems})
	}
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	err := s.sources.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "sourceID"))
	if !s.sourceError(w, "delete metric source", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// AlertVariable is a default for {$NAME} in alert rule conditions.
type AlertVariable struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`
	// Devices is how many devices set their own value in a field of the same name.
	Devices int `json:"devices"`
}

var variableNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,39}$`)

func (s *Server) handleListVariables(w http.ResponseWriter, r *http.Request) {
	out := []AlertVariable{}
	err := db.InTenant(r.Context(), s.dbPool(), userFrom(r.Context()).TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT v.id::text, v.name, v.value, v.description,
				(SELECT count(*) FROM devices d JOIN device_fields f ON f.tenant_id = d.tenant_id AND lower(f.name) = lower(v.name)
				 WHERE COALESCE(d.custom->>f.id::text, '') <> '')
			FROM alert_variables v ORDER BY lower(v.name)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v AlertVariable
			if err := rows.Scan(&v.ID, &v.Name, &v.Value, &v.Description, &v.Devices); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	if err != nil {
		s.fail(w, "list alert variables", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSaveVariable(w http.ResponseWriter, r *http.Request) {
	var in AlertVariable
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimPrefix(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(in.Name), "{$"), "}"), "$")
	in.Value, in.Description = strings.TrimSpace(in.Value), strings.TrimSpace(in.Description)
	if !variableNamePattern.MatchString(in.Name) {
		writeError(w, http.StatusBadRequest, "A name starts with a letter and has only letters, digits, dots and underscores, such as CPU_HIGH.")
		return
	}
	if in.Value == "" || len(in.Value) > 200 || len(in.Description) > 300 {
		writeError(w, http.StatusBadRequest, "Give it a value of up to 200 characters.")
		return
	}
	in.Name = strings.ToUpper(in.Name)
	user := userFrom(r.Context())
	id := chi.URLParam(r, "variableID")
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var err error
		if id == "" {
			err = tx.QueryRow(r.Context(), `INSERT INTO alert_variables (tenant_id, name, value, description) VALUES ($1, $2, $3, $4) RETURNING id::text`, user.TenantID, in.Name, in.Value, in.Description).Scan(&id)
		} else {
			var tag interface{ RowsAffected() int64 }
			tag, err = tx.Exec(r.Context(), `UPDATE alert_variables SET name = $2, value = $3, description = $4 WHERE id = $1`, id, in.Name, in.Value, in.Description)
			if err == nil && tag.RowsAffected() == 0 {
				return sources.ErrNotFound
			}
		}
		if err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "alert_variable.save", in.Name, clientOf(r).IP, map[string]any{"value": in.Value})
	})
	switch {
	case err != nil && strings.Contains(err.Error(), "alert_variables_name"):
		writeError(w, http.StatusBadRequest, "There is already a variable with that name.")
	case errors.Is(err, sources.ErrNotFound):
		writeError(w, http.StatusNotFound, "That variable doesn't exist.")
	case err != nil:
		s.fail(w, "save alert variable", err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handleDeleteVariable(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	err := db.InTenant(r.Context(), s.dbPool(), user.TenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(r.Context(), `DELETE FROM alert_variables WHERE id = $1 RETURNING name`, chi.URLParam(r, "variableID")).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return sources.ErrNotFound
		}
		if err != nil {
			return err
		}
		return auth.Audit(r.Context(), tx, user.TenantID, user.ID, user.Username, "alert_variable.delete", name, clientOf(r).IP, nil)
	})
	if errors.Is(err, sources.ErrNotFound) {
		writeError(w, http.StatusNotFound, "That variable doesn't exist.")
		return
	}
	if err != nil {
		s.fail(w, "delete alert variable", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/alert"
	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/templates"
)

// UseTemplates gives the server the store of templates.
func (s *Server) UseTemplates(store *templates.Store) { s.templates = store }

func (s *Server) templateRoutes(r chi.Router) {
	r.With(s.needTemplates).Get("/templates", s.handleListTemplates)
	r.With(s.needTemplates).Get("/templates/examples", s.handleTemplateExamples)
	r.With(s.needTemplates, validParam("templateID")).Get("/templates/{templateID}", s.handleGetTemplate)
	r.With(s.needTemplates, validParam("templateID")).Get("/templates/{templateID}/export", s.handleExportTemplate)
	manage := r.With(s.needTemplates, requirePermission(auth.PermDevicesManage), requireUnscoped)
	manage.Post("/templates", s.handleSaveTemplate)
	manage.Post("/templates/import", s.handleImportTemplate)
	manage.With(validParam("templateID")).Put("/templates/{templateID}", s.handleSaveTemplate)
	manage.With(validParam("templateID")).Delete("/templates/{templateID}", s.handleDeleteTemplate)
}

func (s *Server) needTemplates(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.templates == nil {
			writeError(w, http.StatusServiceUnavailable, "Templates aren't available on this server.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) templateError(w http.ResponseWriter, what string, err error) bool {
	var form auth.FormError
	switch {
	case err == nil:
		return false
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	case errors.Is(err, templates.ErrNotFound):
		writeError(w, http.StatusNotFound, "That template doesn't exist.")
	default:
		s.fail(w, what, err)
	}
	return true
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := s.templates.List(r.Context(), userFrom(r.Context()).TenantID)
	if !s.templateError(w, "list templates", err) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Server) handleTemplateExamples(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, templates.Examples())
}

func (s *Server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	t, err := s.templates.Get(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "templateID"))
	if !s.templateError(w, "get template", err) {
		writeJSON(w, http.StatusOK, t)
	}
}

func (s *Server) handleSaveTemplate(w http.ResponseWriter, r *http.Request) {
	var t templates.Template
	if !decodeJSON(w, r, &t) {
		return
	}
	t.ID = chi.URLParam(r, "templateID")
	id, err := s.templates.Save(r.Context(), userFrom(r.Context()), clientOf(r).IP, t)
	if !s.templateError(w, "save template", err) {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
	}
}

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.templateError(w, "delete template", s.templates.Delete(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "templateID"))) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// fileRule is a rule as a template file holds it: what it checks, without where it reports.
type fileRule struct {
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	EntityType   string            `json:"entity_type"`
	Severity     string            `json:"severity"`
	ForSeconds   int               `json:"for_seconds"`
	Enabled      bool              `json:"enabled"`
	MatchAll     bool              `json:"match_all"`
	SendRecovery bool              `json:"send_recovery"`
	Conditions   []alert.Condition `json:"conditions"`
	Ruleset      alert.Ruleset     `json:"ruleset"`
	Message      string            `json:"message,omitempty"`
}

var unsafeFileName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (s *Server) handleExportTemplate(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	id := chi.URLParam(r, "templateID")
	all, err := s.alerts.Rules(r.Context(), user.TenantID)
	if s.templateError(w, "list template rules", err) {
		return
	}
	rules := []templates.FileRule{}
	for _, rule := range all {
		if rule.TemplateID != id {
			continue
		}
		raw, err := json.Marshal(fileRule{Name: rule.Name, Kind: rule.Kind, EntityType: rule.EntityType, Severity: rule.Severity, ForSeconds: rule.ForSeconds, Enabled: rule.Enabled,
			MatchAll: rule.MatchAll, SendRecovery: rule.SendRecovery, Conditions: rule.Conditions, Ruleset: rule.Ruleset, Message: rule.Message})
		if err != nil {
			s.fail(w, "export template rule", err)
			return
		}
		rules = append(rules, raw)
	}
	file, err := s.templates.Export(r.Context(), user.TenantID, id, rules)
	if s.templateError(w, "export template", err) {
		return
	}
	name := strings.Trim(unsafeFileName.ReplaceAllString(strings.ToLower(file.Name), "-"), "-")
	if name == "" {
		name = "template"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.nocone-template.json"`, name))
	writeJSON(w, http.StatusOK, file)
}

// handleImportTemplate creates a template from a file, or from one of the ready-made examples.
// Its rules are checked as rules before anything is created, and need permission to manage rules.
func (s *Server) handleImportTemplate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File    *templates.File `json:"file"`
		Example string          `json:"example"`
		Name    string          `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var file templates.File
	switch {
	case req.Example != "":
		f, err := templates.LoadExample(req.Example)
		if s.templateError(w, "load template example", err) {
			return
		}
		file = f
	case req.File != nil:
		file = *req.File
	default:
		writeError(w, http.StatusBadRequest, "Choose a template file or an example.")
		return
	}
	user := userFrom(r.Context())
	if len(file.Rules) > 0 && !user.Can(auth.PermAlertRules) {
		writeError(w, http.StatusForbidden, "This template has alert rules, and your role can't add rules.")
		return
	}
	rules := make([]alert.Rule, 0, len(file.Rules))
	for i, raw := range file.Rules {
		var rule alert.Rule
		if err := json.Unmarshal(raw, &rule); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Rule %d in the file can't be read.", i+1))
			return
		}
		if rule.Kind != "checker" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Rule %q isn't a rule a template can hold.", rule.Name))
			return
		}
		rule.ID, rule.ChannelIDs, rule.EscalationPolicyID, rule.EscalateAfter = "", nil, "", 0
		if err := rule.Validate(); err != nil {
			var form auth.FormError
			if errors.As(err, &form) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("Rule %q: %s", rule.Name, form.Error()))
				return
			}
			s.fail(w, "check template rule", err)
			return
		}
		rules = append(rules, rule)
	}
	id, err := s.templates.Import(r.Context(), user, clientOf(r).IP, file, req.Name)
	if s.templateError(w, "import template", err) {
		return
	}
	for _, rule := range rules {
		rule.TemplateID = id
		if err := s.alerts.CreateRule(r.Context(), user, clientOf(r).IP, rule); err != nil {
			// Leave nothing half made: the template goes, and its rules with it.
			_ = s.templates.Delete(r.Context(), user, clientOf(r).IP, id)
			alertError(w, "import template rule", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

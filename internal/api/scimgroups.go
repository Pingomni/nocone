package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

const scimGroupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"

var (
	scimGroupFilter = regexp.MustCompile(`(?i)^\s*displayName\s+eq\s+"([^"]*)"\s*$`)
	scimMemberPath  = regexp.MustCompile(`(?i)^\s*members\s*\[\s*value\s+eq\s+"([^"]*)"\s*\]\s*$`)
)

func excludesMembers(r *http.Request) bool {
	for _, name := range strings.Split(r.URL.Query().Get("excludedAttributes"), ",") {
		if strings.EqualFold(strings.TrimSpace(name), "members") {
			return true
		}
	}
	return false
}

func scimGroupResource(r *http.Request, g auth.ProvisionedGroup) map[string]any {
	out := map[string]any{
		"schemas":     []string{scimGroupSchema},
		"id":          g.ID,
		"displayName": g.DisplayName,
		"meta": map[string]any{
			"resourceType": "Group",
			"created":      g.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": g.UpdatedAt.UTC().Format(time.RFC3339),
			"location":     "/scim/v2/Groups/" + g.ID,
		},
	}
	if g.ExternalID != "" {
		out["externalId"] = g.ExternalID
	}
	if !excludesMembers(r) {
		members := make([]map[string]string, 0, len(g.Members))
		for _, id := range g.Members {
			members = append(members, map[string]string{"value": id, "$ref": "/scim/v2/Users/" + id})
		}
		out["members"] = members
	}
	return out
}

func scimGroupFailed(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, auth.ErrGroupNotFound):
		scimError(w, http.StatusNotFound, "", "No such group.")
	case errors.Is(err, auth.ErrGroupNameTaken):
		scimError(w, http.StatusConflict, "uniqueness", "That displayName is already in use.")
	case errors.As(err, &form):
		scimError(w, http.StatusBadRequest, "invalidValue", string(form))
	default:
		slog.Error(action, "error", err)
		scimError(w, http.StatusInternalServerError, "", "The request failed.")
	}
}

type scimMember struct {
	Value string `json:"value"`
}

type scimGroup struct {
	DisplayName string       `json:"displayName"`
	ExternalID  string       `json:"externalId"`
	Members     []scimMember `json:"members"`
}

// memberIDs checks the shape here, because a value that isn't an ID can't be looked up.
func memberIDs(members []scimMember) ([]string, bool) {
	out := make([]string, 0, len(members))
	for _, m := range members {
		if !uuidPattern.MatchString(m.Value) {
			return nil, false
		}
		out = append(out, m.Value)
	}
	return out, true
}

func (s *Server) handleSCIMGroupList(w http.ResponseWriter, r *http.Request) {
	name := ""
	if filter := r.URL.Query().Get("filter"); filter != "" {
		m := scimGroupFilter.FindStringSubmatch(filter)
		if m == nil {
			scimError(w, http.StatusBadRequest, "invalidFilter", `Only filters of the form displayName eq "name" are supported.`)
			return
		}
		name = m[1]
		if name == "" {
			scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 0, "startIndex": 1, "itemsPerPage": 0, "Resources": []any{}})
			return
		}
	}
	all, err := s.auth.ListProvisionedGroups(r.Context(), userFrom(r.Context()).TenantID, name)
	if err != nil {
		scimGroupFailed(w, "scim group list", err)
		return
	}
	start, count := 1, 100
	if v, err := strconv.Atoi(r.URL.Query().Get("startIndex")); err == nil && v > 1 {
		start = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil && v >= 0 && v <= 1000 {
		count = v
	}
	page := []map[string]any{}
	for i := start - 1; i < len(all) && len(page) < count; i++ {
		page = append(page, scimGroupResource(r, all[i]))
	}
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": len(all), "startIndex": start, "itemsPerPage": len(page), "Resources": page})
}

func (s *Server) handleSCIMGroupCreate(w http.ResponseWriter, r *http.Request) {
	var req scimGroup
	if !decodeSCIM(w, r, &req) {
		return
	}
	ids, ok := memberIDs(req.Members)
	if !ok {
		scimError(w, http.StatusBadRequest, "invalidValue", "A member's value must be a user's id.")
		return
	}
	g, err := s.auth.CreateProvisionedGroup(r.Context(), userFrom(r.Context()), clientOf(r).IP, req.DisplayName, req.ExternalID, ids)
	if err != nil {
		scimGroupFailed(w, "scim group create", err)
		return
	}
	scimJSON(w, http.StatusCreated, scimGroupResource(r, g))
}

func (s *Server) handleSCIMGroupGet(w http.ResponseWriter, r *http.Request) {
	g, err := s.auth.GetProvisionedGroup(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		scimGroupFailed(w, "scim group get", err)
		return
	}
	scimJSON(w, http.StatusOK, scimGroupResource(r, g))
}

func (s *Server) handleSCIMGroupReplace(w http.ResponseWriter, r *http.Request) {
	var req scimGroup
	if !decodeSCIM(w, r, &req) {
		return
	}
	ids, ok := memberIDs(req.Members)
	if !ok {
		scimError(w, http.StatusBadRequest, "invalidValue", "A member's value must be a user's id.")
		return
	}
	g, err := s.auth.UpdateProvisionedGroup(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id"), req.DisplayName, req.ExternalID, ids)
	if err != nil {
		scimGroupFailed(w, "scim group replace", err)
		return
	}
	scimJSON(w, http.StatusOK, scimGroupResource(r, g))
}

// applyGroupOp changes the working copy of a group, and reports a problem as a SCIM error's detail.
// Providers differ here: Entra removes with a list in value, and others with a filter in path.
func applyGroupOp(g *auth.ProvisionedGroup, op, path string, value json.RawMessage) string {
	kind := strings.ToLower(op)
	if kind != "add" && kind != "replace" && kind != "remove" {
		return "Only add, replace and remove operations are supported."
	}
	if m := scimMemberPath.FindStringSubmatch(path); m != nil {
		if kind != "remove" {
			return "Only remove can use a member filter."
		}
		removeMembers(g, []string{m[1]})
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(path)) {
	case "":
		if kind == "remove" {
			return "A remove needs a path."
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil {
			return "A patch without a path needs an object value."
		}
		for name, inner := range object {
			if problem := applyGroupOp(g, kind, name, inner); problem != "" {
				return problem
			}
		}
	case "displayname":
		if kind == "remove" {
			return "displayName is required."
		}
		if err := json.Unmarshal(value, &g.DisplayName); err != nil {
			return "displayName must be a string."
		}
	case "externalid":
		if kind == "remove" {
			g.ExternalID = ""
		} else if err := json.Unmarshal(value, &g.ExternalID); err != nil {
			return "externalId must be a string."
		}
	case "members":
		var members []scimMember
		if len(value) > 0 {
			if err := json.Unmarshal(value, &members); err != nil {
				return "members must be a list."
			}
		}
		ids, ok := memberIDs(members)
		if !ok {
			return "A member's value must be a user's id."
		}
		switch {
		case kind == "replace":
			g.Members = ids
		case kind == "add":
			g.Members = append(g.Members, ids...)
		case len(value) == 0:
			g.Members = nil
		default:
			removeMembers(g, ids)
		}
	case "id", "schemas", "meta":
		// Some providers echo these back. They can't be changed, so they're ignored.
	default:
		return "That attribute isn't supported."
	}
	return ""
}

func removeMembers(g *auth.ProvisionedGroup, ids []string) {
	kept := g.Members[:0:0]
	for _, id := range g.Members {
		found := false
		for _, gone := range ids {
			found = found || strings.EqualFold(id, gone)
		}
		if !found {
			kept = append(kept, id)
		}
	}
	g.Members = kept
}

func (s *Server) handleSCIMGroupPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if !decodeSCIM(w, r, &req) {
		return
	}
	admin := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	g, err := s.auth.GetProvisionedGroup(r.Context(), admin.TenantID, id)
	if err != nil {
		scimGroupFailed(w, "scim group patch", err)
		return
	}
	for _, op := range req.Operations {
		if problem := applyGroupOp(&g, op.Op, op.Path, op.Value); problem != "" {
			scimError(w, http.StatusBadRequest, "invalidValue", problem)
			return
		}
	}
	g, err = s.auth.UpdateProvisionedGroup(r.Context(), admin, clientOf(r).IP, id, g.DisplayName, g.ExternalID, g.Members)
	if err != nil {
		scimGroupFailed(w, "scim group patch", err)
		return
	}
	scimJSON(w, http.StatusOK, scimGroupResource(r, g))
}

func (s *Server) handleSCIMGroupDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteProvisionedGroup(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id")); err != nil {
		scimGroupFailed(w, "scim group delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

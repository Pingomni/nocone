package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
)

const (
	scimUserSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimMaxBody     = 1 << 20
)

// mountSCIM serves user provisioning (RFC 7643, 7644) for identity providers. It only takes an
// administrator's API token, never a browser session, and only touches accounts it created.
func (s *Server) mountSCIM(r chi.Router) {
	r.Route("/scim/v2", func(r chi.Router) {
		r.Use(s.limits.middleware, s.requireAuth, requireSCIMToken)
		r.Get("/ServiceProviderConfig", handleSCIMConfig)
		r.Get("/ResourceTypes", handleSCIMResourceTypes)
		r.Get("/Schemas", handleSCIMSchemas)
		r.Get("/Users", s.handleSCIMList)
		r.Post("/Users", s.handleSCIMCreate)
		r.Route("/Users/{id}", func(r chi.Router) {
			r.Use(validParam("id"))
			r.Get("/", s.handleSCIMGet)
			r.Put("/", s.handleSCIMReplace)
			r.Patch("/", s.handleSCIMPatch)
			r.Delete("/", s.handleSCIMDelete)
		})
		r.Get("/Groups", s.handleSCIMGroupList)
		r.Post("/Groups", s.handleSCIMGroupCreate)
		r.Route("/Groups/{id}", func(r chi.Router) {
			r.Use(validParam("id"))
			r.Get("/", s.handleSCIMGroupGet)
			r.Put("/", s.handleSCIMGroupReplace)
			r.Patch("/", s.handleSCIMGroupPatch)
			r.Delete("/", s.handleSCIMGroupDelete)
		})
	})
}

func scimJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Debug("write scim response", "error", err)
	}
}

func scimError(w http.ResponseWriter, status int, scimType, detail string) {
	body := map[string]any{"schemas": []string{scimErrorSchema}, "status": strconv.Itoa(status), "detail": detail}
	if scimType != "" {
		body["scimType"] = scimType
	}
	scimJSON(w, status, body)
}

func requireSCIMToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r.Context())
		switch {
		case !user.ViaToken:
			scimError(w, http.StatusUnauthorized, "", "SCIM needs an API token.")
		case user.Role != "admin":
			// Read-only tokens act with the viewer role, so they stop here too.
			scimError(w, http.StatusForbidden, "", "SCIM needs an administrator's token that can write.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func scimResource(r *http.Request, u auth.ProvisionedUser) map[string]any {
	return map[string]any{
		"schemas":     []string{scimUserSchema},
		"id":          u.ID,
		"userName":    u.Username,
		"displayName": u.DisplayName,
		"active":      u.Active,
		"roles":       []map[string]any{{"value": u.Role, "primary": true}},
		"meta": map[string]any{
			"resourceType": "User",
			"created":      u.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": u.UpdatedAt.UTC().Format(time.RFC3339),
			"location":     "/scim/v2/Users/" + u.ID,
		},
	}
}

func handleSCIMConfig(w http.ResponseWriter, _ *http.Request) {
	off := map[string]bool{"supported": false}
	scimJSON(w, http.StatusOK, map[string]any{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 1000},
		"changePassword": off, "sort": off, "etag": off,
		"authenticationSchemes": []map[string]string{{"type": "oauthbearertoken", "name": "API token", "description": "An administrator's " + branding.Name() + " API token"}},
	})
}

func handleSCIMResourceTypes(w http.ResponseWriter, _ *http.Request) {
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 2, "Resources": []map[string]any{
		{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "User", "name": "User", "endpoint": "/Users", "schema": scimUserSchema},
		{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "Group", "name": "Group", "endpoint": "/Groups", "schema": scimGroupSchema},
	}})
}

func handleSCIMSchemas(w http.ResponseWriter, _ *http.Request) {
	attr := func(name, kind string, required bool) map[string]any {
		return map[string]any{"name": name, "type": kind, "multiValued": false, "required": required, "caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "none"}
	}
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 2, "Resources": []map[string]any{
		{"id": scimUserSchema, "name": "User", "attributes": []map[string]any{attr("userName", "string", true), attr("displayName", "string", false), attr("active", "boolean", false)}},
		{"id": scimGroupSchema, "name": "Group", "attributes": []map[string]any{attr("displayName", "string", true), attr("externalId", "string", false), attr("members", "complex", false)}},
	}})
}

var scimUserFilter = regexp.MustCompile(`(?i)^\s*userName\s+eq\s+"([^"]*)"\s*$`)

func (s *Server) handleSCIMList(w http.ResponseWriter, r *http.Request) {
	username := ""
	if filter := r.URL.Query().Get("filter"); filter != "" {
		m := scimUserFilter.FindStringSubmatch(filter)
		if m == nil {
			scimError(w, http.StatusBadRequest, "invalidFilter", `Only filters of the form userName eq "name" are supported.`)
			return
		}
		username = m[1]
		if username == "" {
			scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": 0, "startIndex": 1, "itemsPerPage": 0, "Resources": []any{}})
			return
		}
	}
	all, err := s.auth.ListProvisioned(r.Context(), userFrom(r.Context()).TenantID, username)
	if err != nil {
		slog.Error("scim list", "error", err)
		scimError(w, http.StatusInternalServerError, "", "Couldn't list users.")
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
		page = append(page, scimResource(r, all[i]))
	}
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": len(all), "startIndex": start, "itemsPerPage": len(page), "Resources": page})
}

type scimUser struct {
	UserName    string `json:"userName"`
	DisplayName string `json:"displayName"`
	Name        struct {
		Formatted  string `json:"formatted"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
	Active *bool `json:"active"`
	Roles  []struct {
		Value string `json:"value"`
	} `json:"roles"`
}

func (u scimUser) display() string {
	switch {
	case u.DisplayName != "":
		return u.DisplayName
	case u.Name.Formatted != "":
		return u.Name.Formatted
	}
	return strings.TrimSpace(u.Name.GivenName + " " + u.Name.FamilyName)
}

// role picks the known role that was given, so providers can send other values without harm.
func (u scimUser) role(fallback string) string {
	for _, r := range u.Roles {
		if v := strings.ToLower(r.Value); v == "admin" || v == "operator" || v == "viewer" {
			return v
		}
	}
	return fallback
}

// Providers add attributes of their own, so unknown ones are ignored here, unlike in the main API.
func decodeSCIM(w http.ResponseWriter, r *http.Request, dst any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, scimMaxBody))
	if err == nil {
		err = json.Unmarshal(data, dst)
	}
	if err != nil {
		scimError(w, http.StatusBadRequest, "invalidSyntax", "The request body isn't valid JSON.")
		return false
	}
	return true
}

func scimFailed(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		scimError(w, http.StatusNotFound, "", "No such user.")
	case errors.Is(err, auth.ErrUsernameTaken):
		scimError(w, http.StatusConflict, "uniqueness", "That userName is already in use.")
	case errors.As(err, &form):
		scimError(w, http.StatusBadRequest, "invalidValue", string(form))
	default:
		slog.Error(action, "error", err)
		scimError(w, http.StatusInternalServerError, "", "The request failed.")
	}
}

func (s *Server) handleSCIMCreate(w http.ResponseWriter, r *http.Request) {
	var req scimUser
	if !decodeSCIM(w, r, &req) {
		return
	}
	active := req.Active == nil || *req.Active
	created, err := s.auth.CreateProvisioned(r.Context(), userFrom(r.Context()), clientOf(r).IP, req.UserName, req.display(), req.role("viewer"), active)
	if err != nil {
		scimFailed(w, "scim create", err)
		return
	}
	scimJSON(w, http.StatusCreated, scimResource(r, created))
}

func (s *Server) handleSCIMGet(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.GetProvisioned(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "id"))
	if err != nil {
		scimFailed(w, "scim get", err)
		return
	}
	scimJSON(w, http.StatusOK, scimResource(r, u))
}

func (s *Server) handleSCIMReplace(w http.ResponseWriter, r *http.Request) {
	var req scimUser
	if !decodeSCIM(w, r, &req) {
		return
	}
	admin := userFrom(r.Context())
	id := chi.URLParam(r, "id")
	current, err := s.auth.GetProvisioned(r.Context(), admin.TenantID, id)
	if err != nil {
		scimFailed(w, "scim replace", err)
		return
	}
	active := current.Active
	if req.Active != nil {
		active = *req.Active
	}
	updated, err := s.auth.UpdateProvisioned(r.Context(), admin, clientOf(r).IP, id, req.display(), req.role(current.Role), active)
	if err != nil {
		scimFailed(w, "scim replace", err)
		return
	}
	scimJSON(w, http.StatusOK, scimResource(r, updated))
}

func (s *Server) handleSCIMPatch(w http.ResponseWriter, r *http.Request) {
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
	current, err := s.auth.GetProvisioned(r.Context(), admin.TenantID, id)
	if err != nil {
		scimFailed(w, "scim patch", err)
		return
	}
	name, role, active := current.DisplayName, current.Role, current.Active
	for _, op := range req.Operations {
		if kind := strings.ToLower(op.Op); kind != "replace" && kind != "add" {
			scimError(w, http.StatusBadRequest, "invalidValue", "Only add and replace operations are supported.")
			return
		}
		// Some providers put the attribute in path, others in the value object.
		values := map[string]json.RawMessage{}
		if op.Path != "" {
			values[strings.ToLower(op.Path)] = op.Value
		} else {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(op.Value, &object); err != nil {
				scimError(w, http.StatusBadRequest, "invalidSyntax", "A patch without a path needs an object value.")
				return
			}
			for key, value := range object {
				values[strings.ToLower(key)] = value
			}
		}
		for key, value := range values {
			switch key {
			case "active":
				// Entra ID has been known to send this as the string "True".
				text := strings.ToLower(strings.Trim(string(value), `"`))
				if text != "true" && text != "false" {
					scimError(w, http.StatusBadRequest, "invalidValue", "active must be true or false.")
					return
				}
				active = text == "true"
			case "displayname":
				if err := json.Unmarshal(value, &name); err != nil {
					scimError(w, http.StatusBadRequest, "invalidValue", "displayName must be a string.")
					return
				}
			case "roles":
				var u scimUser
				if err := json.Unmarshal(append(append([]byte(`{"roles":`), value...), '}'), &u); err != nil {
					scimError(w, http.StatusBadRequest, "invalidValue", "roles must be a list.")
					return
				}
				role = u.role(role)
			}
		}
	}
	updated, err := s.auth.UpdateProvisioned(r.Context(), admin, clientOf(r).IP, id, name, role, active)
	if err != nil {
		scimFailed(w, "scim patch", err)
		return
	}
	scimJSON(w, http.StatusOK, scimResource(r, updated))
}

func (s *Server) handleSCIMDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteProvisioned(r.Context(), userFrom(r.Context()), clientOf(r).IP, chi.URLParam(r, "id")); err != nil {
		scimFailed(w, "scim delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

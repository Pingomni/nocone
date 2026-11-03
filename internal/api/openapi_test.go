package api

import (
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"gopkg.in/yaml.v3"
)

// TestOpenAPIMatchesTheRoutes fails when a route is added without documenting it, or a documented
// one no longer exists. The spec is written by hand, so this is what stops them drifting apart.
func TestOpenAPIMatchesTheRoutes(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	param := regexp.MustCompile(`\{[^}]*\}`)
	normal := func(path string) string {
		path = param.ReplaceAllString(path, "{}")
		if len(path) > 1 {
			path = strings.TrimSuffix(path, "/")
		}
		return path
	}
	documented := map[string]bool{}
	for path, item := range spec.Paths {
		for method := range item {
			switch method {
			case "get", "post", "put", "patch", "delete":
				documented[strings.ToUpper(method)+" "+normal(path)] = true
			}
		}
	}
	srv := testServer(t)
	router, ok := srv.Config.Handler.(chi.Routes)
	if !ok {
		t.Fatalf("the handler is a %T, which can't be walked", srv.Config.Handler)
	}
	routed := map[string]bool{}
	err = chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if rest, found := strings.CutPrefix(route, "/api/v1"); found && rest != "" {
			routed[method+" "+normal(rest)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var missing, stale []string
	for key := range routed {
		if !documented[key] {
			missing = append(missing, key)
		}
	}
	for key := range documented {
		if !routed[key] {
			stale = append(stale, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("routes missing from docs/openapi.yaml:\n  %s", strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("documented routes that don't exist:\n  %s", strings.Join(stale, "\n  "))
	}
}

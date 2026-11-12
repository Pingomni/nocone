package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestManifestMakesTheAppInstallable(t *testing.T) {
	rec := httptest.NewRecorder()
	writeManifest(rec)
	if got := rec.Header().Get("Content-Type"); got != "application/manifest+json" {
		t.Fatalf("content type = %q", got)
	}
	var m struct {
		Name     string `json:"name"`
		StartURL string `json:"start_url"`
		Display  string `json:"display"`
		Icons    []struct{ Src, Sizes, Purpose string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	// Browsers offer the install only with a name, a start address, a window mode and a large icon.
	large := false
	for _, icon := range m.Icons {
		large = large || icon.Sizes == "512x512"
	}
	if m.Name == "" || m.StartURL != "/" || m.Display != "standalone" || !large {
		t.Fatalf("manifest = %s", rec.Body.String())
	}
}

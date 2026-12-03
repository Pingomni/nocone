package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/branding"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInstallationBranding(t *testing.T) {
	var pool *pgxpool.Pool
	srv := testServerWith(t, func(_ *Server, p *pgxpool.Pool) { pool = p })
	ctx := context.Background()
	base := srv.URL + "/api/v1"
	reset := func() { _ = branding.Save(ctx, pool, branding.Input{RemoveLogo: true}) }
	reset()
	t.Cleanup(reset)

	// Anyone can read it, signed in or not: the sign-in page needs it.
	status, body := call(t, http.MethodGet, base+"/branding", "", nil)
	if status != http.StatusOK || !strings.Contains(body, `"name":"NOCOne"`) || !strings.Contains(body, `"custom":false`) {
		t.Fatalf("default brand %d %s", status, body)
	}
	if status, _ := call(t, http.MethodGet, base+"/branding/logo", "", nil); status != http.StatusNotFound {
		t.Fatalf("logo before one is set: %d", status)
	}

	// Only an installation administrator changes it: not a tenant's administrator, and not signed out.
	admin := signIn(t, srv.URL, "admin", "correct horse battery")
	change := `{"name":"Example NMS","accent":"#1d4ed8","login_note":"Staff only.","support_url":"https://support.example.com"}`
	if status, _ := call(t, http.MethodPut, base+"/platform/branding", change, nil); status != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", status)
	}
	if status, _ := call(t, http.MethodPut, base+"/platform/branding", change, admin); status != http.StatusForbidden {
		t.Fatalf("a tenant administrator changed the brand: %d", status)
	}
	if err := auth.SetPlatformAdmin(ctx, pool, "admin", true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auth.SetPlatformAdmin(ctx, pool, "admin", false) })
	admin = signIn(t, srv.URL, "admin", "correct horse battery")

	logo := tinyPNG(t)
	for name, bad := range map[string]string{
		"markup in the name":   `{"name":"<script>alert(1)</script>"}`,
		"a line break":         `{"name":"Example\r\nBcc: x"}`,
		"a long name":          `{"name":"` + strings.Repeat("a", 41) + `"}`,
		"not a colour":         `{"accent":"red"}`,
		"a script link":        `{"support_url":"javascript:alert(1)"}`,
		"a plain http link":    `{"support_url":"http://support.example.com"}`,
		"an SVG logo":          `{"logo":"` + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)) + `"}`,
		"a page as a logo":     `{"logo":"` + base64.StdEncoding.EncodeToString([]byte(`<!doctype html><script>alert(1)</script>`)) + `"}`,
		"a logo that's no b64": `{"logo":"%%%"}`,
	} {
		if status, body := call(t, http.MethodPut, base+"/platform/branding", bad, admin); status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	big := `{"logo":"` + base64.StdEncoding.EncodeToString(append(append([]byte{}, logo...), make([]byte, branding.MaxLogoBytes)...)) + `"}`
	if status, _ := call(t, http.MethodPut, base+"/platform/branding", big, admin); status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge {
		t.Errorf("a logo over the limit: %d", status)
	}

	withLogo := strings.TrimSuffix(change, "}") + `,"logo":"` + base64.StdEncoding.EncodeToString(logo) + `"}`
	if status, body := call(t, http.MethodPut, base+"/platform/branding", withLogo, admin); status != http.StatusOK {
		t.Fatalf("save %d %s", status, body)
	}
	var got branding.Brand
	_, body = call(t, http.MethodGet, base+"/branding", "", nil)
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Example NMS" || !got.Custom || got.Accent != "#1D4ED8" || got.LoginNote != "Staff only." || got.SupportURL != "https://support.example.com" || !got.HasLogo || got.Version == 0 {
		t.Fatalf("brand %+v", got)
	}
	res, err := http.Get(base + "/branding/logo")
	if err != nil {
		t.Fatal(err)
	}
	served, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") || !bytes.Equal(served, logo) {
		t.Fatalf("logo %d %v", res.StatusCode, res.Header)
	}
	// The name is used where the product names itself.
	if branding.Name() != "Example NMS" {
		t.Fatalf("name %q", branding.Name())
	}

	// A change that sends no logo keeps it; removing it and emptying the rest goes back to the default.
	if status, _ := call(t, http.MethodPut, base+"/platform/branding", `{"name":"Example NMS"}`, admin); status != http.StatusOK {
		t.Fatal("second save")
	}
	if !branding.Current().HasLogo || branding.Current().Accent != "" {
		t.Fatalf("after a change without a logo: %+v", branding.Current())
	}
	if status, _ := call(t, http.MethodPut, base+"/platform/branding", `{"remove_logo":true}`, admin); status != http.StatusOK {
		t.Fatal("reset")
	}
	if now := branding.Current(); now.Name != "NOCOne" || now.Custom || now.HasLogo {
		t.Fatalf("after reset: %+v", now)
	}
}

func TestBrandPage(t *testing.T) {
	page := []byte(`<title>NOCOne</title><link rel="manifest" href="/manifest.webmanifest" /><link rel="apple-touch-icon" href="/icons/apple-touch-icon.png" /><link rel="icon" href="data:image/svg+xml,%3Csvg%3E" />`)
	if got := string(brandPage(page, branding.Brand{Name: branding.DefaultName})); got != string(page) {
		t.Errorf("the default brand changed the page: %s", got)
	}
	got := string(brandPage(page, branding.Brand{Name: "A & B", Custom: true, HasLogo: true, Version: 7}))
	for _, want := range []string{"<title>A &amp; B</title>", `<link rel="icon" href="/api/v1/branding/logo?v=7" />`, `<link rel="apple-touch-icon" href="/api/v1/branding/logo?v=7" />`, `<link rel="manifest" href="/manifest.webmanifest" />`} {
		if !strings.Contains(got, want) {
			t.Errorf("page lacks %s: %s", want, got)
		}
	}
	if strings.Contains(got, "data:image/svg") {
		t.Error("the product's icon is still in the page")
	}
}

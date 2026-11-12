package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyThePackageTheKeySignedForThatVersionVerifies(t *testing.T) {
	private, public, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pkg := filepath.Join(dir, "nocone_1.2.3_amd64.deb")
	if err := os.WriteFile(pkg, []byte("the package"), 0o600); err != nil {
		t.Fatal(err)
	}
	sig, err := Sign(private, "1.2.3", pkg)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(public, "1.2.3", pkg, sig+"\n"); err != nil {
		t.Fatalf("a genuine package: %v", err)
	}
	// A genuine older package must not pass as a newer version.
	if err := Verify(public, "1.2.4", pkg, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("another version: %v", err)
	}
	if err := os.WriteFile(pkg, []byte("the package, changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(public, "1.2.3", pkg, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a changed package: %v", err)
	}
	_, other, _ := NewKey()
	_ = os.WriteFile(pkg, []byte("the package"), 0o600)
	if err := Verify(other, "1.2.3", pkg, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("another key: %v", err)
	}
	for _, bad := range []string{"", "not base64!", "AAAA"} {
		if err := Verify(public, "1.2.3", pkg, bad); err == nil {
			t.Fatalf("signature %q was accepted", bad)
		}
	}
	if got, _ := PublicOf(private); got != public {
		t.Fatal("the public half doesn't match")
	}
	// The key this build trusts is a real key.
	if err := Verify(ReleaseKey, "1.2.3", pkg, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("the built-in release key: %v", err)
	}
}

func TestVersionsCompareByNumber(t *testing.T) {
	for _, bad := range []string{"", "dev", "1.2", "1.2.3.4", "1.2.x", "01.2.3", "1.2.-3", "1.2.3-rc1"} {
		if _, ok := ParseVersion(bad); ok {
			t.Errorf("%q was read as a version", bad)
		}
	}
	a, _ := ParseVersion("v0.1.10")
	b, _ := ParseVersion("0.1.9")
	if !a.Newer(b) || b.Newer(a) || a.Newer(a) || a.String() != "0.1.10" {
		t.Fatal("0.1.10 should be newer than 0.1.9")
	}
}

func fakeGitHub(t *testing.T, latest string, withSignature bool) (*httptest.Server, *int) {
	t.Helper()
	calls := 0
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusNotFound) // what GitHub says about a private repository
			return
		}
		switch r.URL.Path {
		case "/repos/acme/noc/releases/latest", "/repos/acme/noc/releases/tags/v" + latest:
			assets := []Asset{{Name: PackageName(latest), URL: server.URL + "/asset/1", Size: 11}}
			if withSignature {
				assets = append(assets, Asset{Name: PackageName(latest) + ".sig", URL: server.URL + "/asset/2", Size: 3})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v" + latest, "name": "Release " + latest, "body": "What changed", "html_url": "https://github.com/acme/noc/releases/v" + latest, "published_at": "2026-11-12T10:00:00Z", "assets": assets})
		case "/asset/1":
			_, _ = w.Write([]byte("the package"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func TestCheckerOffersOnlyANewerSignedRelease(t *testing.T) {
	RequestDir, StatusDir, HelperUnit = t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "unit")
	_ = os.WriteFile(HelperUnit, nil, 0o644)
	server, calls := fakeGitHub(t, "0.2.0", true)
	source := Source{API: server.URL, Repo: "acme/noc", Token: "secret-token", HTTP: server.Client()}
	ctx := context.Background()

	older := &Checker{current: "0.1.9", source: source}
	info := older.Info(ctx, false)
	if !info.Available || info.Latest == nil || info.Latest.Version != "0.2.0" || info.Latest.Notes != "What changed" || !info.CanUpdate || info.CheckError != "" {
		t.Fatalf("info = %+v", info)
	}
	// The answer is remembered: looking at the page again doesn't ask GitHub again.
	before := *calls
	older.Info(ctx, false)
	if *calls != before {
		t.Fatal("GitHub was asked again for a fresh answer")
	}
	older.Info(ctx, true)
	if *calls == before {
		t.Fatal("a forced check didn't ask GitHub")
	}

	for current, want := range map[string]bool{"0.2.0": false, "0.3.0": false, "0.1.117": true, "dev": true} {
		if got := (&Checker{current: current, source: source}).Info(ctx, false).Available; got != want {
			t.Errorf("installed %s: available = %v, want %v", current, got, want)
		}
	}

	// A release without its signature can't be installed, and isn't offered.
	unsigned, _ := fakeGitHub(t, "0.2.0", false)
	noSig := &Checker{current: "0.1.9", source: Source{API: unsigned.URL, Repo: "acme/noc", Token: "secret-token", HTTP: unsigned.Client()}}
	if info := noSig.Info(ctx, false); info.Available || info.Latest == nil || info.Latest.Installable {
		t.Fatalf("an unsigned release: %+v", info)
	}
	if _, err := noSig.Request(ctx, "admin"); err == nil {
		t.Fatal("an unsigned release was requested")
	}

	// A private repository without its token says so, rather than pretending nothing was released.
	private := &Checker{current: "0.1.9", source: Source{API: server.URL, Repo: "acme/noc", HTTP: server.Client()}}
	if info := private.Info(ctx, false); info.Available || !strings.Contains(info.CheckError, "NOCONE_UPDATE_TOKEN") {
		t.Fatalf("no token: %+v", info)
	}

	// Asking for the update leaves a request for the helper, naming only the version.
	version, err := older.Request(ctx, "admin")
	if err != nil || version != "0.2.0" || !Pending() {
		t.Fatalf("request: %q, %v", version, err)
	}
	if _, err := older.Request(ctx, "admin"); err == nil {
		t.Fatal("a second request was accepted while one waits")
	}
	req, err := takeRequest()
	if err != nil || req.Version != "0.2.0" || req.By != "admin" || Pending() {
		t.Fatalf("the helper read %+v, %v", req, err)
	}
}

func TestTheHelperRefusesARequestThatIsNotAPlainFile(t *testing.T) {
	RequestDir = t.TempDir()
	secret := filepath.Join(t.TempDir(), "shadow")
	_ = os.WriteFile(secret, []byte(`{"version":"9.9.9"}`), 0o600)
	// Whoever took over the service could point the request at another file.
	if err := os.Symlink(secret, requestPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := takeRequest(); err == nil {
		t.Fatal("a symbolic link was followed")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatal("the file the link pointed at was removed")
	}
	for _, body := range []string{`{"version":"1.2.3; rm -rf /"}`, `{"version":"../../etc"}`, `not json`, strings.Repeat("x", 2000)} {
		_ = os.WriteFile(requestPath(), []byte(body), 0o600)
		if req, err := takeRequest(); err == nil {
			t.Fatalf("request %q was accepted as %+v", body, req)
		}
		if Pending() {
			t.Fatal("a bad request was left to be tried again")
		}
	}
}

func TestSourceSettingsAreChecked(t *testing.T) {
	ok := Source{API: DefaultAPI, Repo: DefaultRepo}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Source{
		{API: DefaultAPI, Repo: "no-slash"},
		{API: DefaultAPI, Repo: "a/b/c"},
		{API: DefaultAPI, Repo: "../x/y"},
		{API: "http://github.example.com", Repo: "a/b"},
		{API: "https://user:pass@github.example.com", Repo: "a/b"},
		{API: "file:///etc", Repo: "a/b"},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	// A release can't send the download to another host.
	s := Source{API: "https://api.github.com", Repo: "a/b", HTTP: http.DefaultClient}
	if err := s.download(context.Background(), Asset{Name: "x", URL: "https://evil.example/x", Size: 1}, filepath.Join(t.TempDir(), "x"), 10); err == nil {
		t.Fatal("a download from another host was allowed")
	}
}

// The installer checks a package the same way an installation does before it updates itself, so
// it must trust the same key. A key changed in one place and not the other would lock people out.
func TestInstallerTrustsTheSameReleaseKey(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `:-`+ReleaseKey+`}"`) {
		t.Fatal("install.sh doesn't carry this build's release key")
	}
}

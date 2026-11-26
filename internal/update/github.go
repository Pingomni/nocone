package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// DefaultRepo is where releases are published unless the installation says otherwise.
const DefaultRepo = "Pingomni/nocone-releases"

// DefaultAPI is GitHub's own API. A GitHub Enterprise server has its own address.
const DefaultAPI = "https://api.github.com"

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// ErrNoRelease means the repository has published nothing that can be installed.
var ErrNoRelease = errors.New("no release has been published yet")

// Source is where releases come from.
type Source struct {
	API  string
	Repo string
	// Token is needed only when the repository is private.
	Token string
	HTTP  *http.Client
}

// Check reports what is wrong with a source's settings, in words.
func (s Source) Check() error {
	if !repoName.MatchString(s.Repo) {
		return fmt.Errorf("NOCONE_UPDATE_REPO must be a GitHub repository as owner/name, not %q", s.Repo)
	}
	u, err := url.Parse(s.API)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("NOCONE_UPDATE_API isn't a web address")
	}
	// A token and a package to run as root travel here, so it is HTTPS. The one exception is this
	// machine itself, for trying a release before it is published.
	loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return errors.New("NOCONE_UPDATE_API must start with https://")
	}
	return nil
}

// Asset is one file attached to a release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// Release is one published version.
type Release struct {
	Version     string    `json:"version"`
	Name        string    `json:"name"`
	Notes       string    `json:"notes"`
	PublishedAt time.Time `json:"published_at"`
	Page        string    `json:"page"`
	// Installable is false when the release lacks the package or its signature for this system.
	Installable bool    `json:"installable"`
	Assets      []Asset `json:"-"`
}

// PackageName is the file a release must carry for this system.
func PackageName(version string) string { return "nocone_" + version + "_amd64.deb" }

func (r Release) asset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

func (s Source) get(ctx context.Context, address, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "nocone-update")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	res, err := s.HTTP.Do(req)
	if err != nil {
		// The reason helps whoever has to fix it: a blocked address, a name that doesn't resolve, a
		// timeout. The address itself is left out, though it carries nothing secret.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		return nil, fmt.Errorf("GitHub couldn't be reached (%s); check this server's internet access", clip(err.Error(), 160))
	}
	return res, nil
}

func (s Source) release(ctx context.Context, path string) (Release, error) {
	var out Release
	if err := s.Check(); err != nil {
		return out, err
	}
	res, err := s.get(ctx, strings.TrimRight(s.API, "/")+"/repos/"+s.Repo+path, "application/vnd.github+json")
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		if s.Token == "" {
			return out, fmt.Errorf("%w in %s, or the repository is private and needs NOCONE_UPDATE_TOKEN", ErrNoRelease, s.Repo)
		}
		return out, fmt.Errorf("%w in %s", ErrNoRelease, s.Repo)
	case res.StatusCode == http.StatusUnauthorized:
		return out, errors.New("GitHub refused the token in NOCONE_UPDATE_TOKEN")
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests:
		return out, errors.New("GitHub is limiting requests from this server; try again in an hour, or set NOCONE_UPDATE_TOKEN")
	case res.StatusCode != http.StatusOK:
		return out, fmt.Errorf("GitHub answered with an error (%d)", res.StatusCode)
	}
	var body struct {
		TagName     string    `json:"tag_name"`
		Name        string    `json:"name"`
		Body        string    `json:"body"`
		HTMLURL     string    `json:"html_url"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		Assets      []Asset   `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&body); err != nil {
		return out, errors.New("GitHub's answer couldn't be read")
	}
	version, ok := ParseVersion(body.TagName)
	if !ok || body.Draft {
		return out, fmt.Errorf("%w: the latest one isn't numbered like v1.2.3", ErrNoRelease)
	}
	out = Release{Version: version.String(), Name: body.Name, Notes: clip(body.Body, 20000), PublishedAt: body.PublishedAt, Page: body.HTMLURL, Assets: body.Assets}
	_, hasPackage := out.asset(PackageName(out.Version))
	_, hasSignature := out.asset(PackageName(out.Version) + ".sig")
	out.Installable = hasPackage && hasSignature
	return out, nil
}

// Latest returns the newest full release.
func (s Source) Latest(ctx context.Context) (Release, error) {
	return s.release(ctx, "/releases/latest")
}

// Tagged returns the release of one version.
func (s Source) Tagged(ctx context.Context, version string) (Release, error) {
	return s.release(ctx, "/releases/tags/v"+version)
}

// download saves an asset to a file, refusing one larger than limit.
func (s Source) download(ctx context.Context, asset Asset, path string, limit int64) error {
	// An asset's address must be on the API it was listed by, so a release can't point elsewhere.
	base, err := url.Parse(s.API)
	if err != nil {
		return err
	}
	at, err := url.Parse(asset.URL)
	if err != nil || at.Scheme != base.Scheme || at.Host != base.Host {
		return errors.New("the release names a file that isn't on GitHub")
	}
	if asset.Size > limit {
		return fmt.Errorf("%s is larger than expected", asset.Name)
	}
	res, err := s.get(ctx, asset.URL, "application/octet-stream")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s couldn't be downloaded (%d)", asset.Name, res.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(res.Body, limit+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("%s couldn't be downloaded completely", asset.Name)
	}
	if n > limit {
		return fmt.Errorf("%s is larger than expected", asset.Name)
	}
	return nil
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

package update

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Info is everything the settings page shows about updates.
type Info struct {
	Current string `json:"current"`
	// Repo is where releases come from, for people to read.
	Repo   string   `json:"repo"`
	Latest *Release `json:"latest"`
	// Available is true when Latest is newer than what is installed and can be installed.
	Available  bool       `json:"available"`
	CheckedAt  *time.Time `json:"checked_at"`
	CheckError string     `json:"check_error,omitempty"`
	// CanUpdate is false where the helper isn't installed, such as a container.
	CanUpdate bool `json:"can_update"`
	// Pending is true while a request waits for the helper to start.
	Pending bool    `json:"pending"`
	Status  *Status `json:"status"`
}

// Checker looks for new releases, and remembers the answer so GitHub isn't asked on every page view.
type Checker struct {
	current string
	source  Source

	mu        sync.Mutex
	latest    *Release
	checkedAt time.Time
	checkErr  string
}

// NewChecker creates a checker for an installation at the given version.
func NewChecker(current string, client *http.Client) *Checker {
	return &Checker{current: current, source: SourceFromEnv(client)}
}

const (
	freshFor = 6 * time.Hour
	retryIn  = 10 * time.Minute
	stuckIn  = 20 * time.Minute
)

// Info returns how things stand, asking GitHub again when the last answer is old or force is set.
func (c *Checker) Info(ctx context.Context, force bool) Info {
	c.mu.Lock()
	age := time.Since(c.checkedAt)
	stale := c.checkedAt.IsZero() || (c.checkErr == "" && age > freshFor) || (c.checkErr != "" && age > retryIn)
	c.mu.Unlock()
	if force || stale {
		release, err := c.source.Latest(ctx)
		c.mu.Lock()
		c.checkedAt = time.Now().UTC()
		switch {
		case err == nil:
			c.latest, c.checkErr = &release, ""
		case errors.Is(err, ErrNoRelease):
			c.latest, c.checkErr = nil, sentence(err)
		default:
			// The last good answer is kept: one failed check doesn't hide a known release.
			c.checkErr = sentence(err)
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	info := Info{Current: c.current, Repo: c.source.Repo, Latest: c.latest, CheckError: c.checkErr, CanUpdate: CanUpdate(), Pending: Pending(), Status: ReadStatus()}
	if !c.checkedAt.IsZero() {
		at := c.checkedAt
		info.CheckedAt = &at
	}
	if c.latest != nil && c.latest.Installable {
		latest, _ := ParseVersion(c.latest.Version)
		have, ok := ParseVersion(c.current)
		info.Available = !ok || latest.Newer(have)
	}
	// A helper that was killed leaves "running" behind. After long enough it is called what it is.
	if st := info.Status; st != nil && st.State == "running" && time.Since(st.StartedAt) > stuckIn {
		st.State, st.Error = "failed", "The update stopped without finishing. See `journalctl -u nocone-update`."
	}
	return info
}

// Request asks the helper to install the latest release, having checked there is one to install.
func (c *Checker) Request(ctx context.Context, by string) (string, error) {
	info := c.Info(ctx, true)
	switch {
	case !info.CanUpdate:
		return "", errors.New("this installation can't update itself: it wasn't installed from the package, so update it the way it was installed")
	case info.Latest == nil:
		if info.CheckError != "" {
			return "", errors.New(info.CheckError)
		}
		return "", ErrNoRelease
	case !info.Latest.Installable:
		return "", errors.New("the latest release doesn't carry a signed package for this system yet")
	case !info.Available:
		return "", errors.New("this installation is already on the latest version")
	case info.Pending || (info.Status != nil && info.Status.State == "running"):
		return "", errors.New("an update is already running")
	}
	return info.Latest.Version, WriteRequest(Request{Version: info.Latest.Version, By: by})
}

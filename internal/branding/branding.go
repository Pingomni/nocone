// Package branding holds how an installation presents itself: its product name, logo, accent
// colour, a note on the sign-in page and where people get help. An installation belongs to one
// client, so there is one brand for everyone on it. With nothing set, it is NOCOne.
package branding

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultName is the product's own name.
const DefaultName = "NOCOne"

// MaxLogoBytes bounds a logo, which every page load fetches.
const MaxLogoBytes = 512 << 10

// Brand is what everyone may see, signed in or not.
type Brand struct {
	// Name is the product name shown in the interface, messages and reports.
	Name string `json:"name"`
	// Custom is false while the name is still the product's own.
	Custom     bool   `json:"custom"`
	Accent     string `json:"accent"`
	LoginNote  string `json:"login_note"`
	SupportURL string `json:"support_url"`
	HasLogo    bool   `json:"has_logo"`
	// Version changes with every save, so browsers fetch a new logo.
	Version int64 `json:"version"`
}

// Input is a change to the brand. A nil Logo keeps the stored one.
type Input struct {
	Name       string
	Accent     string
	LoginNote  string
	SupportURL string
	Logo       []byte
	RemoveLogo bool
}

// Invalid is a problem with an Input, worded for the person who entered it.
type Invalid string

func (e Invalid) Error() string { return string(e) }

var current atomic.Pointer[Brand]

// Current returns the brand as last read. Before the first read it is the default.
func Current() Brand {
	if b := current.Load(); b != nil {
		return *b
	}
	return Brand{Name: DefaultName}
}

// Name is the product name to use in messages.
func Name() string { return Current().Name }

// Load reads the brand from the database.
func Load(ctx context.Context, pool *pgxpool.Pool) error {
	var b Brand
	err := pool.QueryRow(ctx, `SELECT name, accent, login_note, support_url, logo IS NOT NULL, version FROM installation_branding`).
		Scan(&b.Name, &b.Accent, &b.LoginNote, &b.SupportURL, &b.HasLogo, &b.Version)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	b.Custom = b.Name != ""
	if !b.Custom {
		b.Name = DefaultName
	}
	current.Store(&b)
	return nil
}

// Run keeps the brand current, for changes made from the command line while the server runs.
func Run(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := Load(ctx, pool); err != nil && ctx.Err() == nil {
			slog.Error("read branding", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var hexColour = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// LogoType returns the media type of an image by its first bytes: PNG, JPEG or WebP. SVG isn't
// accepted, because it can carry script.
func LogoType(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}

// clean checks an Input and tidies it.
func clean(in *Input) error {
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	in.Accent = strings.ToUpper(strings.TrimSpace(in.Accent))
	in.LoginNote = strings.TrimSpace(in.LoginNote)
	in.SupportURL = strings.TrimSpace(in.SupportURL)
	if utf8.RuneCountInString(in.Name) > 40 {
		return Invalid("Use a name of up to 40 characters.")
	}
	// The name goes into message subjects, headers and authenticator apps as well as pages.
	for _, r := range in.Name {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" .-_&+'", r)) {
			return Invalid("Use letters, digits, spaces and . - _ & + ' in the name.")
		}
	}
	if in.Accent != "" && !hexColour.MatchString(in.Accent) {
		return Invalid("Enter the colour as six hex digits, such as #0D7F78.")
	}
	if utf8.RuneCountInString(in.LoginNote) > 300 {
		return Invalid("Keep the sign-in note under 300 characters.")
	}
	for _, r := range in.LoginNote {
		if unicode.IsControl(r) && r != '\n' {
			return Invalid("The sign-in note has characters that can't be shown.")
		}
	}
	if in.SupportURL != "" {
		u, err := url.Parse(in.SupportURL)
		ok := err == nil && len(in.SupportURL) <= 300 &&
			((u.Scheme == "https" && u.Host != "" && u.User == nil) || (u.Scheme == "mailto" && strings.Contains(u.Opaque, "@")))
		if !ok {
			return Invalid("The help link must start with https:// or be a mailto: address.")
		}
	}
	if in.Logo != nil {
		if len(in.Logo) > MaxLogoBytes {
			return Invalid("The logo must be under 512 KB.")
		}
		if LogoType(in.Logo) == "" {
			return Invalid("The logo must be a PNG, JPEG or WebP image.")
		}
	}
	return nil
}

// Save stores a change and makes it current.
func Save(ctx context.Context, pool *pgxpool.Pool, in Input) error {
	if err := clean(&in); err != nil {
		return err
	}
	logoType := ""
	if in.Logo != nil {
		logoType = LogoType(in.Logo)
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO installation_branding (id, name, accent, login_note, support_url, logo, logo_type, version)
		VALUES (true, $1, $2, $3, $4, $5, $6, 1)
		ON CONFLICT (id) DO UPDATE SET name = $1, accent = $2, login_note = $3, support_url = $4,
			logo = CASE WHEN $7 THEN NULL WHEN $5::bytea IS NOT NULL THEN $5 ELSE installation_branding.logo END,
			logo_type = CASE WHEN $7 THEN '' WHEN $5::bytea IS NOT NULL THEN $6 ELSE installation_branding.logo_type END,
			version = installation_branding.version + 1, updated_at = now()`,
		in.Name, in.Accent, in.LoginNote, in.SupportURL, in.Logo, logoType, in.RemoveLogo && in.Logo == nil)
	if err != nil {
		return err
	}
	return Load(ctx, pool)
}

// Logo returns the stored logo and its media type, or nil.
func Logo(ctx context.Context, pool *pgxpool.Pool) ([]byte, string, error) {
	var data []byte
	var kind string
	err := pool.QueryRow(ctx, `SELECT logo, logo_type FROM installation_branding`).Scan(&data, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	return data, kind, err
}

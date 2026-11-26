// Package faults keeps what goes wrong inside the installation where an administrator can see it:
// errors and warnings the server logs, errors in people's browsers, and crashes. Each distinct
// fault is stored once with a count, so one that repeats every minute is one line, not a thousand.
package faults

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/buildinfo"
)

// Sources of a fault.
const (
	Server  = "server"
	Browser = "browser"
	Crash   = "crash"
)

const (
	maxPending = 500 // distinct faults held between writes; more than this in ten seconds is one storm
	maxTitle   = 300
	maxDetail  = 16 << 10
	recentSize = 300
)

// Fault is one distinct thing that went wrong, and how often.
type Fault struct {
	ID         string     `json:"id"`
	Source     string     `json:"source"`
	Level      string     `json:"level"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail"`
	Version    string     `json:"version"`
	Count      int64      `json:"count"`
	FirstSeen  time.Time  `json:"first_seen"`
	LastSeen   time.Time  `json:"last_seen"`
	ResolvedAt *time.Time `json:"resolved_at"`
}

// Line is one recent warning or error from the log, in the order it happened.
type Line struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
	Fields  string    `json:"fields,omitempty"`
}

type pending struct {
	source, level, title, detail string
	count                        int64
	first, last                  time.Time
}

// Recorder collects faults in memory and writes them to the database every few seconds. Recording
// never waits for the database, so it is safe to call from anywhere, including while logging.
type Recorder struct {
	mu      sync.Mutex
	pending map[string]*pending
	dropped int64
	recent  []Line
	// fallback logs the recorder's own trouble without passing through the recorder again.
	fallback *slog.Logger
}

// NewRecorder creates a Recorder. Nothing is stored until Run is given a database.
func NewRecorder() *Recorder {
	return &Recorder{pending: map[string]*pending{}, fallback: slog.New(slog.NewJSONHandler(os.Stderr, nil))}
}

var (
	uuidPattern  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	ipv4Pattern  = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
	ipv6Pattern  = regexp.MustCompile(`\b(?:[0-9a-fA-F]{1,4}:){2,7}[0-9a-fA-F:]{1,9}\b`)
	hexPattern   = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]{8,}\b`)
	numPattern   = regexp.MustCompile(`[0-9]+`)
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	// Built files carry a hash that changes with every release: index-C3x9aB2k.js.
	assetPattern = regexp.MustCompile(`-[A-Za-z0-9_-]{8}\.(js|css)`)
	hostPattern  = regexp.MustCompile(`^(Linux|FreeBSD|OpenBSD|NetBSD|Darwin|SunOS) \S+`)
)

// Normalize takes out what differs between two occurrences of the same fault: ids, addresses and
// numbers. What is left names the fault.
func Normalize(text string) string {
	text = uuidPattern.ReplaceAllString(text, "<id>")
	text = assetPattern.ReplaceAllString(text, ".$1")
	text = ipv4Pattern.ReplaceAllString(text, "<address>")
	text = ipv6Pattern.ReplaceAllString(text, "<address>")
	text = hexPattern.ReplaceAllString(text, "<n>")
	return numPattern.ReplaceAllString(text, "<n>")
}

// Mask replaces addresses and e-mail addresses, for text that leaves the installation.
func Mask(text string) string {
	text = emailPattern.ReplaceAllString(text, "<email>")
	text = ipv4Pattern.ReplaceAllString(text, "<address>")
	text = ipv6Pattern.ReplaceAllStringFunc(text, func(match string) string {
		// A time such as 12:30:05 has the same shape as a short IPv6 address.
		if !strings.ContainsAny(match, "abcdefABCDEF") && strings.Count(match, ":") < 3 {
			return match
		}
		return "<address>"
	})
	return hostPattern.ReplaceAllString(text, "$1 <host>")
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + "…"
}

// Record notes one occurrence. identity is what tells this fault from others; title is what people
// read; detail is this occurrence in full.
func (r *Recorder) Record(source, level, identity, title, detail string) {
	if r == nil {
		return
	}
	sum := sha256.Sum256([]byte(source + "\x00" + Normalize(identity)))
	key := hex.EncodeToString(sum[:16])
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pending[key]
	if p == nil {
		if len(r.pending) >= maxPending {
			r.dropped++
			return
		}
		p = &pending{source: source, level: level, first: now}
		r.pending[key] = p
	}
	p.title, p.detail, p.last = clip(title, maxTitle), clip(detail, maxDetail), now
	p.count++
}

// Recent returns the latest warnings and errors from the log, oldest first.
func (r *Recorder) Recent() []Line {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Line(nil), r.recent...)
}

func (r *Recorder) remember(line Line) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.recent) >= recentSize {
		r.recent = append(r.recent[:0], r.recent[1:]...)
	}
	r.recent = append(r.recent, line)
}

// Run writes what was recorded to the database until ctx ends, then once more.
func (r *Recorder) Run(ctx context.Context, pool *pgxpool.Pool) {
	flush := time.NewTicker(10 * time.Second)
	defer flush.Stop()
	prune := time.NewTicker(6 * time.Hour)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			r.Flush(last, pool)
			cancel()
			return
		case <-flush.C:
			r.Flush(ctx, pool)
		case <-prune.C:
			// Fixed faults go after a month, and ones that stopped by themselves after three.
			if _, err := pool.Exec(ctx, `DELETE FROM system_faults WHERE resolved_at < now() - interval '30 days' OR last_seen < now() - interval '90 days'`); err != nil && ctx.Err() == nil {
				r.fallback.Warn("prune recorded faults", "error", err.Error())
			}
		}
	}
}

// Flush writes what is waiting. A fault that was marked fixed and happens again is open again.
func (r *Recorder) Flush(ctx context.Context, pool *pgxpool.Pool) {
	r.mu.Lock()
	batch, dropped := r.pending, r.dropped
	r.pending, r.dropped = map[string]*pending{}, 0
	r.mu.Unlock()
	if dropped > 0 {
		r.fallback.Warn("too many different faults at once; some were not recorded", "dropped", dropped)
	}
	if len(batch) == 0 {
		return
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for key, p := range batch {
			if _, err := tx.Exec(ctx, `
				INSERT INTO system_faults (fingerprint, source, level, title, detail, version, count, first_seen, last_seen)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
				ON CONFLICT (fingerprint) DO UPDATE SET level = EXCLUDED.level, title = EXCLUDED.title, detail = EXCLUDED.detail,
					version = EXCLUDED.version, count = system_faults.count + EXCLUDED.count, last_seen = EXCLUDED.last_seen, resolved_at = NULL`,
				key, p.source, p.level, p.title, p.detail, buildinfo.Version, p.count, p.first, p.last); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		// The database is most likely down, which the log already says many times over.
		r.fallback.Warn("store recorded faults", "error", err.Error(), "lost", len(batch))
	}
}

// Handler passes every log record on to next, and records the warnings and errors.
func (r *Recorder) Handler(next slog.Handler) slog.Handler { return &handler{next: next, rec: r} }

type handler struct {
	next  slog.Handler
	rec   *Recorder
	attrs []slog.Attr
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{next: h.next.WithAttrs(attrs), rec: h.rec, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{next: h.next.WithGroup(name), rec: h.rec, attrs: h.attrs}
}

func (h *handler) Handle(ctx context.Context, record slog.Record) error {
	if record.Level >= slog.LevelWarn {
		h.record(record)
	}
	return h.next.Handle(ctx, record)
}

// These fields say what the fault is. The others (which device, which tenant) say where it
// happened, and the same fault on a hundred devices is still one fault.
var identifying = map[string]bool{"error": true, "panic": true, "route": true, "listener": true, "step": true}

func (h *handler) record(record slog.Record) {
	fields := map[string]any{}
	identity := record.Message
	cause := ""
	add := func(a slog.Attr) bool {
		value := a.Value.Resolve()
		text := value.String()
		if err, ok := value.Any().(error); ok && err != nil {
			text = err.Error()
		}
		fields[a.Key] = text
		if identifying[a.Key] {
			identity += "\x00" + a.Key + "=" + text
			if cause == "" && (a.Key == "error" || a.Key == "panic") {
				cause = text
			}
		}
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	record.Attrs(add)
	encoded, _ := json.MarshalIndent(fields, "", "  ")
	level := "warning"
	if record.Level >= slog.LevelError {
		level = "error"
	}
	line := Line{At: record.Time, Level: level, Message: record.Message}
	if len(fields) > 0 {
		line.Fields = clip(string(encoded), 2000)
	}
	h.rec.remember(line)
	title := record.Message
	if cause != "" {
		title += ": " + strings.SplitN(cause, "\n", 2)[0]
	}
	h.rec.Record(Server, level, identity, title, string(encoded))
}

// WatchCrashes makes a crash leave its last words in a file under dir, and records what the last
// crash left there. A panic in any background job stops the whole server and the service manager
// starts it again, so without this a crash shows only as a gap in the graphs.
func (r *Recorder) WatchCrashes(dir string) error {
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "crash.log")
	if trace, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(trace))) > 0 {
		text := strings.TrimSpace(string(trace))
		title := strings.SplitN(text, "\n", 2)[0]
		r.Record(Crash, "error", title+"\x00"+crashedIn(text), "The server stopped: "+title, text)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open crash file: %w", err)
	}
	defer file.Close() // the runtime keeps its own copy of the handle
	if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
		return fmt.Errorf("watch for crashes: %w", err)
	}
	return nil
}

// crashedIn finds the first function of ours in a crash's stack, which tells two crashes with the
// same message apart.
func crashedIn(trace string) string {
	for _, line := range strings.Split(trace, "\n") {
		if strings.HasPrefix(line, "github.com/Pingomni/nocone/") {
			if i := strings.LastIndex(line, "("); i > 0 {
				return line[:i]
			}
			return line
		}
	}
	return ""
}

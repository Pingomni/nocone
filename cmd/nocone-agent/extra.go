package main

// Beyond what the agent reads by itself, a configuration file can add measures of your own: the
// output of a command (Zabbix calls these user parameters), and lines in a log file that match a
// pattern. The file belongs to root and is checked before anything in it is run.
//
//   # /etc/nocone-agent.conf
//   command mail_queue = /usr/sbin/postqueue -j | wc -l
//   command nginx_active = curl -s http://127.0.0.1/nginx_status | awk '/Active/ {print $3}'
//   log ssh_failures = /var/log/auth.log ~ Failed password
//   timeout = 10s

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type commandSpec struct{ name, command string }

type logSpec struct {
	name, path string
	pattern    *regexp.Regexp
}

type config struct {
	commands []commandSpec
	logs     []logSpec
	timeout  time.Duration
}

const (
	maxCommands = 50
	maxLogs     = 20
	// maxLogRead caps how much of a log is read in one report, so a log that suddenly grows a lot
	// can't stall the agent. What is skipped is counted next time from where reading stopped.
	maxLogRead = 16 << 20
)

var nameRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func defaultConfigPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "nocone-agent", "agent.conf")
	}
	return "/etc/nocone-agent.conf"
}

func defaultStatePath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "nocone-agent", "logs.json")
	}
	return "/var/lib/nocone-agent/logs.json"
}

// loadConfig reads the configuration. A missing file is no configuration. A file others could
// change is refused, because what it says is run.
func loadConfig(path string) (config, error) {
	cfg := config{timeout: 10 * time.Second}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := safeToRun(info); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	return parseConfig(string(data))
}

func parseConfig(text string) (config, error) {
	cfg := config{timeout: 10 * time.Second}
	seen := map[string]bool{}
	for n, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fail := func(why string) (config, error) { return cfg, fmt.Errorf("line %d: %s", n+1, why) }
		left, right, ok := strings.Cut(line, "=")
		if !ok {
			return fail("expected \"command NAME = ...\", \"log NAME = FILE ~ PATTERN\" or \"timeout = 10s\"")
		}
		left, right = strings.TrimSpace(left), strings.TrimSpace(right)
		if left == "timeout" {
			d, err := time.ParseDuration(right)
			if err != nil || d < time.Second || d > 5*time.Minute {
				return fail("timeout must be between 1s and 5m")
			}
			cfg.timeout = d
			continue
		}
		kind, name, _ := strings.Cut(left, " ")
		name = strings.TrimSpace(name)
		if !nameRule.MatchString(name) {
			return fail(fmt.Sprintf("%q isn't a name: use letters, digits, dots, dashes and underscores", name))
		}
		if seen[kind+":"+name] {
			return fail(fmt.Sprintf("%s is used twice", name))
		}
		seen[kind+":"+name] = true
		switch kind {
		case "command":
			if right == "" {
				return fail("the command is empty")
			}
			if len(cfg.commands) >= maxCommands {
				return fail(fmt.Sprintf("at most %d commands", maxCommands))
			}
			cfg.commands = append(cfg.commands, commandSpec{name, right})
		case "log":
			path, pattern, ok := strings.Cut(right, "~")
			path, pattern = strings.TrimSpace(path), strings.TrimSpace(pattern)
			if !ok || path == "" || pattern == "" {
				return fail("write it as: log NAME = FILE ~ PATTERN")
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return fail("the pattern isn't a valid regular expression")
			}
			if len(cfg.logs) >= maxLogs {
				return fail(fmt.Sprintf("at most %d logs", maxLogs))
			}
			cfg.logs = append(cfg.logs, logSpec{name, path, re})
		default:
			return fail(fmt.Sprintf("%q isn't command or log", kind))
		}
	}
	return cfg, nil
}

var leadingNumber = regexp.MustCompile(`^(-?[0-9]+(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?)\s*([^\s0-9][^\s]{0,15})?$`)

// commandItem turns a command's output into a measure: a number, with a unit if one follows it,
// or else the first line as text.
func commandItem(name string, out []byte, err error) item {
	text := strings.TrimSpace(string(out))
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	it := item{Kind: "custom", Key: "cmd:" + name, Name: name, Attrs: map[string]string{"from": "command"}}
	if err != nil {
		it.State = "critical"
		why := err.Error()
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			why = strings.TrimSpace(string(exit.Stderr))
		}
		it.StateText = clipText("Failed: "+why, 200)
		return it
	}
	if m := leadingNumber.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			it.Value, it.Unit = &v, m[2]
			return it
		}
	}
	it.StateText = clipText(text, 200)
	return it
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func shell(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd", "/C", command)
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

// runCommands runs every command at once, each with the timeout, and reports what each gave.
func runCommands(cfg config) []item {
	out := make([]item, len(cfg.commands))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, c := range cfg.commands {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int, c commandSpec) {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
			defer cancel()
			result, err := shell(ctx, c.command).Output()
			if ctx.Err() != nil {
				err = fmt.Errorf("took longer than %s", cfg.timeout)
			}
			out[i] = commandItem(c.name, result, err)
		}(i, c)
	}
	wg.Wait()
	return out
}

// logPosition is how far a log has been read.
type logPosition struct {
	Offset int64  `json:"offset"`
	ID     string `json:"id"`
}

// logWatcher counts new lines matching each pattern, remembering how far it read across restarts.
type logWatcher struct {
	statePath string
	positions map[string]logPosition
}

func newLogWatcher(statePath string) *logWatcher {
	w := &logWatcher{statePath: statePath, positions: map[string]logPosition{}}
	if data, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(data, &w.positions)
	}
	return w
}

func (w *logWatcher) save() {
	data, err := json.Marshal(w.positions)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(w.statePath), 0o750)
	tmp := w.statePath + ".new"
	if os.WriteFile(tmp, data, 0o640) == nil {
		_ = os.Rename(tmp, w.statePath)
	}
}

func (w *logWatcher) collect(logs []logSpec) []item {
	var out []item
	for _, l := range logs {
		out = append(out, w.watch(l))
	}
	if len(logs) > 0 {
		w.save()
	}
	return out
}

func (w *logWatcher) watch(l logSpec) item {
	it := item{Kind: "custom", Key: "log:" + l.name, Name: l.name, Unit: "lines", Attrs: map[string]string{"from": "log", "file": l.path}}
	file, err := os.Open(l.path)
	if err != nil {
		it.State, it.StateText = "critical", clipText("Can't read the log: "+err.Error(), 200)
		return it
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		it.State, it.StateText = "critical", "Can't read the log."
		return it
	}
	key := l.name + "\x00" + l.path
	id := fileID(info)
	pos, known := w.positions[key]
	switch {
	case !known:
		// A log seen for the first time is counted from now on, not from its beginning.
		pos = logPosition{Offset: info.Size(), ID: id}
	case pos.ID != id || info.Size() < pos.Offset:
		// Rotated or truncated: the new file is read from its start.
		pos = logPosition{Offset: 0, ID: id}
	}
	count := 0.0
	last := ""
	if info.Size() > pos.Offset {
		if _, err := file.Seek(pos.Offset, io.SeekStart); err == nil {
			reader := bufio.NewReaderSize(io.LimitReader(file, maxLogRead), 64*1024)
			var read int64
			for {
				line, err := reader.ReadString('\n')
				if len(line) > 0 && !strings.HasSuffix(line, "\n") && err == io.EOF {
					// A line still being written is read whole next time.
					break
				}
				read += int64(len(line))
				if trimmed := strings.TrimRight(line, "\r\n"); trimmed != "" && l.pattern.MatchString(trimmed) {
					count++
					last = trimmed
				}
				if err != nil {
					break
				}
			}
			pos.Offset += read
		}
	}
	w.positions[key] = pos
	it.Value = &count
	if last != "" {
		it.StateText = clipText(last, 200)
	}
	return it
}

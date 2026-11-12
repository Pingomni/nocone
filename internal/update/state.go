package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The service runs without privileges and can't install a package. It leaves a request where a
// root helper, started by systemd when the file appears, picks it up. The helper trusts nothing
// in the request beyond a version number, and reports back through a file only it can write.
var (
	// RequestDir is the service's own, so whatever is in it may have been written by anyone who
	// took over the service.
	RequestDir = "/var/lib/nocone/update"
	// StatusDir belongs to root. The service only reads it.
	StatusDir = "/run/nocone-update"
	// HelperUnit is installed with the package. Without it this installation can't update itself.
	HelperUnit = "/lib/systemd/system/nocone-update.path"
)

func requestPath() string { return filepath.Join(RequestDir, "request") }
func statusPath() string  { return filepath.Join(StatusDir, "status.json") }

// Request is what the service asks the helper for.
type Request struct {
	Version string `json:"version"`
	// By is who pressed the button, for the record.
	By string `json:"by"`
}

// Status is how an update stands, for people to read.
type Status struct {
	// State is "running", "done" or "failed".
	State string `json:"state"`
	// Step is what it is doing now, or the last thing it did.
	Step    string `json:"step"`
	Error   string `json:"error,omitempty"`
	From    string `json:"from"`
	Version string `json:"version"`
	Backup  string `json:"backup,omitempty"`
	// BackupNote says what the backup lacks, or why there is none.
	BackupNote string     `json:"backup_note,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// CanUpdate reports whether the helper is installed on this machine.
func CanUpdate() bool {
	_, err := os.Stat(HelperUnit)
	return err == nil
}

// WriteRequest asks the helper to install a version.
func WriteRequest(req Request) error {
	if _, ok := ParseVersion(req.Version); !ok {
		return errors.New("that isn't a version")
	}
	if err := os.MkdirAll(RequestDir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	// Written whole and then named, so the helper never reads half a request.
	tmp := requestPath() + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, requestPath())
}

// Pending reports whether a request is waiting for the helper.
func Pending() bool {
	_, err := os.Lstat(requestPath())
	return err == nil
}

// ReadStatus returns the helper's last report, or nil when it has never run.
func ReadStatus() *Status {
	data, err := os.ReadFile(statusPath())
	if err != nil {
		return nil
	}
	var st Status
	if json.Unmarshal(data, &st) != nil {
		return nil
	}
	return &st
}

// takeRequest reads and removes the request. It runs as root on a file an unprivileged account
// wrote, so it refuses anything but a small ordinary file and follows no links.
func takeRequest() (Request, error) {
	var req Request
	path := requestPath()
	defer os.Remove(path)
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return req, errors.New("there is no update request")
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 512 {
		return req, errors.New("the update request isn't valid")
	}
	data := make([]byte, 512)
	n, _ := f.Read(data)
	if json.Unmarshal(data[:n], &req) != nil {
		return req, errors.New("the update request isn't valid")
	}
	if _, ok := ParseVersion(req.Version); !ok {
		return req, errors.New("the update request names no version")
	}
	return req, nil
}

func writeStatus(st Status) {
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = os.MkdirAll(StatusDir, 0o755)
	tmp := statusPath() + ".new"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, statusPath())
	}
}

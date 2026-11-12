package update

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	cacheDir     = "/var/cache/nocone-update"
	backupDir    = "/var/backups/nocone"
	packageLimit = 400 << 20
	keepBackups  = 5
)

// SourceFromEnv reads where releases come from. The service and the helper are both given the
// installation's settings file as their environment.
func SourceFromEnv(client *http.Client) Source {
	s := Source{API: os.Getenv("NOCONE_UPDATE_API"), Repo: os.Getenv("NOCONE_UPDATE_REPO"), Token: os.Getenv("NOCONE_UPDATE_TOKEN"), HTTP: client}
	if s.API == "" {
		s.API = DefaultAPI
	}
	if s.Repo == "" {
		s.Repo = DefaultRepo
	}
	return s
}

// Apply is the helper: it runs as root, started by systemd when the service leaves a request.
// current is the version installed now. Every step is reported for the settings page to show.
func Apply(ctx context.Context, current string) error {
	st := Status{State: "running", Step: "Reading the request", From: current, StartedAt: time.Now().UTC()}
	fail := func(err error) error {
		now := time.Now().UTC()
		st.State, st.Error, st.FinishedAt = "failed", sentence(err), &now
		writeStatus(st)
		return err
	}
	step := func(text string) {
		st.Step = text
		writeStatus(st)
	}
	if os.Geteuid() != 0 {
		return errors.New("the update helper must run as root; it is started by nocone-update.service")
	}
	req, err := takeRequest()
	if err != nil {
		return fail(err)
	}
	st.Version = req.Version
	writeStatus(st)
	target, _ := ParseVersion(req.Version)
	if have, ok := ParseVersion(current); ok && !target.Newer(have) {
		return fail(fmt.Errorf("version %s isn't newer than the %s installed now", req.Version, current))
	}

	step("Finding the release")
	source := SourceFromEnv(&http.Client{Timeout: 15 * time.Minute})
	release, err := source.Tagged(ctx, req.Version)
	if err != nil {
		return fail(err)
	}
	pkg, hasPkg := release.asset(PackageName(req.Version))
	sig, hasSig := release.asset(PackageName(req.Version) + ".sig")
	if !hasPkg || !hasSig {
		return fail(fmt.Errorf("release %s doesn't carry %s and its signature", req.Version, PackageName(req.Version)))
	}

	step("Downloading the package")
	if err := os.RemoveAll(cacheDir); err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return fail(err)
	}
	pkgPath, sigPath := filepath.Join(cacheDir, pkg.Name), filepath.Join(cacheDir, sig.Name)
	if err := source.download(ctx, pkg, pkgPath, packageLimit); err != nil {
		return fail(err)
	}
	if err := source.download(ctx, sig, sigPath, 4096); err != nil {
		return fail(err)
	}

	step("Checking the package's signature")
	signature, err := os.ReadFile(sigPath)
	if err != nil {
		return fail(err)
	}
	if err := Verify(ReleaseKey, req.Version, pkgPath, string(signature)); err != nil {
		return fail(err)
	}
	// What is signed is the file and the version it claims. This checks the package agrees.
	for field, want := range map[string]string{"Package": "nocone", "Version": req.Version} {
		out, err := exec.CommandContext(ctx, "dpkg-deb", "-f", pkgPath, field).Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			return fail(fmt.Errorf("the package isn't nocone %s", req.Version))
		}
	}

	step("Backing up the database")
	backup, note, err := backupDatabase(ctx, req.Version)
	if err != nil {
		return fail(fmt.Errorf("the database couldn't be backed up, so nothing was installed: %w", err))
	}
	st.Backup, st.BackupNote = backup, note

	step("Installing the package")
	install := exec.CommandContext(ctx, "dpkg", "-i", pkgPath)
	install.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	if out, err := install.CombinedOutput(); err != nil {
		return fail(fmt.Errorf("the package couldn't be installed: %s", lastLines(out, 3)))
	}

	step("Restarting the service")
	if out, err := exec.CommandContext(ctx, "systemctl", "restart", "nocone").CombinedOutput(); err != nil {
		return fail(fmt.Errorf("the service didn't restart: %s", lastLines(out, 3)))
	}
	step("Waiting for the service to answer")
	if err := waitReady(ctx, os.Getenv("NOCONE_LISTEN")); err != nil {
		return fail(err)
	}
	now := time.Now().UTC()
	st.State, st.Step, st.FinishedAt = "done", "Updated", &now
	writeStatus(st)
	_ = os.RemoveAll(cacheDir)
	return nil
}

// backupDatabase dumps the database before anything changes. It returns where the dump is, and
// anything the person should know about it. Where the tool to make one isn't installed there is
// no dump, which doesn't stop the update.
func backupDatabase(ctx context.Context, version string) (path, note string, err error) {
	dsn := os.Getenv("NOCONE_DATABASE_URL")
	tool, lookErr := exec.LookPath("pg_dump")
	if lookErr != nil || dsn == "" {
		return "", "No backup was made, because pg_dump isn't installed on this server.", nil
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() == "" {
		return "", "", errors.New("NOCONE_DATABASE_URL can't be read")
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", "", err
	}
	path = filepath.Join(backupDir, "nocone-before-"+version+".dump")
	database := strings.TrimPrefix(u.Path, "/")
	dump := func(cmd *exec.Cmd) error {
		// Root opens the file, so whoever runs pg_dump needs no access to the backup directory.
		out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		var problems bytes.Buffer
		cmd.Stdout, cmd.Stderr = out, &problems
		runErr := cmd.Run()
		if closeErr := out.Close(); runErr == nil {
			runErr = closeErr
		}
		if runErr != nil {
			_ = os.Remove(path)
			return errors.New(lastLines(problems.Bytes(), 2))
		}
		return nil
	}

	// A database on this machine is dumped by its own administrator account, which sees every row.
	// The application's account is held back by row-level security, and can't read it all.
	host := u.Hostname()
	local := host == "127.0.0.1" || host == "::1" || host == "localhost"
	if runuser, lookErr := exec.LookPath("runuser"); local && lookErr == nil {
		if _, lookErr := user.Lookup("postgres"); lookErr == nil {
			args := []string{"-u", "postgres", "--", tool, "--format=custom"}
			if port := u.Port(); port != "" {
				args = append(args, "--port="+port)
			}
			cmd := exec.CommandContext(ctx, runuser, append(args, database)...)
			cmd.Dir = "/"
			if err := dump(cmd); err == nil {
				pruneBackups()
				return path, "", nil
			}
		}
	}

	// Otherwise as the application's account, asking to see every tenant's rows. The audit log
	// isn't readable that way, and the note says so.
	cmd := exec.CommandContext(ctx, tool, "--format=custom", "--enable-row-security")
	// Through the environment, so the password isn't in the process list.
	password, _ := u.User.Password()
	cmd.Env = append(os.Environ(), "PGHOST="+host, "PGUSER="+u.User.Username(), "PGPASSWORD="+password, "PGDATABASE="+database, "PGOPTIONS=-c app.system=on")
	if port := u.Port(); port != "" {
		cmd.Env = append(cmd.Env, "PGPORT="+port)
	}
	if mode := u.Query().Get("sslmode"); mode != "" {
		cmd.Env = append(cmd.Env, "PGSSLMODE="+mode)
	}
	if err := dump(cmd); err != nil {
		return "", "", err
	}
	pruneBackups()
	return path, "This backup doesn't hold the audit log, which only the database's administrator can read in full. Back that up with the database's own tools.", nil
}

// pruneBackups keeps the newest few of the dumps updates made, so they don't fill the disk.
func pruneBackups() {
	matches, _ := filepath.Glob(filepath.Join(backupDir, "nocone-before-*.dump"))
	type dump struct {
		path string
		at   time.Time
	}
	var dumps []dump
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil {
			dumps = append(dumps, dump{m, info.ModTime()})
		}
	}
	sort.Slice(dumps, func(i, j int) bool { return dumps[i].at.After(dumps[j].at) })
	for i, d := range dumps {
		if i >= keepBackups {
			_ = os.Remove(d.path)
		}
	}
}

// waitReady waits for the restarted service to answer on its own port.
func waitReady(ctx context.Context, listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = "", "8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	address := net.JoinHostPort(host, port)
	// The certificate, if there is one, is for the public name and not this address.
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // a readiness probe of this machine's own service
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		for _, scheme := range []string{"http", "https"} {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+address+"/readyz", nil)
			if res, err := client.Do(req); err == nil {
				res.Body.Close()
				// Ready is said with any success code; the service's own is 204, with nothing to read.
				if res.StatusCode >= 200 && res.StatusCode < 300 {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	out, _ := exec.CommandContext(ctx, "systemctl", "is-active", "nocone").Output()
	return fmt.Errorf("the new version was installed but the service isn't answering (it is %s); see `journalctl -u nocone`", strings.TrimSpace(string(out)))
}

func lastLines(out []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(bytes.ToValidUTF8(out, nil))), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	text := strings.Join(lines, "; ")
	if text == "" {
		return "no details were given"
	}
	return clip(text, 400)
}

func sentence(err error) string {
	text := []rune(err.Error())
	if len(text) == 0 {
		return "It failed."
	}
	text[0] = []rune(strings.ToUpper(string(text[0])))[0]
	if last := text[len(text)-1]; last != '.' && last != '`' {
		text = append(text, '.')
	}
	return string(text)
}

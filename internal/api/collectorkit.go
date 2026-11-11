package api

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/Pingomni/nocone/internal/branding"
	"github.com/Pingomni/nocone/internal/buildinfo"
)

// The collector is this same program run as "nocone collector", so the download is the running
// binary with a service file and an installer around it. The installer asks for the token rather
// than taking it as an argument, so it stays out of shell history and the process list.

const collectorUnit = `[Unit]
Description=NOCOne remote collector
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=nocone
Group=nocone
# Sets NOCONE_COLLECTOR_TOKEN and NOCONE_SERVER_URL.
EnvironmentFile=/etc/nocone/collector.env
ExecStart=/usr/local/bin/nocone collector --server ${NOCONE_SERVER_URL} --spool /var/lib/nocone/spool
Restart=on-failure
RestartSec=5
StateDirectory=nocone
AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectControlGroups=true
RestrictSUIDSGID=true
ReadOnlyPaths=/etc/nocone

[Install]
WantedBy=multi-user.target
`

const collectorInstaller = `#!/bin/sh
# Installs the NOCOne collector as a systemd service. Run it as root from this folder:
#   sudo ./install.sh
# It asks for the collector token, or takes it from NOCONE_COLLECTOR_TOKEN.
set -e
SERVER="%s"
cd "$(dirname "$0")"
if [ "$(id -u)" != 0 ]; then echo "Run this as root: sudo ./install.sh" >&2; exit 1; fi
if ! command -v systemctl >/dev/null 2>&1; then echo "This installer needs systemd." >&2; exit 1; fi
TOKEN="${NOCONE_COLLECTOR_TOKEN:-}"
if [ -z "$TOKEN" ] && [ -s /etc/nocone/collector.env ]; then
  printf 'Keep the token already in /etc/nocone/collector.env? [Y/n] '
  read -r keep
  case "$keep" in n*|N*) ;; *) TOKEN=keep ;; esac
fi
if [ -z "$TOKEN" ]; then
  printf 'Collector token (from Collectors in NOCOne): '
  stty -echo 2>/dev/null || true
  read -r TOKEN
  stty echo 2>/dev/null || true
  echo
fi
if [ -z "$TOKEN" ]; then echo "No token given." >&2; exit 1; fi

getent passwd nocone >/dev/null || useradd --system --home-dir /var/lib/nocone --shell /usr/sbin/nologin nocone
install -m 755 nocone /usr/local/bin/nocone
install -m 644 nocone-collector.service /etc/systemd/system/nocone-collector.service
install -d -m 755 /etc/nocone
if [ "$TOKEN" != keep ]; then
  umask 077
  printf 'NOCONE_SERVER_URL=%%s\nNOCONE_COLLECTOR_TOKEN=%%s\n' "$SERVER" "$TOKEN" > /etc/nocone/collector.env
  chmod 600 /etc/nocone/collector.env
fi
systemctl daemon-reload
systemctl enable nocone-collector >/dev/null 2>&1
systemctl restart nocone-collector
sleep 2
if systemctl is-active --quiet nocone-collector; then
  echo "The collector is running and reports to $SERVER."
  echo "Watch it with: journalctl -u nocone-collector -f"
else
  echo "The collector didn't start. Its log:" >&2
  journalctl -u nocone-collector -n 20 --no-pager >&2
  exit 1
fi
`

const collectorReadme = `NOCOne collector %s for Linux (%s)

Run this on a machine at the remote site. It needs SNMP access to that site's devices and an
outbound HTTPS connection to %s. It doesn't need a database.

  tar xzf nocone-collector-*.tar.gz
  sudo ./nocone-collector/install.sh

The installer asks for the collector's token, shown once when you add it under Collectors.
Then set Remote site on each device at that site.

To remove it:
  sudo systemctl disable --now nocone-collector
  sudo rm /etc/systemd/system/nocone-collector.service /usr/local/bin/nocone /etc/nocone/collector.env
`

// serverURL is the address a collector should use: the one this request came in on.
func serverURL(r *http.Request) string {
	host := r.Host
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if name == "127.0.0.1" {
		return "http://" + host
	}
	return "https://" + host
}

func (s *Server) handleCollectorDownload(w http.ResponseWriter, r *http.Request) {
	path, err := os.Executable()
	var program *os.File
	if err == nil {
		program, err = os.Open(path)
	}
	if err != nil {
		s.fail(w, "open own binary", err)
		return
	}
	defer program.Close()
	info, err := program.Stat()
	if err != nil {
		s.fail(w, "stat own binary", err)
		return
	}
	version := buildinfo.Version
	url := serverURL(r)
	name := fmt.Sprintf("nocone-collector-%s-linux-%s.tar.gz", strings.TrimPrefix(version, "v"), runtime.GOARCH)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)

	zw, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	tw := tar.NewWriter(zw)
	now := time.Now()
	add := func(file string, mode int64, size int64, body io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: "nocone-collector/" + file, Mode: mode, Size: size, ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := io.Copy(tw, body)
		return err
	}
	// The kit names the product as this installation does. The name goes into a shell script and a
	// unit file, so only its letters, digits, spaces, dots and dashes are used.
	product := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '.' || r == '-' {
			return r
		}
		return -1
	}, branding.Name()))
	if product == "" {
		product = branding.DefaultName
	}
	text := func(file string, mode int64, body string) error {
		body = strings.ReplaceAll(body, branding.DefaultName, product)
		return add(file, mode, int64(len(body)), strings.NewReader(body))
	}
	err = text("README.txt", 0o644, fmt.Sprintf(collectorReadme, version, runtime.GOARCH, url))
	if err == nil {
		err = text("install.sh", 0o755, fmt.Sprintf(collectorInstaller, url))
	}
	if err == nil {
		err = text("nocone-collector.service", 0o644, collectorUnit)
	}
	if err == nil {
		err = add("nocone", 0o755, info.Size(), program)
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		// The headers are gone already, so all that's left is to stop and log it.
		slog.Warn("collector download", "error", err)
	}
}

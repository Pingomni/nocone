#!/usr/bin/env bash
# Installs NOCOne on one server: the package, its database, its metric store, HTTPS and the first
# administrator. Safe to run again: it then brings the package up to date and leaves settings,
# data and passwords as they are.
#
#   curl -fsSL https://raw.githubusercontent.com/Pingomni/nocone-releases/main/install.sh | sudo bash
#   sudo bash install.sh --domain noc.example.com --email you@example.com
#
# Options:
#   --domain NAME      Serve https://NAME with a Let's Encrypt certificate. The name must already
#                      point at this server, and ports 80 and 443 must be reachable from the internet.
#                      Without it, NOCOne answers on HTTPS with a certificate it makes itself,
#                      which browsers warn about until you replace it.
#   --email ADDRESS    Where Let's Encrypt sends expiry warnings. Only with --domain.
#   --port NUMBER      The HTTPS port. Default 443.
#   --version X.Y.Z    Install this version instead of the latest release.
#   --package FILE     Install this .deb, with FILE.sig beside it, instead of downloading one.
#   --repo OWNER/NAME  The GitHub repository releases come from. Default Pingomni/nocone-releases.
#   --admin NAME       The first administrator's username. Default admin.
#   --log-store        Also install VictoriaLogs and keep syslog there instead of in PostgreSQL.
#                      For networks that send more than a few million messages a day. Can be
#                      added to an existing installation by running this again with the option.
#   --log-days N       How many days the log store keeps. Default 90. Only with --log-store.
#   --dry-run          Say what would be done, and change nothing.
#
# For a private repository, set NOCONE_UPDATE_TOKEN to a token that can read its releases.
#
# The package is checked against the release key below before it is installed, the same check
# an installation makes before it updates itself.
set -euo pipefail

RELEASE_KEY="${NOCONE_RELEASE_KEY_PUBLIC:-maU69HRKeVAcp3JV9q1uZKVEl3i62FwgENi2Er3NDxw=}"
REPO="${NOCONE_UPDATE_REPO:-Pingomni/nocone-releases}"
API="${NOCONE_UPDATE_API:-https://api.github.com}"
TOKEN="${NOCONE_UPDATE_TOKEN:-}"

# The metric store, pinned: the checksum is the one its publisher lists for this release.
VM_VERSION="1.155.0"
VM_SHA256="7180e65913d55ab99c0be8f4a3ad17a0fafe5598a21ff6327fecba3190d7b176"
VM_URL="https://github.com/VictoriaMetrics/VictoriaMetrics/releases/download/v${VM_VERSION}/victoria-metrics-linux-amd64-v${VM_VERSION}.tar.gz"

# The log store, optional and pinned the same way.
VL_VERSION="1.54.0"
VL_SHA256="739e78c82294520b6079bc8a6ae32a1f9fb95a543092929a53a2fe9ab7383016"
VL_URL="https://github.com/VictoriaMetrics/VictoriaLogs/releases/download/v${VL_VERSION}/victoria-logs-linux-amd64-v${VL_VERSION}.tar.gz"
VL_ADDR="127.0.0.1:9429"

DOMAIN="" EMAIL="" PORT="443" VERSION="" PACKAGE="" ADMIN="admin" DRY_RUN=0 CREATED_ADMIN=0 LOG_STORE=0 LOG_DAYS=90
ENV_FILE="/etc/nocone/nocone.env"
PASSWORD_FILE="/root/nocone-admin-password.txt"
WORK=""

say()  { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }
die()  { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
apt_install() { if [ "$DRY_RUN" = 1 ]; then say "   would install: $*"; else apt-get install -y -qq "$@" >/dev/null; fi; }
# Runs a command, or only names it under --dry-run.
run()  { if [ "$DRY_RUN" = 1 ]; then say "   would run: $*"; else "$@"; fi; }

usage() {
  cat <<'HELP'
Installs NOCOne on this server. Run as root. Safe to run again.

  --domain NAME      Serve https://NAME with a Let's Encrypt certificate. The name must already
                     point at this server, with ports 80 and 443 reachable from the internet.
                     Without it, NOCOne makes its own certificate, which browsers warn about.
  --email ADDRESS    Where Let's Encrypt sends expiry warnings. Only with --domain.
  --port NUMBER      The HTTPS port. Default 443.
  --version X.Y.Z    Install this version instead of the latest release.
  --package FILE     Install this .deb, with FILE.sig beside it, instead of downloading one.
  --repo OWNER/NAME  The GitHub repository releases come from. Default Pingomni/nocone-releases.
  --admin NAME       The first administrator's username. Default admin.
  --log-store        Also install VictoriaLogs and keep syslog there instead of in PostgreSQL.
                     For networks that send more than a few million messages a day. Can be
                     added to an existing installation by running this again with the option.
  --log-days N       How many days the log store keeps. Default 90. Only with --log-store.
  --dry-run          Say what would be done, and change nothing.

For a private repository, set NOCONE_UPDATE_TOKEN to a token that can read its releases.
HELP
}

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain)  DOMAIN="${2:?--domain needs a name}"; shift 2 ;;
      --email)   EMAIL="${2:?--email needs an address}"; shift 2 ;;
      --port)    PORT="${2:?--port needs a number}"; shift 2 ;;
      --version) VERSION="${2:?--version needs a number such as 1.2.3}"; shift 2 ;;
      --package) PACKAGE="${2:?--package needs a file}"; shift 2 ;;
      --repo)    REPO="${2:?--repo needs owner/name}"; shift 2 ;;
      --admin)   ADMIN="${2:?--admin needs a username}"; shift 2 ;;
      --log-store) LOG_STORE=1; shift ;;
      --log-days) LOG_DAYS="${2:?--log-days needs a number of days}"; shift 2 ;;
      --dry-run) DRY_RUN=1; shift ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown option $1. See --help." ;;
    esac
  done
  VERSION="${VERSION#v}"
  case "$LOG_DAYS" in ''|*[!0-9]*) die "--log-days needs a whole number of days." ;; esac
  [ "$LOG_DAYS" -ge 1 ] && [ "$LOG_DAYS" -le 3650 ] || die "--log-days must be between 1 and 3650."
  [[ "$PORT" =~ ^[0-9]{1,5}$ ]] && [ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "--port must be a number from 1 to 65535."
  [ -z "$VERSION" ] || [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "--version must look like 1.2.3."
  [[ "$REPO" =~ ^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$ ]] || die "--repo must be a GitHub repository as owner/name."
  [[ "$ADMIN" =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]] || die "--admin must be lower-case letters, digits, dots, dashes or underscores."
  [ -z "$DOMAIN" ] || [[ "$DOMAIN" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ ]] || die "--domain isn't a host name."
  [ -z "$EMAIL" ] || [ -n "$DOMAIN" ] || die "--email is only used with --domain."
  [ -z "$PACKAGE" ] || [ -r "$PACKAGE" ] || die "$PACKAGE can't be read."
  [ -z "$PACKAGE" ] || [ -r "$PACKAGE.sig" ] || die "$PACKAGE.sig, the package's signature, isn't beside it."
}

check_system() {
  [ "$(id -u)" = 0 ] || die "run this as root, for example with sudo."
  [ "$(uname -m)" = x86_64 ] || die "NOCOne is built for x86-64, and this is $(uname -m)."
  [ -d /run/systemd/system ] || die "this needs systemd, which isn't running here."
  command -v apt-get >/dev/null || die "this installer is for Debian and Ubuntu. On other systems, install the package by hand: see docs/install.md."
  # Read in a subshell: the file sets names such as VERSION, which this script uses for its own.
  local family pretty
  family="$(. /etc/os-release 2>/dev/null; echo "${ID:-} ${ID_LIKE:-}")"
  pretty="$(. /etc/os-release 2>/dev/null; echo "${PRETTY_NAME:-Linux}")"
  case "$family" in
    *debian*|*ubuntu*) ;;
    *) die "this installer is for Debian and Ubuntu, and this is $pretty." ;;
  esac
  say "System: $pretty, x86-64."
}

install_tools() {
  step "Tools"
  export DEBIAN_FRONTEND=noninteractive
  run apt-get update -qq
  apt_install ca-certificates curl jq openssl
  for tool in curl jq openssl; do
    command -v "$tool" >/dev/null || die "$tool is needed, and --dry-run installs nothing. Install it, or run without --dry-run."
  done
  if true; then
    # Ed25519 signatures need OpenSSL 3, which Ubuntu 22.04 and Debian 12 onwards have.
    case "$(openssl version | awk '{print $2}')" in
      0.*|1.*) die "the package's signature can't be checked with $(openssl version). Use Ubuntu 22.04 or Debian 12, or newer." ;;
    esac
  fi
}

# --- the release ---------------------------------------------------------------------------

github() { # github ACCEPT URL [curl options]
  local accept="$1" url="$2"; shift 2
  local auth=()
  [ -z "$TOKEN" ] || auth=(-H "Authorization: Bearer $TOKEN")
  curl -fsSL --retry 2 -H "Accept: $accept" -H "User-Agent: nocone-install" "${auth[@]}" "$@" "$url"
}

# Prints "VERSION PACKAGE_URL SIGNATURE_URL" for the release to install.
find_release() {
  local path="releases/latest" json version name
  [ -z "$VERSION" ] || path="releases/tags/v$VERSION"
  json="$(github application/vnd.github+json "$API/repos/$REPO/$path")" || {
    if [ -z "$TOKEN" ]; then
      die "no release was found in github.com/$REPO. If the repository is private, set NOCONE_UPDATE_TOKEN to a token that can read it."
    fi
    die "no release was found in github.com/$REPO, or the token can't read it."
  }
  version="$(jq -r '.tag_name // ""' <<<"$json")"; version="${version#v}"
  [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "the release in github.com/$REPO isn't numbered like v1.2.3."
  name="nocone_${version}_amd64.deb"
  local pkg sig
  pkg="$(jq -r --arg n "$name" '.assets[]? | select(.name == $n) | .url' <<<"$json")"
  sig="$(jq -r --arg n "$name.sig" '.assets[]? | select(.name == $n) | .url' <<<"$json")"
  [ -n "$pkg" ] && [ -n "$sig" ] || die "release $version doesn't carry $name and its signature."
  # A release can't send the download somewhere else.
  [[ "$pkg" == "$API"/* && "$sig" == "$API"/* ]] || die "release $version names files that aren't on GitHub."
  say "$version $pkg $sig"
}

hex_to_bytes() { printf '%b' "$(printf '%s' "$1" | sed 's/../\\x&/g')"; }

# verify_signature PACKAGE SIGNATURE_FILE VERSION: succeeds only for the package the release key
# signed as that version.
verify_signature() {
  local package="$1" signature="$2" version="$3" dir key_hex digest
  dir="$(mktemp -d)"
  key_hex="$(printf '%s' "$RELEASE_KEY" | base64 -d 2>/dev/null | od -An -tx1 | tr -d ' \n')"
  [ "${#key_hex}" = 64 ] || { rm -rf "$dir"; return 1; }
  # An Ed25519 public key in the form OpenSSL reads: a fixed header, then the 32 bytes.
  hex_to_bytes "302a300506032b6570032100${key_hex}" > "$dir/key.der"
  digest="$(sha256sum "$package" | cut -d' ' -f1)"
  printf 'nocone-release-v1\n%s\n%s\n' "$version" "$digest" > "$dir/message"
  local ok=1
  if tr -d ' \n\r' < "$signature" | base64 -d > "$dir/signature" 2>/dev/null &&
     openssl pkey -pubin -inform DER -in "$dir/key.der" -out "$dir/key.pem" 2>/dev/null &&
     openssl pkeyutl -verify -pubin -inkey "$dir/key.pem" -rawin -in "$dir/message" -sigfile "$dir/signature" >/dev/null 2>&1; then
    ok=0
  fi
  rm -rf "$dir"
  return "$ok"
}

fetch_package() {
  step "NOCOne package"
  local version
  if [ -n "$PACKAGE" ]; then
    version="$(dpkg-deb -f "$PACKAGE" Version)"
    cp "$PACKAGE" "$WORK/nocone.deb"; cp "$PACKAGE.sig" "$WORK/nocone.deb.sig"
    say "Using $PACKAGE, version $version."
  else
    local found pkg_url sig_url
    found="$(find_release)"
    read -r version pkg_url sig_url <<<"$found"
    say "Downloading version $version from github.com/$REPO."
    github application/octet-stream "$pkg_url" -o "$WORK/nocone.deb"
    github application/octet-stream "$sig_url" -o "$WORK/nocone.deb.sig"
  fi
  verify_signature "$WORK/nocone.deb" "$WORK/nocone.deb.sig" "$version" ||
    die "the package isn't signed with NOCOne's release key, so it wasn't installed."
  [ "$(dpkg-deb -f "$WORK/nocone.deb" Package)" = nocone ] && [ "$(dpkg-deb -f "$WORK/nocone.deb" Version)" = "$version" ] ||
    die "the package isn't nocone $version."
  say "The signature is good."
  PACKAGE_VERSION="$version"
}

install_package() {
  local have=""
  have="$(dpkg-query -W -f='${Version}' nocone 2>/dev/null || true)"
  if [ -n "$have" ] && dpkg --compare-versions "$have" ge "$PACKAGE_VERSION"; then
    say "Version $have is installed already, which is not older than $PACKAGE_VERSION. Leaving it."
    return
  fi
  run dpkg -i "$WORK/nocone.deb"
}

# --- what it runs on ------------------------------------------------------------------------

install_database() {
  step "PostgreSQL"
  if ! command -v psql >/dev/null; then
    local candidate
    candidate="$(apt-cache policy postgresql | awk '/Candidate:/ {print $2}' | grep -o '^[0-9]*' || true)"
    if [ "${candidate:-0}" -lt 16 ]; then
      # NOCOne needs PostgreSQL 16. Where the system's own is older, the PostgreSQL project's
      # package repository provides it.
      say "This system's PostgreSQL is older than 16, so the PostgreSQL project's repository is added."
      apt_install postgresql-common
      run /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
      apt_install postgresql-16
    else
      apt_install postgresql
    fi
  fi
  run systemctl enable --now postgresql
  [ "$DRY_RUN" = 1 ] && return
  local major
  major="$(sudo -u postgres psql -Atc 'show server_version_num' | cut -c1-2)"
  [ "${major:-0}" -ge 16 ] || die "NOCOne needs PostgreSQL 16 or newer, and this server runs $major. Upgrade it, then run this again."
}

install_metric_store() {
  step "Metric store"
  local unit=/etc/systemd/system/victoria-metrics.service
  if [ -x /usr/local/bin/victoria-metrics ] && [ -f "$unit" ]; then
    say "VictoriaMetrics is installed already. Leaving it."
  else
    [ ! -f "$unit" ] || die "a victoria-metrics service exists that this installer didn't make. Point NOCONE_VM_URL at it in $ENV_FILE instead."
    if [ "$DRY_RUN" = 1 ]; then
      say "   would download VictoriaMetrics $VM_VERSION, check it and install it as a service"
    else
      curl -fsSL --retry 2 -o "$WORK/vm.tar.gz" "$VM_URL"
      echo "$VM_SHA256  $WORK/vm.tar.gz" | sha256sum -c --quiet - || die "the VictoriaMetrics download doesn't match its published checksum."
      tar -xzf "$WORK/vm.tar.gz" -C "$WORK" victoria-metrics-prod
      install -m 755 "$WORK/victoria-metrics-prod" /usr/local/bin/victoria-metrics
      cat > "$unit" <<'UNIT'
[Unit]
Description=VictoriaMetrics for NOCOne
After=network-online.target

[Service]
User=nocone
Group=nocone
StateDirectory=nocone-vm
ExecStart=/usr/local/bin/victoria-metrics -storageDataPath=/var/lib/nocone-vm -httpListenAddr=127.0.0.1:8429 -retentionPeriod=100y -storage.minFreeDiskSpaceBytes=1GB
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
UNIT
    fi
  fi
  run systemctl daemon-reload
  run systemctl enable --now victoria-metrics
}

# The log store is optional. With it, every syslog message is kept there, compressed, and
# PostgreSQL keeps only the few that detection and alert rules read.
install_log_store() {
  [ "$LOG_STORE" = 1 ] || return 0
  step "Log store"
  local unit=/etc/systemd/system/victoria-logs.service
  if [ -x /usr/local/bin/victoria-logs ] && [ -f "$unit" ]; then
    say "VictoriaLogs is installed already. Leaving it, with the days it was set up to keep."
  else
    [ ! -f "$unit" ] || die "a victoria-logs service exists that this installer didn't make. Point NOCONE_LOGS_URL at it in $ENV_FILE instead."
    if [ "$DRY_RUN" = 1 ]; then
      say "   would download VictoriaLogs $VL_VERSION, check it and install it as a service keeping $LOG_DAYS days"
    else
      curl -fsSL --retry 2 -o "$WORK/vl.tar.gz" "$VL_URL"
      echo "$VL_SHA256  $WORK/vl.tar.gz" | sha256sum -c --quiet - || die "the VictoriaLogs download doesn't match its published checksum."
      tar -xzf "$WORK/vl.tar.gz" -C "$WORK" victoria-logs-prod
      install -m 755 "$WORK/victoria-logs-prod" /usr/local/bin/victoria-logs
      # It stops taking messages rather than fill the disk, and NOCOne says so on System health.
      cat > "$unit" <<UNIT
[Unit]
Description=VictoriaLogs for NOCOne
After=network-online.target

[Service]
User=nocone
Group=nocone
StateDirectory=nocone-logs
ExecStart=/usr/local/bin/victoria-logs -storageDataPath=/var/lib/nocone-logs -httpListenAddr=$VL_ADDR -retentionPeriod=${LOG_DAYS}d -storage.minFreeDiskSpaceBytes=1GB
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
UNIT
    fi
  fi
  run systemctl daemon-reload
  run systemctl enable --now victoria-logs
  if [ "$DRY_RUN" = 1 ]; then
    say "   would set NOCONE_LOGS_URL=http://$VL_ADDR in $ENV_FILE"
  elif grep -q '^NOCONE_LOGS_URL=' "$ENV_FILE"; then
    say "$ENV_FILE names a log store already. Leaving it."
  else
    echo "NOCONE_LOGS_URL=http://$VL_ADDR" >> "$ENV_FILE"
    say "Syslog is kept in the log store from now on. Messages already in PostgreSQL stay there until they age out, and no longer show in searches."
  fi
}

# --- settings --------------------------------------------------------------------------------

primary_address() { ip -4 -o route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1; }

configure() {
  step "Settings"
  if [ -f "$ENV_FILE" ]; then
    say "$ENV_FILE exists. Leaving it, and the database and keys with it."
    return
  fi
  if [ "$DRY_RUN" = 1 ]; then
    say "   would create the database, $ENV_FILE and the encryption key"
    return
  fi
  local db_password
  db_password="$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')"
  sudo -u postgres psql -q -v ON_ERROR_STOP=1 -c "CREATE ROLE nocone LOGIN PASSWORD '$db_password'"
  sudo -u postgres psql -q -v ON_ERROR_STOP=1 -c "CREATE DATABASE nocone OWNER nocone"
  umask 027
  # Syslog, trap and flow listeners stay off until someone decides which networks may reach them.
  cat > "$ENV_FILE" <<ENV
NOCONE_DATABASE_URL=postgres://nocone:$db_password@127.0.0.1:5432/nocone?sslmode=disable
NOCONE_VM_URL=http://127.0.0.1:8429
NOCONE_SECRET_KEY_FILE=/etc/nocone/secret.key
NOCONE_LISTEN=0.0.0.0:$PORT
NOCONE_TLS_CERT=/etc/nocone/tls.crt
NOCONE_TLS_KEY=/etc/nocone/tls.key
NOCONE_COOKIE_SECURE=true
NOCONE_SYSLOG_UDP=
NOCONE_SYSLOG_TCP=
NOCONE_TRAP_LISTEN=
NOCONE_METRIC_SPOOL=/var/lib/nocone/metric-spool
NOCONE_UPDATE_REPO=$REPO
ENV
  [ -z "$TOKEN" ] || echo "NOCONE_UPDATE_TOKEN=$TOKEN" >> "$ENV_FILE"
  [ "$API" = "https://api.github.com" ] || echo "NOCONE_UPDATE_API=$API" >> "$ENV_FILE"
  head -c 32 /dev/urandom | base64 > /etc/nocone/secret.key
}

certificate() {
  step "HTTPS"
  if [ -f "$ENV_FILE" ] && ! grep -q '^NOCONE_TLS_CERT=/etc/nocone/tls.crt$' "$ENV_FILE"; then
    say "This installation's settings don't use a certificate from here, so something else serves HTTPS. Leaving it."
    return
  fi
  if [ -f /etc/nocone/tls.crt ] && [ -f /etc/nocone/tls.key ]; then
    say "A certificate is in place. Leaving it."
  elif [ -n "$DOMAIN" ]; then
    apt_install certbot
    local who=(--register-unsafely-without-email)
    [ -z "$EMAIL" ] || who=(-m "$EMAIL")
    # NOCOne answers on 443 only, so port 80 is free for Let's Encrypt to check the name.
    run certbot certonly --standalone -d "$DOMAIN" --non-interactive --agree-tos "${who[@]}"
    if [ "$DRY_RUN" = 0 ]; then
      # Let's Encrypt keeps certificates where only root reads them. This copies each new one to
      # where the service can, now and at every renewal.
      mkdir -p /etc/letsencrypt/renewal-hooks/deploy
      cat > /etc/letsencrypt/renewal-hooks/deploy/nocone <<HOOK
#!/bin/sh
# Installed by NOCOne's install.sh: gives the service each renewed certificate.
set -e
live=/etc/letsencrypt/live/$DOMAIN
[ -f "\$live/fullchain.pem" ] || exit 0
install -o nocone -g nocone -m 640 "\$live/fullchain.pem" /etc/nocone/tls.crt
install -o nocone -g nocone -m 640 "\$live/privkey.pem" /etc/nocone/tls.key
systemctl try-restart nocone
HOOK
      chmod 755 /etc/letsencrypt/renewal-hooks/deploy/nocone
      /etc/letsencrypt/renewal-hooks/deploy/nocone
    fi
  else
    local names
    names="$(hostname -f 2>/dev/null || hostname),localhost,127.0.0.1"
    [ -z "$(primary_address)" ] || names="$names,$(primary_address)"
    run nocone cert generate --host "$names" --cert /etc/nocone/tls.crt --key /etc/nocone/tls.key
  fi
  [ "$DRY_RUN" = 1 ] && return
  chown -R nocone:nocone /etc/nocone
  chmod 750 /etc/nocone
  chmod 640 /etc/nocone/*
}

start_service() {
  step "Service"
  run systemctl enable nocone
  run systemctl restart nocone
  [ "$DRY_RUN" = 1 ] && return
  local port
  port="$(sed -n 's/^NOCONE_LISTEN=.*:\([0-9]*\)$/\1/p' "$ENV_FILE" | tail -1)"
  for _ in $(seq 1 60); do
    # The certificate is for the server's name, not this address.
    curl -fsk -o /dev/null "https://127.0.0.1:${port:-$PORT}/readyz" 2>/dev/null && return
    curl -fs -o /dev/null "http://127.0.0.1:${port:-$PORT}/readyz" 2>/dev/null && return
    sleep 1
  done
  journalctl -u nocone -n 30 --no-pager >&2 || true
  die "NOCOne was installed but isn't answering. Its last log lines are above."
}

first_administrator() {
  step "Administrator"
  local users=""
  users="$(sudo -u postgres psql -d nocone -Atc 'select count(*) from users' 2>/dev/null || true)"
  if [ -n "$users" ] && [ "$users" != 0 ]; then
    say "This installation already has users. No administrator was added."
    return
  fi
  if [ "$DRY_RUN" = 1 ]; then
    say "   would create the administrator $ADMIN, with a password to change at first sign-in"
    return
  fi
  umask 077
  sudo -u nocone sh -c 'set -a; . /etc/nocone/nocone.env; exec nocone user create --username "$1" --platform-admin' _ "$ADMIN" > "$PASSWORD_FILE"
  # The generated password only gets someone in once: they choose their own at first sign-in.
  sudo -u postgres psql -q -d nocone -c "UPDATE users SET must_change_password = true WHERE username = '$ADMIN'"
  CREATED_ADMIN=1
}

summary() {
  local listen host port suffix=""
  listen="$(sed -n 's/^NOCONE_LISTEN=//p' "$ENV_FILE" 2>/dev/null | tail -1)"
  port="${listen##*:}"; port="${port:-$PORT}"
  host="${DOMAIN:-$(primary_address)}"
  [ "$port" = 443 ] || suffix=":$port"
  step "Done"
  [ "$DRY_RUN" = 0 ] || { say "That was a dry run. Nothing was changed."; return; }
  local installed
  installed="$(dpkg-query -W -f='${Version}' nocone 2>/dev/null || echo "$PACKAGE_VERSION")"
  case "$listen" in
    127.*|localhost:*)
      say "NOCOne $installed is running on $listen, behind this server's own web server." ;;
    *)
      say "NOCOne $installed is running at https://${host:-this-server}${suffix}"
      grep -q '^NOCONE_TLS_CERT=/etc/nocone/tls.crt$' "$ENV_FILE" 2>/dev/null && [ ! -d "/etc/letsencrypt/live/${DOMAIN:-none}" ] &&
        say "Its certificate is one NOCOne made for itself, so the browser warns the first time. Run this again with --domain for a trusted one, or put your own in /etc/nocone/tls.crt and tls.key."
      say "If a firewall is on, open port $port$([ -z "$DOMAIN" ] || echo ' and port 80')." ;;
  esac
  # Shown only by the run that made it. After that it is no longer the password anyway.
  if [ "$CREATED_ADMIN" = 1 ]; then
    say "Sign in as $ADMIN with this password, then choose your own:"
    sed -n 's/^Generated password, shown once: /   /p' "$PASSWORD_FILE"
    say "It is also in $PASSWORD_FILE, which you can delete once you have signed in."
  fi
  say "Back up /etc/nocone/secret.key somewhere else: without it, stored device credentials can't be read."
  say "Later versions are installed from Settings, Updates."
}

main() {
  parse_args "$@"
  check_system
  [ "$DRY_RUN" = 0 ] || say "Dry run: nothing is changed."
  WORK="$(mktemp -d)"
  trap 'rm -rf "$WORK"' EXIT
  install_tools
  fetch_package
  install_database
  install_package
  install_metric_store
  configure
  install_log_store
  certificate
  start_service
  first_administrator
  summary
}

# Sourced by its tests, which call the functions one at a time.
if [ "${NOCONE_INSTALL_TEST:-}" != 1 ]; then
  main "$@"
fi

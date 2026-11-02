#!/bin/sh
# Creates the service account on first install.
set -e
if ! getent passwd nocone >/dev/null; then
  useradd --system --home-dir /var/lib/nocone --shell /usr/sbin/nologin nocone
fi

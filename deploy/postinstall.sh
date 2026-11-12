#!/bin/sh
# Turns on the watcher that lets an installation update itself from its settings page.
set -e
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  systemctl enable --now nocone-update.path || true
fi

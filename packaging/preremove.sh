#!/bin/sh
set -eu

if [ "${1:-}" = "remove" ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl stop files.service >/dev/null 2>&1 || true
  systemctl disable files.service >/dev/null 2>&1 || true
fi

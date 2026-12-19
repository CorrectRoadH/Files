#!/bin/sh
set -eu

if ! getent group files >/dev/null 2>&1; then
  addgroup --system files
fi

if ! getent passwd files >/dev/null 2>&1; then
  adduser --system --ingroup files --home /var/lib/files --no-create-home \
    --shell /usr/sbin/nologin --gecos "Files file manager" files
fi

install -d -m 0750 -o root -g files /etc/files
if [ -f /etc/files/files.env ]; then
  chown root:files /etc/files/files.env
  chmod 0640 /etc/files/files.env
fi

install -d -m 0750 -o files -g files /var/lib/files
install -d -m 0700 -o files -g files /var/lib/files/data
install -d -m 0700 -o files -g files /var/lib/files/db

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  if systemctl is-active --quiet files.service; then
    systemctl restart files.service
  fi
fi

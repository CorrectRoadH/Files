#!/bin/sh
set -eu

HOME="$(mktemp -d)"
export HOME
export FILES_HOST="127.0.0.1"
export FILES_PORT="43217"
export FILES_ROOT="$HOME/Files"
export FILES_ADMIN="admin"
export FILES_PASSWORD="smoke-test-password-123"

mkdir -p "$FILES_ROOT"
files >"$HOME/server.log" 2>&1 &
pid=$!
trap 'kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; rm -rf "$HOME"' EXIT

for _ in $(seq 1 40); do
  if curl -fsS "http://127.0.0.1:$FILES_PORT/readyz" >/dev/null 2>&1; then
    curl -fsS "http://127.0.0.1:$FILES_PORT/healthz" | grep -q '"ok"'
    curl -fsS "http://127.0.0.1:$FILES_PORT/" | grep -q 'id="root"'
    test -s "$HOME/.local/state/files/files.sqlite"
    exit 0
  fi
  kill -0 "$pid" 2>/dev/null || break
  sleep 0.5
done

cat "$HOME/server.log" >&2
exit 1

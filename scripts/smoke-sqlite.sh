#!/usr/bin/env bash
set -euo pipefail

# Zero-config single-host smoke test: embedded defaults only (SQLite + no Redis
# + local filesystem media), 0 credits, completes in a few seconds.
#
# Usage:
#   ./scripts/smoke-sqlite.sh [path/to/suno2api-server]

start_ts=$(date +%s)
repo_root=$(cd "$(dirname "$0")/.." && pwd)
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/suno2api-smoke.XXXXXX")
log_file="$tmpdir/server.log"
server_pid=""

dump_log() {
  if [[ -f "$log_file" ]]; then
    echo "=== server log ===" >&2
    cat "$log_file" >&2
    echo "==================" >&2
  fi
}

cleanup() {
  if [[ -n "$server_pid" ]] && kill -0 "$server_pid" 2>/dev/null; then
    kill -TERM "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  rm -rf "$tmpdir"
}
trap cleanup EXIT

if [[ $# -ge 1 && -n "$1" ]]; then
  bin=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
  if [[ ! -x "$bin" ]]; then
    echo "error: server binary not executable: $bin" >&2
    exit 1
  fi
else
  bin="$tmpdir/suno2api-server"
  echo "Building server binary..."
  (
    cd "$repo_root"
    CGO_ENABLED=0 go build -tags "${GO_TAG:-aacfdk,mp3lame}" -o "$bin" ./cmd/server
  )
fi

port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
base_url="http://127.0.0.1:${port}"

# Launch from tmpdir with a clean environment: no PG / Redis / S3 / secret env
# vars so the server runs strictly on embedded zero-config defaults under ./data.
(
  cd "$tmpdir"
  exec env -i \
    PATH="$PATH" \
    HOME="$tmpdir" \
    SUNO2API_HTTP_ADDR="127.0.0.1:${port}" \
    SUNO2API_METRICS_ADDR="" \
    "$bin"
) >"$log_file" 2>&1 &
server_pid=$!

# Poll /api/health until 200 OK (up to 30s).
ready=0
for _ in $(seq 1 150); do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    echo "error: server exited before becoming healthy" >&2
    dump_log
    exit 1
  fi
  health_body=$(curl -sS --max-time 2 -w '\n%{http_code}' "${base_url}/api/health" 2>/dev/null || true)
  health_code="${health_body##*$'\n'}"
  if [[ "$health_code" == "200" ]]; then
    ready=1
    break
  fi
  sleep 0.2
done

if [[ "$ready" -ne 1 ]]; then
  echo "error: timed out waiting for ${base_url}/api/health" >&2
  dump_log
  exit 1
fi

check_status() {
  local path="$1"
  local expected="$2"
  local code
  code=$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' "${base_url}${path}")
  if [[ "$code" != "$expected" ]]; then
    echo "error: GET ${path} returned HTTP ${code}, expected ${expected}" >&2
    dump_log
    exit 1
  fi
}

# 0-credit probes across public health/config and protected control/data planes.
check_status "/api/health" "200"
check_status "/api/auth/config" "200"
check_status "/api/auth/me" "401"
check_status "/v0/tasks/smoke-test" "401"

# Verify graceful shutdown on SIGTERM.
kill -TERM "$server_pid"
stopped=0
for _ in $(seq 1 75); do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    stopped=1
    break
  fi
  sleep 0.2
done

if [[ "$stopped" -ne 1 ]]; then
  echo "error: server did not exit within 15s after SIGTERM" >&2
  dump_log
  exit 1
fi

set +e
wait "$server_pid"
exit_code=$?
set -e
server_pid=""

if [[ "$exit_code" -ne 0 ]]; then
  echo "error: server exited with code ${exit_code} after SIGTERM" >&2
  dump_log
  exit 1
fi

# Verify local SQLite database, auto-generated secret key, and runtime mode.
if [[ ! -s "$tmpdir/data/suno2api.db" ]]; then
  echo "error: SQLite database file was not created at $tmpdir/data/suno2api.db" >&2
  dump_log
  exit 1
fi
if [[ ! -s "$tmpdir/data/secret.key" ]]; then
  echo "error: auto-generated secret key was not created at $tmpdir/data/secret.key" >&2
  dump_log
  exit 1
fi
for expected in 'db_dialect=sqlite3' 'redis_enabled=false' 'local_storage_dir=./data/media'; do
  if ! grep -Fq "$expected" "$log_file"; then
    echo "error: expected startup log to contain '$expected'" >&2
    dump_log
    exit 1
  fi
done

# Scan server logs for fatal errors or SQLite lock contention.
if grep -Eni 'panic|nil pointer|SQLITE_BUSY|database is locked' "$log_file" >&2; then
  echo "error: fatal error or SQLite lock contention found in server log" >&2
  dump_log
  exit 1
fi

elapsed=$(( $(date +%s) - start_ts ))
echo "SQLite single-host smoke test passed in ${elapsed}s."

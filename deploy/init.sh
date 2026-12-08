#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${SCRIPT_DIR}/.env"
EXAMPLE_FILE="${SCRIPT_DIR}/.env.example"

FORCE=0
if [[ "${1:-}" == "--force" ]]; then
  FORCE=1
fi

if [[ -f "${ENV_FILE}" && "${FORCE}" != "1" ]]; then
  echo "Error: ${ENV_FILE} already exists. Refusing to overwrite existing secrets." >&2
  echo "Pass --force to regenerate (WARNING: changing SUNO2API_AUTH_SECRET_KEY invalidates encrypted DB secrets)." >&2
  exit 1
fi

if ! command -v openssl >/dev/null 2>&1; then
  echo "Error: openssl is required to generate random secrets." >&2
  exit 1
fi

SECRET_KEY="$(openssl rand -base64 48 | tr -d '\n')"
PG_PASS="$(openssl rand -hex 24)"
REDIS_PASS="$(openssl rand -hex 24)"
RUSTFS_PASS="$(openssl rand -hex 24)"
ADMIN_PASS="$(openssl rand -base64 18 | tr -dc 'A-Za-z0-9' | head -c 20)"

cp "${EXAMPLE_FILE}" "${ENV_FILE}"

set_kv() {
  local key="$1"
  local val="$2"
  local tmp
  tmp="$(mktemp)"
  awk -v k="${key}" -v v="${val}" '
    BEGIN { replaced = 0 }
    index($0, k "=") == 1 { print k "=" v; replaced = 1; next }
    { print }
    END { if (!replaced) print k "=" v }
  ' "${ENV_FILE}" > "${tmp}"
  mv "${tmp}" "${ENV_FILE}"
}

set_kv "SUNO2API_AUTH_SECRET_KEY" "${SECRET_KEY}"
set_kv "POSTGRES_PASSWORD" "${PG_PASS}"
set_kv "REDIS_PASSWORD" "${REDIS_PASS}"
set_kv "RUSTFS_SECRET_KEY" "${RUSTFS_PASS}"
set_kv "SUPERUSER_EMAIL" "admin@example.com"
set_kv "SUPERUSER_PASSWORD" "${ADMIN_PASS}"

chmod 600 "${ENV_FILE}"

cat <<EOF
Generated ${ENV_FILE} (mode 600).

Initial Super Administrator (used only on an empty database):
  Email:    admin@example.com
  Password: ${ADMIN_PASS}

Built-in RustFS S3 Credentials (when COMPOSE_PROFILES includes rustfs):
  Access Key: suno2api
  Secret Key: ${RUSTFS_PASS}

Next steps:
  1. Review ${ENV_FILE} (set SUNO2API_AUTH_COOKIE_SECURE=true behind HTTPS,
     adjust COMPOSE_PROFILES if using external S3 or enabling MCP).
  2. Start the stack:
       cd "${SCRIPT_DIR}" && docker compose up -d
  3. Open http://<your-host>:8000 and sign in, then configure Object Storage
     under System Settings (see deploy/README.md).
EOF

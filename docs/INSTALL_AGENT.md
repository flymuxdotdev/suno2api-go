# Suno2API install runbook for AI agents

You are an AI agent installing Suno2API on the user's server. Follow this runbook step by step. Reply to the user in the language they write in. Human-readable guides with more explanation: [English](INSTALL.md) · [简体中文](INSTALL_CN.md) · [日本語](INSTALL_JA.md).

Scope: deploy Suno2API and get it to the point where the admin console works and object storage is configured. Do not go further unless the user asks.

## Rules

- Run read-only checks before changing anything. Show the user each command that changes the system (installing packages, writing files outside the checkout, opening ports, starting services) before you run it.
- Never print secrets from `.env` into chat beyond what the user needs: the initial administrator email and password once, at the end.
- Never run `bash init.sh --force` and never change `SUNO2API_AUTH_SECRET_KEY` on an existing deployment: data encrypted with the old key becomes unreadable.
- Durations in configuration are seconds strings such as `"900s"`. `"15m"` fails at startup.
- The stop timeout of the service must be at least 240 seconds (Compose already sets `stop_grace_period: 4m`; `docker run --stop-timeout 240`; systemd `TimeoutStopSec=240`).
- Do not commit or push anything to the repository.

## Step 1: Inspect the host

```bash
uname -sm
docker version --format '{{.Server.Version}}'   # need 20.10+
docker compose version                          # need Compose v2
command -v openssl git
ss -ltn 2>/dev/null | grep -E ':(8000|8090|9000|9001)\b' || true   # ports already in use
```

If Docker or Compose v2 is missing, ask the user whether to install them, or whether to use the binary method instead (Step 3B).

## Step 2: Ask the user (only what you cannot detect)

Ask these together, offering the default in brackets:

1. Public address: a domain served over HTTPS, or plain `http://<server-ip>` [plain IP for testing].
2. Object storage: the built-in RustFS, or external S3 / R2 / OSS / Qiniu [built-in RustFS].
3. MCP server for AI clients [no].
4. Existing PostgreSQL / Redis to reuse [no: use the bundled ones].

If the user wants an existing PostgreSQL / Redis, use Step 3B or the `docker run` method in the human guide instead of Compose.

## Step 3A: Docker Compose (default)

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy
bash init.sh        # writes deploy/.env (mode 600); prints the admin email/password and RustFS keys
```

Edit `deploy/.env` according to the answers:

| Answer | Set in `.env` |
|--------|---------------|
| External object storage | `COMPOSE_PROFILES=` (remove `rustfs`) |
| MCP wanted | add `mcp`: `COMPOSE_PROFILES=rustfs,mcp` or `COMPOSE_PROFILES=mcp` |
| HTTPS domain via a reverse proxy on this host | `BIND_HOST=127.0.0.1`, `SUNO2API_AUTH_COOKIE_SECURE=true`, `SUNO2API_HTTP_TRUSTED_PROXIES=172.16.0.0/12`, and with RustFS `RUSTFS_BIND_HOST=127.0.0.1` |
| Plain HTTP | keep `SUNO2API_AUTH_COOKIE_SECURE=false` (with `true`, sign-in will not stick over HTTP) |

Start and verify:

```bash
docker compose up -d
docker compose ps                              # wait until suno2api is "healthy" and suno2api-init "exited (0)"
curl -fsS http://127.0.0.1:8000/api/health     # expect {"status":"ok"}
```

If `suno2api` does not start, read `docker compose logs suno2api-init` and `docker compose logs suno2api`, fix the cause, and run `docker compose up -d` again.

## Step 3B: Binary with systemd (no Docker)

Requires PostgreSQL 15+, Redis 7+ and S3-compatible storage the user already has; ask for the connection details. Follow section 5 of [INSTALL.md](INSTALL.md#5-pre-built-binaries) exactly: download the release for this OS/arch, write `/etc/suno2api.env` (mode 600) with a fresh `SUNO2API_AUTH_SECRET_KEY` (`openssl rand -base64 48`), run `create-superuser`, install the systemd unit with `TimeoutStopSec=240`, then:

```bash
sudo systemctl enable --now suno2api
curl -fsS http://127.0.0.1:8000/api/health     # expect {"status":"ok"}
```

## Step 4: HTTPS (only if the user chose a domain)

Configure the user's reverse proxy for the domain → `127.0.0.1:8000` using section 8 of [INSTALL.md](INSTALL.md#8-https-and-reverse-proxies). It needs `client_max_body_size 82m`, `proxy_request_buffering off`, `proxy_buffering off`, `proxy_read_timeout 300s` and `proxy_set_header Host $host`. With the built-in RustFS, also give RustFS its own domain → `127.0.0.1:9000`, keeping the Host header (presigned URLs are signed over it). Apply the `.env` changes from Step 3A and run `docker compose up -d`.

Verify through the proxy: `curl -fsS https://<domain>/api/health`.

## Step 5: Object storage

This is done in the admin console, so tell the user exactly what to enter under **System Settings → Object storage** (Chinese console: 系统设置 → 对象存储).

With the built-in RustFS, read the values from `deploy/.env`:

| Field | Value |
|-------|-------|
| Provider | S3-compatible |
| Endpoint | `http://rustfs:9000` |
| Public endpoint URL | `https://<rustfs-domain>` with HTTPS, otherwise `http://<server-ip>:9000`; must be reachable by clients, never `rustfs:9000` or `127.0.0.1` |
| Bucket | `suno2api`, with **Create bucket if missing** on |
| Access key / Secret key | `RUSTFS_ACCESS_KEY` / `RUSTFS_SECRET_KEY` |
| Bucket lookup | Path-style |

With external storage, the user enters their provider's endpoint, bucket and keys. Ask them to use the connection test on that page.

## Step 6: Hand over

Tell the user, briefly:

- The console URL, and the initial administrator email and password (from the `init.sh` output or `SUPERUSER_*` in `deploy/.env`); ask them to change the password after signing in.
- That `deploy/.env`, above all `SUNO2API_AUTH_SECRET_KEY`, must be backed up somewhere safe.
- The MCP endpoint `http(s)://<host>:8090/mcp`, if enabled.
- Next steps in the console: add Suno accounts under **Accounts** (exported with the Suno Cookie Exporter extension, `tools/suno-cookie-exporter/`) and create a key under **API Keys**.

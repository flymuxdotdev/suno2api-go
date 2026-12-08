# Deploying Suno2API with Docker Compose

This directory provides a self-contained, production-ready Docker Compose stack for running Suno2API (and optionally built-in RustFS S3 storage and the standalone MCP server).

> **Note:** The repository root's `docker-compose.yml` is reserved for local development (`make dev-up`) and CI. Use `deploy/docker-compose.yml` for actual deployments.

## 1. Quick Start

```bash
cd deploy

# Generate .env with random encryption key, DB/Redis/RustFS passwords, and initial superuser credentials
bash init.sh

# Review .env if needed (e.g. set SUNO2API_AUTH_COOKIE_SECURE=true behind HTTPS)
# Start all services
docker compose up -d
```

On first boot, `suno2api-init` automatically applies database migrations and creates the initial super administrator from `SUPERUSER_EMAIL` / `SUPERUSER_PASSWORD` **only when the `users` table is empty** (`create-superuser -if-no-users`). Subsequent restarts leave existing accounts untouched.

> Prefer creating the administrator interactively? Clear `SUPERUSER_EMAIL` and `SUPERUSER_PASSWORD` in `.env`, start the stack, and run:
> ```bash
> docker compose exec -it suno2api ./server -conf /data/conf create-superuser
> ```

## 2. Configure Object Storage (Required for Generated Audio & Covers)

Sign in to the Admin Console at `http://<your-host>:8000` and open **System Settings → Object Storage**:

### Using the Built-in RustFS (`COMPOSE_PROFILES=rustfs`, enabled by default)

- **Provider**: `S3-compatible`
- **Endpoint** (internal, used by `suno2api` container): `http://rustfs:9000`
- **Public Endpoint** (external, used in presigned download URLs returned to clients/browsers): `http://<your-server-ip-or-domain>:9000` (or your HTTPS reverse-proxy domain)
- **Bucket**: `suno2api` (keep **Create bucket if missing** enabled)
- **Access Key / Secret Key**: `RUSTFS_ACCESS_KEY` / `RUSTFS_SECRET_KEY` from `.env`
- **Bucket Lookup**: `Path-style`

### Using External S3 / Cloudflare R2 / Aliyun OSS / Qiniu Kodo

1. Remove `rustfs` from `COMPOSE_PROFILES` in `.env` (leave empty or set `COMPOSE_PROFILES=mcp`).
2. Start or reload with `docker compose up -d --remove-orphans`.
3. Configure your external object storage credentials in **System Settings → Object Storage**.

## 3. Enable the MCP Server (Optional)

Add `mcp` to `COMPOSE_PROFILES` in `.env` (for example `COMPOSE_PROFILES=rustfs,mcp` or `COMPOSE_PROFILES=mcp`), then run:

```bash
docker compose up -d
```

The Streamable HTTP MCP endpoint is exposed at `http://<your-host>:8090/mcp`.

## 4. Upgrading

Pull the latest images and recreate containers smoothly (`stop_grace_period: 4m` ensures in-flight Suno tasks drain before shutdown, and migrations run safely with a PostgreSQL advisory lock):

```bash
cd deploy
docker compose pull
docker compose up -d
```

To pin a specific release, set `SUNO2API_VERSION=v0.1.0-rc.20` in `.env` before running `docker compose pull && docker compose up -d`.

## 5. Reverse Proxy Notes (Nginx / Caddy)

- Set `SUNO2API_AUTH_COOKIE_SECURE=true` and `SUNO2API_HTTP_TRUSTED_PROXIES` (e.g. `172.16.0.0/12` or your proxy IP) in `.env`.
- Allow uploads up to **80 MiB** for `POST /v0/files` (e.g. `client_max_body_size 82m;` in Nginx).
- Disable response buffering for `/api/admin/suno/accounts/` SSE test streams and `/mcp` Streamable HTTP endpoints (`proxy_buffering off;`).
- Keep `SUNO2API_AUTH_SECRET_KEY` backed up securely — changing it makes encrypted database credentials (Suno cookies, S3/SMTP/SSO keys) unreadable.

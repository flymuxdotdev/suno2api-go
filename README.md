<div align="center">

<img src="webui/src/assets/brand/suno2api-mark.png" alt="Suno2API Logo" width="128" />

# Suno2API

<p>
  <a href="https://golang.org/"><img src="https://img.shields.io/badge/Go-1.26-00ADD8.svg" alt="Go" height="20" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB.svg" alt="React" height="20" /></a>
  <a href="https://www.postgresql.org/"><img src="https://img.shields.io/badge/PostgreSQL-15+-336791.svg" alt="PostgreSQL" height="20" /></a>
  <a href="https://redis.io/"><img src="https://img.shields.io/badge/Redis-7+-DC382D.svg" alt="Redis" height="20" /></a>
  <a href="https://www.docker.com/"><img src="https://img.shields.io/badge/Docker-Ready-2496ED.svg" alt="Docker" height="20" /></a>
  <a href="#mcp-server"><img src="https://img.shields.io/badge/MCP-Streamable%20HTTP-7C3AED.svg" alt="MCP Server" height="20" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue.svg" alt="License" height="20" /></a>
</p>

**Self-Hosted Multi-Account Suno API Gateway Platform**

English | [中文](README_CN.md) | [日本語](README_JA.md)

</div>

## ⚠️ Important Notice

Please read the following carefully before using this project:

- **🚨 Terms of Service Risk**: Using this project may violate the Terms of Service of Suno and other upstream providers. Please review the relevant providers' user agreements before use; all risks arising from such use are borne solely by the user.
- **⚖️ Compliant Use**: Use this project only in compliance with the laws and regulations of your country or region (including copyright, voice likeness/consent, and AI-generated content regulations). Any unlawful use is strictly prohibited.
- **📖 Disclaimer**: This project is provided for technical learning and research purposes only. The authors assume no liability for account bans, credit loss, service interruptions, data loss, or any other direct or indirect damages resulting from the use of this project.
- **🚫 No Commercial Authorization**: The developers of this project have never authorized any individual or organization to conduct any form of commercial operation based on this project. Any commercial activity conducted in the name of or based on this project is unrelated to this project and its developers, and all resulting disputes, losses, and legal liabilities shall be borne solely by the party conducting such activity.

<!--
## ❤️ Sponsors

<details open>
<summary>Click to collapse</summary>

<table>
<tr>
<td width="180" align="center"><a href="http://suno2api.com"><img src="webui/src/assets/brand/suno2api-logo.webp" alt="Suno2API" width="150"></a></td>
<td>Thanks to <a href="http://suno2api.com">Suno2API (suno2api.com)</a> for sponsoring this project!</td>
</tr>
</table>

</details>
-->

## Overview

Suno2API is a self-hosted, multi-replica API gateway for Suno. Clients call a single stable, `/v0/`-style unified async REST API using gateway-issued API keys, while the server centrally manages upstream Suno accounts, session refresh, credit tracking, intelligent scheduling, failover, asynchronous media ingestion to S3-compatible object storage, and voice cloning portability.

## Features

- **Upstream Account Pool** — Centrally manage multiple Suno accounts (web OAuth / Clerk sessions) with on-demand JWT refresh, 5-minute billing/credit cache, health tracking, and a companion Chrome extension ([`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)) for exporting account cookies.
- **Smart Scheduling & Failover** — Priority and balanced selection, per-account proxy binding (HTTP/HTTPS/SOCKS5), three-dimensional cooldowns (fault/rate-limit, credits, and independent WAV download quota), and resource affinity routing so follow-up operations stay on the owning account.
- **Unified `/v0/` Data Plane & `Suno-API` Compatibility** — Clean `/v0/`-style REST API covering music generation, covers, extensions, full-song, infill, mashups, add vocals, add instrumental, stems, MIDI transcription, lyrics generation, style upsampling, audio waveform & analysis, lyrics alignment, lossless/transcoded WAV downloads (including external migrated clip IDs), sounds, speech, audio/MIDI uploads, and voice cloning (from recordings or generated clips). Also provides a built-in [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) compatible layer (`/suno/submit/{action}`, `/suno/fetch`, `/suno/fetch/{id}`) with gateway-wide global model mapping.
- **Standalone MCP Server** — Stateless **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) server ([`cmd/mcp`](cmd/mcp)) exposing up to 29 Suno tools (generation, covers, extensions, stems, MIDI, lyrics, waveform/analysis, uploads, voice cloning, and blocking `task-wait`) for Claude Code, Cursor, and any MCP client — see [MCP Server](#mcp-server).
- **Async Clip Pipeline & Object Storage** — Non-blocking generation powered by Asynq background workers; generated audio and cover art are ingested into any S3-compatible object store (RustFS, MinIO, AWS S3, Cloudflare R2, OSS, COS) and served via presigned URLs.
- **Account-Independent Voice Cloning** — Gateway-managed voice IDs (from verified recordings or extracted from generated clips via `/v0/voices/from-audio`) outlive individual upstream accounts and automatically rebuild onto another healthy account when the original account becomes unavailable. The cloning provider configured under **System Settings → Voice Cloning** reads Suno's verification phrase for a rebuild: Volcengine (Doubao) or SiliconFlow (IndexTTS-2, cloned in-request with nothing kept on the provider's side and no transcript of the sample wanted; it clones in zh and en, and a voice recorded in another language is rebuilt with an English phrase, since a voice is its timbre whatever was said; the international endpoint `api.siliconflow.com` by default, changeable for a `.cn` account). Each rebuild is billed for one phrase.
- **Client API Keys** — Issue, group, rotate, enable, and disable client API keys, with per-key call statistics, per-request usage logs and attempt-level tracing. The gateway charges no client: keys have no quotas.
- **Multi-Replica Ready** — Horizontally scalable stateless API instances backed by PostgreSQL and Redis (Standalone, Sentinel, or Cluster), with distributed refresh locks and deduplicated periodic tasks.
- **Admin Console & IAM** — Embedded React 19 management console with role-based permissions (RBAC), OpenID Connect (OIDC) SSO, Prometheus metrics (`/metrics`), and authenticated Swagger UI (`/swagger`).

## Screenshots

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/dashboard.png" alt="Dashboard" />
      <br />
      <sub><b>Dashboard</b> — Task volume, success rate, credit trends, and top keys</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/accounts.png" alt="Account Pool" />
      <br />
      <sub><b>Account Pool</b> — Multi-account health, credits, proxies, and cooldowns</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/api-keys.png" alt="API Keys" />
      <br />
      <sub><b>API Keys</b> — Client key issuance, grouping, and usage statistics</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/screenshots/en/usage-logs.png" alt="Usage Logs" />
      <br />
      <sub><b>Usage Logs</b> — Per-request tracing with account failover chains</sub>
    </td>
  </tr>
</table>

## Tech Stack

| Component | Technology |
|-----------|------------|
| Backend | Go 1.26, Kratos v3, Ent, Asynq |
| Frontend | React 19, Vite, TanStack Router / Query, shadcn/ui, Tailwind CSS v4 |
| Database | PostgreSQL 15+ (versioned Atlas / Goose migrations) |
| Cache / Queue | Redis 7+ (Standalone / Sentinel / Cluster) |
| Object Storage | S3-compatible (RustFS, MinIO, AWS S3, R2, OSS, COS) |
| MCP Server | Stateless Streamable HTTP (`modelcontextprotocol/go-sdk`), 18 / 29 Suno tools |

---

## API Overview

Client applications authenticate against the `/v0/` data plane with `Authorization: Bearer <api_key>`:

```bash
# Submit a music generation request
curl -X POST http://localhost:8000/v0/audio \
  -H "Authorization: Bearer <your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{
    "description": "Upbeat synthwave track for late-night coding",
    "instrumental": true
  }'

# Poll task status and retrieve clips with presigned media URLs
curl http://localhost:8000/v0/tasks/<task_id> \
  -H "Authorization: Bearer <your-api-key>"
```

- **Contract & Scope**: Routes and payload naming follow a Suno `/v0/`-inspired style, **not** strict drop-in compatibility with Suno's official `/v0/` API — treat [`openapi.yaml`](openapi.yaml) as the authoritative contract. Long-running operations uniformly return a `task_id` polled via `GET /v0/tasks/{id}`, the gateway adds extended endpoints (`infill`, `vocals`, `instrumental`, `lyrics`, `styles/upsample`, `waveform`, `voices/from-audio`), and single-account library/social routes (`/v0/me`, `/v0/library`, likes, playlists, workspaces, `GET /v0/voices` list) and `/v0/visuals/*` are intentionally omitted.
- **File Uploads Go Through the Gateway**: `POST /v0/files` takes a `multipart/form-data` `file` (up to 80 MiB, stored as it arrives and `ready` in the reply) or a JSON `file_url` the gateway downloads; clients never talk to the object storage. A reverse proxy in front of the gateway must let such a request through: for nginx, `client_max_body_size 82m;`, `proxy_request_buffering off;` so the file streams through, and `proxy_read_timeout 300s;`.
- **`Suno-API/Suno-API` Compatible Endpoints**: Also exposes `POST /suno/submit/{action}` (`MUSIC` for generation/extension, `LYRICS` for lyrics), `POST /suno/fetch` (batch), and `GET /suno/fetch/{id}` using the same `Authorization: Bearer <api_key>` client keys so existing [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) clients and relays (such as New API) can connect directly. Legacy model names (e.g. `chirp-v3-0`) can be rewritten gateway-wide via **System Settings → Gateway settings → Global model mapping**.
- **New API Task Plugin**: Ships an official New API task plugin ([`plugins/new-api/`](plugins/new-api/README.md), also published on [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases)) exposing the full `/v0/` API, OpenAI Responses protocol, operation-aware billing facts, and `new_api` upstream cascading.
- **Billing Is Yours**: The `/v0/` API reports no credits (no header, no extra credit/usage JSON fields). Bill from the outcome of each task: the operation and the clips that completed. The admin usage logs and dashboard still show the upstream credits each generation cost.
- **API Documentation**: Full OpenAPI documentation is generated in [`openapi.yaml`](openapi.yaml) and served interactively at `/swagger` (requires an authenticated admin session).

---

## MCP Server

Suno2API ships a standalone, stateless **Streamable HTTP** MCP server ([`cmd/mcp`](cmd/mcp), [`Dockerfile.mcp`](Dockerfile.mcp)) in front of the `/v0/` gateway so AI coding assistants and agents (Claude Code, Cursor, Windsurf, etc.) can generate, edit, poll, and download Suno music directly.

- **Pass-Through Auth**: No API key is stored on the MCP server — every tool call forwards the client's `Authorization: Bearer <api_key>` header straight to the upstream `/v0/` gateway.
- **Tool Profiles**:
  - `gateway` *(default, 18 tools)* — Works identically with both direct `suno2api-go` and New API relays ([`plugins/new-api/`](plugins/new-api/README.md)): `audio-create`, `audio-covers-create`, `audio-extensions-create`, `audio-full-song`, `audio-infill-create`, `audio-mashups-create`, `audio-vocals-create`, `audio-instrumental-create`, `audio-stems-create`, `audio-midi`, `sounds-create`, `speech-create`, `voice-from-audio`, `lyrics-create`, `styles-upsample`, `task-retrieve`, `task-wait`, `audio-download`.
  - `direct` *(30 tools)* — Adds 12 direct `suno2api-go` tools: `audio-retrieve`, `audio-wait`, `audio-analysis`, `audio-lyrics-alignment`, `audio-waveform`, `file-create`, `file-retrieve`, `audio-upload`, `midi-upload`, `voice-retrieve`, `voice-phrase`, `voice-create`.
  - Also includes a `getting-started` prompt guiding agents through `audio-create` → `task-wait` → follow-up/download.

### Deploy the MCP Server

Pre-built multi-architecture images (`linux/amd64`, `linux/arm64`) are published to GHCR on each release (`ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`), and pre-built binaries (`suno2api-mcp_<version>_<os>_<arch>`) are attached to [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases).

**Option 1: Docker (Recommended):**

```bash
docker pull ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# Direct mode (against suno2api-go, 30 tools)
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://suno.example.com' \
  -e SUNO2API_MCP_PROFILE='direct' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest

# Or gateway mode (against a New API relay with plugins/new-api installed, 18 tools)
docker run -d --name suno2api-mcp \
  --restart unless-stopped \
  -p 8090:8090 \
  -e SUNO2API_MCP_UPSTREAM_URL='https://new-api.example.com/suno2api' \
  -e SUNO2API_MCP_PROFILE='gateway' \
  ghcr.io/flymuxdotdev/suno2api-go-mcp:latest
```

**Option 2: Pre-built Binary:**

```bash
tar -xzf suno2api-mcp_<version>_linux_amd64.tar.gz

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./suno2api-mcp
```

**Option 3: Build from Source:**

```bash
# Local binary (or build image via `docker build -f Dockerfile.mcp -t suno2api-mcp .`)
make build-mcp

SUNO2API_MCP_UPSTREAM_URL='http://127.0.0.1:8000' \
SUNO2API_MCP_PROFILE='direct' \
./bin/suno2api-mcp
```

The MCP endpoint listens on `http://127.0.0.1:8090/mcp` and exposes a health probe at `GET /health` (CLI: `./suno2api-mcp healthcheck`). When exposing behind Nginx/Caddy, disable proxy response buffering for `/mcp` so Streamable HTTP responses stream cleanly.

### Connect an MCP Client

**Claude Code:**

```bash
claude mcp add --transport http suno http://127.0.0.1:8090/mcp \
  --header "Authorization: Bearer <your-api-key>"
```

**Cursor / generic Streamable HTTP MCP config:**

```json
{
  "mcpServers": {
    "suno": {
      "url": "http://127.0.0.1:8090/mcp",
      "headers": {
        "Authorization": "Bearer <your-api-key>"
      }
    }
  }
}
```

### MCP Environment Variables

All options can be passed as environment variables or CLI flags (run `./bin/suno2api-mcp -h` for the full list):

| Variable | Default | Description |
|----------|---------|-------------|
| `SUNO2API_MCP_ADDR` | `:8090` | HTTP listen address |
| `SUNO2API_MCP_PATH` | `/mcp` | Streamable HTTP MCP endpoint path |
| `SUNO2API_MCP_UPSTREAM_URL` | `http://127.0.0.1:8000` | Upstream `/v0/` base URL (`suno2api-go` or New API relay) |
| `SUNO2API_MCP_PROFILE` | `gateway` | Tool profile: `gateway` (18 tools) or `direct` (30 tools) |
| `SUNO2API_MCP_WAIT_TIMEOUT` / `_POLL_INTERVAL` | `50s` / `3s` | Max wait duration and polling interval for `task-wait` / `audio-wait` |
| `SUNO2API_MCP_REQUIRE_AUTH_HEADER` | `false` | Require `Authorization: Bearer` on all MCP HTTP calls including `initialize` and `tools/list` |
| `SUNO2API_MCP_CORS_ORIGINS` | `*` | Allowed CORS origins (`*`, comma-separated list, or empty to disable) |

---

## Deployment

### Method 1: Docker Compose / Docker (Recommended)

Pre-built multi-architecture images (`linux/amd64`, `linux/arm64`) are published to GHCR on each release (`ghcr.io/flymuxdotdev/suno2api-go:latest` and `ghcr.io/flymuxdotdev/suno2api-go-mcp:latest`), carrying the embedded Web UI and default [`configs/config.yaml`](configs/config.yaml).

#### Option A: One-Command Stack with Docker Compose (`deploy/`)

The [`deploy/`](deploy/README.md) directory ships a self-contained Compose stack (PostgreSQL 18, Redis 8, optional built-in RustFS S3 storage, optional MCP server, and automatic first-boot superuser bootstrap):

```bash
cd deploy
bash init.sh          # generates .env with random secrets (chmod 600)
docker compose up -d  # starts stack and creates initial admin if DB is empty
```

See [`deploy/README.md`](deploy/README.md) for external S3 / Qiniu / R2 configuration, enabling the `mcp` profile, reverse proxy setup, and zero-downtime upgrades (`docker compose pull && docker compose up -d`).

#### Option B: Standalone `docker run`

#### Prerequisites

- Docker 20.10+
- PostgreSQL 15+
- Redis 7+
- S3-compatible object storage (MinIO, RustFS, AWS S3, Cloudflare R2, etc.)

#### Quick Start

```bash
# 1. Pull the image (or build locally with `docker build -t suno2api .`)
docker pull ghcr.io/flymuxdotdev/suno2api-go:latest

# 2. Generate an encryption key (keep this consistent across all replicas)
SECRET_KEY="$(openssl rand -base64 48)"

# 3. Create the initial super administrator (applies migrations automatically)
docker run --rm -it \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server -conf /data/conf create-superuser

# 4. Run Suno2API
docker run -d --name suno2api \
  --stop-timeout 240 \
  -p 8000:8000 \
  -p 127.0.0.1:9464:9464 \
  -e SUNO2API_AUTH_SECRET_KEY="$SECRET_KEY" \
  -e SUNO2API_AUTH_COOKIE_SECURE='true' \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR='redis:6379' \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

> **Note:** Site public URL, session/token TTLs, Swagger docs toggle, OIDC SSO, mail (SMTP), Captcha solver, object storage (S3), voice cloning, and Suno gateway tuning are all configured live from the Admin Console's **System Settings** after signing in (no restart required). Run `./server -conf /data/conf migrate` as a separate deploy step if you set `SUNO2API_DATABASE_AUTO_MIGRATE=false`.

---

### Method 2: Pre-built Binaries

Download the server or MCP archive for your platform (`suno2api_*` / `suno2api-mcp_*` for `linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64`), the companion Chrome Cookie Exporter extension (`.crx` / `.zip`), and the New API task plugin (`.js` / `.zip`) from [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases).

```bash
tar -xzf suno2api_<version>_linux_amd64.tar.gz

export SUNO2API_AUTH_SECRET_KEY="$(openssl rand -base64 48)"
export SUNO2API_DATABASE_SOURCE='postgres://user:pass@127.0.0.1:5432/suno2api?sslmode=disable'
export SUNO2API_REDIS_ADDR='127.0.0.1:6379'

# Create initial super administrator
./suno2api -conf ./configs create-superuser

# Start the server
./suno2api -conf ./configs
```

---

### Method 3: Build from Source & Local Development

#### Prerequisites

- Go 1.26+
- Node.js 26+ & pnpm 12+ (see [`webui/package.json`](webui/package.json))
- Docker & Docker Compose (for local Postgres, Redis, RustFS S3, and Mailpit)
- `buf` for protobuf code generation (`make init`)

#### Local Development

```bash
# Start local Postgres (:25432), Redis (:26379), S3/RustFS (:29000), Mailpit (:28025)
make dev-up

# Create the first super administrator
make create-superuser

# Run backend (:8000) and Vite Web UI (:5173) together
make dev
```

#### Production Build from Source

```bash
# Build Web UI and embed it into a static pure-Go binary (bin/server)
make build

# Or build API-only without the embedded Web UI
make build-api
```

> **Build Tags Note:** Release builds and `make build` compile with `CGO_ENABLED=0` and `-tags embedwebui,aacfdk`. The `aacfdk` tag enables pure-Go AAC decoding (via `go-mediatoolkit`) required when voice cloning is enabled. Omit `aacfdk` if you do not need AAC decoding or wish to exclude FDK-AAC-derived code from your binary.

---

## Configuration

[`configs/config.yaml`](configs/config.yaml) contains the complete configuration template. Every `${NAME:default}` placeholder can be overridden via the environment variable `SUNO2API_<NAME>`:

| Variable | Default | Description |
|----------|---------|-------------|
| `SUNO2API_AUTH_SECRET_KEY` | *(required)* | 32+ random bytes (`openssl rand -base64 48`); seals secrets stored in Postgres (must match across replicas) |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | Set `true` behind HTTPS |
| `SUNO2API_DATABASE_SOURCE` | local compose Postgres | PostgreSQL DSN (`postgres://user:pass@host:5432/db?sslmode=...`) |
| `SUNO2API_DATABASE_AUTO_MIGRATE` | `true` | Automatically apply pending migrations on startup (advisory-locked) |
| `SUNO2API_REDIS_MODE` | `standalone` | `standalone`, `sentinel`, or `cluster` |
| `SUNO2API_REDIS_ADDR` / `_ADDRS` | `127.0.0.1:26379` | Redis address (or comma-separated addresses for Sentinel/Cluster) |
| `SUNO2API_REDIS_PASSWORD` | *(empty)* | Redis password / ACL credentials |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | *(empty)* | Comma-separated reverse proxy IPs/CIDRs for real client IP extraction |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus metrics listener (empty disables metrics; keep off public internet) |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | Enable embedded Asynq background worker and concurrency |
| `SUNO2API_WORKER_SHUTDOWN_TIMEOUT` | `200s` | How long a stopping instance lets in-flight tasks finish (at least `200s`: a Suno submission cut short is submitted, and charged, again elsewhere). Give the container longer to stop: `docker run --stop-timeout 240`, Compose `stop_grace_period: 4m`, Kubernetes `terminationGracePeriodSeconds: 240` |

### Health & Observability

- **Health Check**: `GET /api/health` (no auth) returns `200 {"status":"ok"}` or `503 {"status":"degraded"}` when Postgres or Redis is unreachable.
- **Metrics**: `server.metrics` exposes Go runtime metrics and per-operation request counters/histograms on `:9464/metrics`.
- **Redis Modes**: Supports `standalone`, `sentinel`, and `cluster` out of the box (verified via `make test-redis-modes`).

---

## Project Structure

```text
suno2api-go/
├── api/                         # Protobuf contracts (iam/v1, suno/v1, suno/v0, suno/sunoapi) & generated stubs
├── cmd/
│   ├── server/                  # Main server entrypoint, CLI commands (migrate, create-superuser, healthcheck)
│   ├── mcp/                     # Standalone Streamable HTTP MCP server in front of /v0/
│   └── migration/               # Atlas schema diff & migration drift checker
├── configs/                     # Default config.yaml with ${ENV:default} placeholders
├── docs/screenshots/            # Admin console screenshots
├── internal/
│   ├── biz/                     # Domain models, usecases, repository & driver interfaces
│   ├── conf/                    # Typed configuration protobuf
│   ├── data/                    # Ent/Postgres, Redis, S3, SMTP, Suno upstream & audio drivers
│   ├── mcp/                     # MCP tools, prompts & /v0/ gateway client
│   ├── pkg/                     # Shared helpers (secure tokens, client IP)
│   ├── server/                  # Kratos HTTP server, dual-plane codecs, Asynq worker, metrics
│   └── service/                 # Control-plane (/api/) and data-plane (/v0/) transport adapters
├── plugins/
│   └── new-api/                 # New API task plugin for the /v0/ gateway
├── tools/
│   ├── suno-cookie-exporter/    # Companion Chrome extension for exporting Suno sessions
│   └── v0-probe/                # Black-box /v0/ synthetic probe CLI suite
├── webui/                       # React 19 + Vite + shadcn/ui admin console
├── docker-compose.yml           # Local Postgres, Redis (standalone/sentinel/cluster), S3 & Mailpit
├── Dockerfile                   # Server image (embedded Web UI)
├── Dockerfile.mcp               # MCP server image
├── openapi.yaml                 # OpenAPI spec generated from the protos
├── LICENSES/                    # Third-party license texts
├── LICENSE                      # Apache License 2.0
└── NOTICE                       # Third-party attributions & copyright notices
```

## Star History

<a href="https://star-history.dera.page/#flymuxdotdev/suno2api-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
   <img alt="Star History Chart" src="https://star-history.dera.page/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
 </picture>
</a>

---

## Sponsorship

If you would like to sponsor the ongoing open-source maintenance of this project, please contact [@dollons](https://t.me/dollons) on Telegram or email [jelixnian@gmail.com](mailto:jelixnian@gmail.com).

---

## License

This project is licensed under the [Apache License 2.0](LICENSE).

Third-party components and attributions are documented in [NOTICE](NOTICE) and [`LICENSES/`](LICENSES/). In particular:

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) is licensed under the **BSD-4-Clause** license ([`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)).
- When built with `-tags aacfdk` (enabled by default in the Makefile, Dockerfile, and release builds), [`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) links a pure-Go port derived from the **Fraunhofer FDK AAC Codec Library for Android** ([`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)), which is permissive (non-copyleft) and grants no patent licenses.

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**If you find this project useful, please give it a star!**

</div>

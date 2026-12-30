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

English | [中文](README_CN.md) | [日本語](README_JA.md) · [Documentation (suno2api.com)](https://suno2api.com) · [Managed Cloud Guide](docs/cloud-fallback.md) · [`llms.txt`](llms.txt)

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

Suno2API is a self-hosted, multi-replica API gateway for Suno. Clients call a single stable, `/v0/`-style unified async REST API using gateway-issued API keys, while the server centrally manages upstream Suno accounts, session refresh, credit tracking, account scheduling, failover, asynchronous media ingestion to object storage, and voice cloning portability.

## Features

- **Dual Upstream Account Pool (`oauth` + `/v0` API Key)** — Centrally manage both self-hosted Suno web OAuth sessions (Clerk JWT refresh, 5-minute billing/credit cache, [`tools/suno-cookie-exporter`](tools/suno-cookie-exporter)) and `/v0` API Key upstreams (such as [HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo) or chained Suno2API instances) in one pool.
- **Account Scheduling & Failover** — Priority and balanced selection, per-account proxy binding (HTTP/HTTPS/SOCKS5), three-dimensional cooldowns (fault/rate-limit, credits, and independent WAV download quota), and resource affinity routing so follow-up operations stay on the owning account.
- **Unified `/v0/` Data Plane & `Suno-API` Compatibility** — Clean `/v0/`-style REST API covering music generation, covers, extensions, full-song, infill, mashups, add vocals, add instrumental, stems, MIDI transcription, lyrics generation, style upsampling, audio waveform & analysis, lyrics alignment, lossless/transcoded WAV downloads (including external migrated clip IDs), sounds, speech, audio/MIDI uploads, and voice cloning (from recordings or generated clips). Also provides a built-in [`Suno-API/Suno-API`](https://github.com/Suno-API/Suno-API) compatible layer (`/suno/submit/{action}`, `/suno/fetch`, `/suno/fetch/{id}`) with gateway-wide global model mapping.
- **Standalone MCP Server** — Stateless **Streamable HTTP** [MCP](https://modelcontextprotocol.io/) server ([`cmd/mcp`](cmd/mcp)) exposing up to 29 Suno tools (generation, covers, extensions, stems, MIDI, lyrics, waveform/analysis, uploads, voice cloning, and blocking `task-wait`) for Claude Code, Cursor, and any MCP client — see [MCP Server](#mcp-server).
- **Async Clip Pipeline & Flexible Media Storage** — Non-blocking generation backed by an embedded database job queue (zero Redis required) or Asynq + Redis for multi-replica scale; generated audio and cover art default to built-in local filesystem storage (`/media/*` signed URLs, 1:1 key mirror with S3) and can hot-switch anytime to any S3-compatible object store (RustFS, MinIO, AWS S3, Cloudflare R2, OSS, COS, UCloud US3, Qiniu Kodo).
- **Voice Cloning & Account-Independent Rebuilding** — Single-account voice enrolment (`GET /v0/voices/phrase`, `POST /v0/voices`, `POST /v0/voices/from-audio`) works out of the box with no external TTS API required. For automatic cross-account rebuilding when an upstream account becomes unavailable, configure **System Settings → Voice Cloning** with Volcengine (Doubao), SiliconFlow (IndexTTS-2), or a self-hosted **OpenAI-compatible** `/audio/speech` TTS server that supports the `references[].audio` data URI extension (HTTP/HTTPS, localhost, or private LAN endpoints with optional API key).
- **Client API Keys** — Issue, group, rotate, enable, and disable client API keys, with per-key call statistics, per-request usage logs and attempt-level tracing. The gateway charges no client: keys have no quotas.
- **Zero-Config Single Host to Multi-Replica Ready** — Runs out of the box as a single static binary or single Docker container (embedded SQLite, DB-backed sessions & jobs, local media storage, auto-persisted `secret.key`), and scales horizontally by plugging in PostgreSQL, Redis (Standalone, Sentinel, or Cluster), and S3-compatible object storage orthogonally.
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
| Database | SQLite (pure Go, zero-config default) or PostgreSQL 15+ (versioned Atlas / Goose migrations) |
| Cache / Queue | Embedded DB jobs & sessions (default) or Redis 7+ (Standalone / Sentinel / Cluster) |
| Object Storage | Local filesystem (`/media/*` signed URLs, default) or S3-compatible (RustFS, MinIO, AWS S3, R2, OSS, COS, UCloud US3, Qiniu Kodo) |
| MCP Server | Stateless Streamable HTTP (`modelcontextprotocol/go-sdk`), 30 Suno tools |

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

- **Pass-Through Auth**: No API key is stored on the MCP server — every tool call forwards the client's `Authorization: Bearer <api_key>` header (or `?token=<api_key>` query parameter for clients that configure auth in the URL) straight to the upstream `/v0/` gateway.
- **30 MCP tools** available both directly and through [New API](plugins/new-api/README.md)
  - `audio-create`, `audio-covers-create`, `audio-extensions-create`, `audio-full-song`, `audio-infill-create`, `audio-mashups-create`, `audio-vocals-create`, `audio-instrumental-create`, `audio-stems-create`, `audio-midi`, `sounds-create`, `speech-create`, `voice-from-audio`, `lyrics-create`, `styles-upsample`, `task-retrieve`, `task-wait`, `audio-download`, `file-create`, `file-retrieve`, `audio-upload`, `midi-upload`, `voice-retrieve`, `voice-phrase`, `voice-create`.
  - `audio-retrieve`, `audio-wait`, `audio-analysis`, `audio-lyrics-alignment`, `audio-waveform`.
  - Also includes a `getting-started` prompt guiding agents through `audio-create` → `task-wait` → follow-up/download.

### Deploy the MCP Server

Run it with Docker Compose (`mcp` profile), Docker or the release binaries; see [MCP server](docs/INSTALL.md#7-mcp-server) in the installation guide for commands and environment variables.

### Connect an MCP Client

**Codex CLI (URL query token):**

```bash
codex mcp add suno --url "http://127.0.0.1:8090/mcp?token=<your-api-key>"
```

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

---

## Deployment

### Zero-Config Single Host (Single Binary or Single Container)

Suno2API runs out of the box with no external PostgreSQL, Redis, or S3 required — state, SQLite database, local media, and the auto-generated `secret.key` are persisted automatically under `./data/`:

**Single binary** (download from [GitHub Releases](https://github.com/flymuxdotdev/suno2api-go/releases)):

```bash
./server create-superuser   # create the initial super administrator
./server                    # starts on http://localhost:8000 using built-in defaults
```

**Single Docker container:**

```bash
# 1. Create the initial super administrator
docker run --rm -it \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest \
  ./server create-superuser

# 2. Start Suno2API (persists DB, media, and secret.key in /app/data;
#    --stop-timeout 240 outlasts the 200s graceful worker drain)
docker run -d --name suno2api \
  --restart unless-stopped \
  --stop-timeout 240 \
  -p 8000:8000 \
  -v suno2api_data:/app/data \
  ghcr.io/flymuxdotdev/suno2api-go:latest
```

Sign in at `http://<your-host>:8000` — local filesystem media storage is active immediately, and you can upgrade any component independently (PostgreSQL, Redis, or S3-compatible object storage) whenever you need multi-replica scale.

### Production / Multi-Replica (Docker Compose)

Quick start with Docker Compose (PostgreSQL + Redis + optional RustFS S3):

```bash
git clone https://github.com/flymuxdotdev/suno2api-go.git
cd suno2api-go/deploy
bash init.sh          # generates .env with random secrets and the initial administrator
docker compose up -d
```

Then sign in at `http://<your-host>:8000` and configure object storage under **System Settings → Object storage**.

The **installation guide** covers every method (Docker Compose, `docker run`, binaries with systemd, building from source), the MCP server, HTTPS and configuration: [English](docs/INSTALL.md) · [简体中文](docs/INSTALL_CN.md) · [日本語](docs/INSTALL_JA.md).

To have an AI assistant such as Claude Code or Codex do the install, point it at the [runbook for AI agents](docs/INSTALL_AGENT.md).

### Local Development

Prerequisites: Go 1.26+, Node.js 26+ & pnpm 12+, and `buf` (`make init`). Docker & Docker Compose are optional (needed only for `make dev-up`, integration tests, and PostgreSQL migrations).

```bash
# Create the first super administrator (uses local SQLite under ./data by default)
make create-superuser

# Run backend (:8000) and Vite Web UI (:5173) together
make dev

# Optional: start Postgres (:25432), Redis (:26379), S3/RustFS (:29000), Mailpit (:28025)
make dev-up
```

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

<a href="https://www.star-history.com/#flymuxdotdev/suno2api-go&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=flymuxdotdev/suno2api-go&type=Date" />
 </picture>
</a>

---

## Contributors

<a href="https://github.com/flymuxdotdev/suno2api-go/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=flymuxdotdev/suno2api-go" alt="Contributors" />
</a>

---

## Official Cloud & Ecosystem

| Project | Role | Description |
|---------|------|-------------|
| **[HUM Music Cloud](https://www.humdock.com/developer?ref=suno2api-repo)** | `Official Managed Cloud` | Turnkey `/v0` Suno API cloud (`https://api.humdock.com`) — zero cookies or proxies needed; call directly or add as an API Key upstream in Suno2API ([guide](docs/cloud-fallback.md)). |
| **[FlyMux](https://flymux.com)** | `Ecosystem` | Unified multi-model LLM API gateway (`https://api.flymux.com`) from the same engineering team. |
| **[suno2api.com](https://suno2api.com)** | `Official Docs` | Architecture overview, API reference, and deployment guides. |

---

## Sponsorship

If you would like to sponsor the ongoing open-source maintenance of Suno2API (including proxy or infrastructure partner slots), visit [suno2api.com/sponsor](https://suno2api.com/sponsor), email [sponsor@suno2api.com](mailto:sponsor@suno2api.com), or contact [@dollons](https://t.me/dollons) on Telegram.

---

## License

This project is licensed under the [Apache License 2.0](LICENSE).

Third-party components and attributions are documented in [NOTICE](NOTICE) and [`LICENSES/`](LICENSES/). In particular:

- [`bogdanfinn/tls-client`](https://github.com/bogdanfinn/tls-client) is licensed under the **BSD-4-Clause** license ([`LICENSES/tls-client-BSD-4-Clause.txt`](LICENSES/tls-client-BSD-4-Clause.txt)).
- When built with `-tags aacfdk` (enabled by default in the Makefile, Dockerfile, and release builds), [`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) links a pure-Go port derived from the **Fraunhofer FDK AAC Codec Library for Android** ([`LICENSES/fdk-aac.txt`](LICENSES/fdk-aac.txt)), which is permissive (non-copyleft) and grants no patent licenses.
- When built with `-tags mp3lame` (enabled by default in the Makefile, Dockerfile, and release builds), [`go-mediatoolkit`](https://github.com/daniel-sullivan/go-mediatoolkit) links a pure-Go MP3 encoder port derived from **LAME** under **LGPL-2.0-or-later** ([`LICENSES/lgpl-2.0.txt`](LICENSES/lgpl-2.0.txt)).

Copyright (c) 2026 The Suno2API Authors

---

<div align="center">

**If you find this project useful, please give it a star!**

</div>

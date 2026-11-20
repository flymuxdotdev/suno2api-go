# Suno2API

Kratos service (HTTP API only, protobuf-first, Wire) with a React admin console
in `webui/`. Conventions for code changes are in [AGENTS.md](AGENTS.md).

## Stack

| Part | Choice |
|---|---|
| Backend | Go · Kratos v3 · Wire · ent |
| Database | PostgreSQL · versioned migrations (Atlas diff → goose files) |
| Cache | Redis (go-redis) |
| Mail | SMTP (STARTTLS / implicit TLS, PLAIN / LOGIN) or console |
| Object storage | Any S3-compatible store (MinIO, S3, R2, OSS, COS, RustFS) via minio-go |
| Frontend | Vite · React 19 · TanStack Router / Query · shadcn/ui · Tailwind v4 |

## Quick start

Needs Go (see `go.mod`), Docker, Node + pnpm (see `webui/.nvmrc` and
`webui/package.json`), and `buf` for code generation (`make init`).

```bash
make dev-up            # Postgres :25432, Redis :26379, S3 :29000 (console :29001), Mailpit :21025 (inbox :28025)
make create-superuser  # first super administrator (applies migrations first)
make run               # API on :8000, Prometheus metrics on :9464; applies pending migrations
make webui-dev         # in another terminal: http://localhost:5173, proxies /api/ to :8000
```

Or `make dev` for all three at once: the services, the API on :8000 and the
web UI on :5173 in one terminal; Ctrl-C stops the API and the web UI.

In development the browser talks only to Vite, so there is no CORS. Mail
lands in Mailpit at http://127.0.0.1:28025.

## Layout

```text
api/                     Protobuf APIs, generated Go bindings
cmd/server/              Server entrypoint (`server migrate` applies migrations)
cmd/migration/           Migration generator / drift check (dev tool)
configs/                 config.yaml; ${ENV:default} placeholders, no secrets
internal/conf/           Config proto
internal/server/         HTTP/gRPC servers, JSON codec, error shape, CSRF guard
internal/server/webui/   Embedded SPA (dist/ is built, not committed)
internal/service/        Transport adapters (DTO ↔ DO)
internal/biz/            Domain models, usecases, repo / mailer / store interfaces
internal/data/           ent, Redis, SMTP and S3 implementations
internal/data/migrations Versioned SQL migrations (embedded)
webui/                   Admin console source
openapi.yaml             Generated OpenAPI document
```

## Database migrations

```bash
# after editing internal/data/ent/schema
make generate                    # regenerate ent and Wire
make migration name=add_users    # writes internal/data/migrations/<ts>_add_users.sql
make migration-check             # fails if the schema has unmigrated changes (CI runs it)
make migrate                     # apply to the configured database
```

The generator replays the existing migrations into a throwaway database on
the compose Postgres (`MIGRATION_DEV_URL` overrides it) and writes only the
difference. Review every generated file. The server applies pending
migrations at startup when `data.database.auto_migrate` is true; with
several instances an advisory lock keeps it safe, or set it false and run
`server -conf <dir> migrate` as a deploy step.

## Commands

```bash
make help              # every target
make api               # regenerate API bindings and openapi.yaml
make gen-client        # api, then the web UI's TypeScript client
make config            # regenerate the config proto
make all               # api + config + go generate (ent, Wire) + go mod tidy
make test              # unit tests
make test-integration  # plus tests against the compose services, plus migration-check
make build             # build webui, then bin/server with the SPA embedded
make build-api         # bin/server without the SPA
```

Frontend checks run from `webui/`: `pnpm lint`, `pnpm format:check`,
`pnpm exec tsc -b`, `pnpm knip`, `pnpm test`, `pnpm build`.

### CI

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs on pushes and
pull requests to `main` (and by hand), in four parallel jobs:

| Job | Checks |
|---|---|
| Go | `gofmt`, `go vet`, build with and without the embedded UI, every Go test including integration, end-to-end and the Redis Sentinel/Cluster tests (against `docker compose --profile redis-modes up`), migration drift |
| Generated code is current | regenerates protos, config, ent, Wire, `go.mod` and the web UI client; fails if anything differs from the commit |
| Web UI | lint, format, types, knip, browser tests (including the i18n sync check), build |
| Docker image builds | `docker build` of the release image (not pushed) |

Locally the same checks are `make test-integration`, `make test-redis-modes`
and the frontend commands above.

## Sign-in and permissions

Accounts, roles and settings live in `api/iam/v1` (sign-in, sessions, single
sign-on, email verification, password reset, users, roles, system
settings), ported from SubStudio:

- Sessions are an opaque token in an HttpOnly, SameSite=Lax cookie; Redis
  holds only its SHA-256 and the expiry slides. Password change or reset,
  and disabling an account, end the affected sessions.
- Single sign-on: one OpenID Connect provider (Casdoor, Keycloak, …),
  configured in System Settings and stored in the database (client secret
  sealed with `auth.secret_key`, never returned). Authorization code flow
  with PKCE, a state bound to the browser by cookie and single-use in
  Redis, and a nonce; ID tokens must be signed with the provider's keys.
  Accounts are linked by issuer + subject (`user_identities`), matched by
  verified email on first sign-in, and optionally created. "Single sign-on
  only" hides the password form; super administrators keep a password way
  in at `/sign-in?password=1`. Register
  `<auth.public_base_url>/api/auth/oidc/callback` at the provider.
- Passwords are argon2id. There is no local two-factor step; strong
  sign-in belongs to the identity provider behind SSO. Sign-in, registration and email endpoints are rate
  limited, and answers do not reveal whether an account exists.
- Permission codes (`resource:action`) are declared in
  `internal/biz/iam.go`. Built-in roles `superadmin` (passes every check)
  and `user` (self-registration default) are created on startup. Nobody
  can grant a permission they lack or manage a more privileged account, and
  the last active super administrator cannot be disabled or demoted.
- Every API operation except the sign-in endpoints needs a session.

## Configuration

[`configs/config.yaml`](configs/config.yaml) is the whole configuration and
is built into the image. Every setting there is written as
`${NAME:default}`; set the environment variable `SUNO2API_NAME` to override
it. Names follow `<SECTION>_<FIELD>` (`HTTP_*`, `METRICS_*`,
`DATABASE_*`, `REDIS_*`, `MAIL_*` / `SMTP_*`, `S3_*`, `AUTH_*`); read the
file for the full list and what each one does. Values are written as in the
file: durations in seconds (`30s`, `3600s`), lists comma-separated,
booleans `true` / `false`. An empty value counts as set (an empty
`SUNO2API_METRICS_ADDR` turns metrics off).

What a deployment usually sets:

| Variable | Default | |
|---|---|---|
| `SUNO2API_AUTH_SECRET_KEY` | none, required | 32+ random bytes (`openssl rand -base64 48`); encrypts secrets the console stores in the database |
| `SUNO2API_AUTH_PUBLIC_BASE_URL` | `http://localhost:5173` | the console's URL, used in email links |
| `SUNO2API_AUTH_COOKIE_SECURE` | `false` | `true` behind HTTPS |
| `SUNO2API_DATABASE_SOURCE` | local compose Postgres | `postgres://user:pass@host:5432/db?sslmode=...` |
| `SUNO2API_REDIS_MODE` / `_ADDR` / `_ADDRS` / `_PASSWORD` | standalone, local compose Redis | see Redis below |
| `SUNO2API_SMTP_HOST` / `_PORT` / `_USERNAME` / `_PASSWORD` / `_SECURITY`, `SUNO2API_MAIL_FROM` | local Mailpit | outgoing mail |
| `SUNO2API_S3_ENDPOINT` / `_ACCESS_KEY` / `_SECRET_KEY` / `_BUCKET` | local compose S3 | object storage |
| `SUNO2API_HTTP_TRUSTED_PROXIES` | empty | your reverse proxies (IPs/CIDRs), so the real client IP is used |
| `SUNO2API_METRICS_ADDR` | `0.0.0.0:9464` | Prometheus endpoint; empty turns it off |
| `SUNO2API_WORKER_ENABLED` / `_CONCURRENCY` | `true` / `10` | background worker in this instance |

A new configuration key gets a placeholder in the same style, so it can be
overridden too.

### Health, client IP, background worker

- `GET /api/health` needs no session and answers 200 `{"status":"ok"}`,
  or 503 `{"status":"degraded"}` when Postgres or Redis does not answer
  within 2 s. It says nothing about which one failed (it may be reachable
  from outside); the server log does. Use it for load balancer and
  container probes.
- Behind a reverse proxy set `server.http.trusted_proxies`
  (`SUNO2API_HTTP_TRUSTED_PROXIES=10.0.0.0/8`). The client address (rate
  limits, session records) is then read from `X-Forwarded-For`, right to
  left, skipping trusted hops; from anyone else the header is ignored, so
  it cannot be forged.
- Email goes through a queue (asynq on the configured Redis, any mode): the
  request only enqueues; the worker sends and retries failures with
  backoff (up to 10 times). The worker also runs daily maintenance
  (pruning expired sessions from users' session indexes). It runs inside
  every instance by default; scheduled jobs are deduplicated across
  instances.

### Metrics

`server.metrics` serves Prometheus metrics on a listener of its own
(default `0.0.0.0:9464`, path `/metrics`), separate from the API port and
without sign-in, so bind or firewall it where only Prometheus reaches it.
Remove the section to turn it off. It exposes Go runtime and process
metrics plus, per API operation:

- `server_requests_code_total{kind, operation, code, reason}`
- `server_requests_seconds{kind, operation}` (histogram)

### Redis

`data.redis.mode` selects the deployment:

| Mode | Settings |
|---|---|
| `standalone` (default) | `addr`, optional `db` |
| `sentinel` | `addrs` = the sentinels, `master_name`, optional `db`, `sentinel_username` / `sentinel_password` |
| `cluster` | `addrs` = some of the nodes (the rest are discovered); `db` must be 0 |

All modes take `username` / `password` (ACL) and `tls`. `addrs` entries may be
comma-separated, so one variable carries the list:

```bash
SUNO2API_REDIS_MODE=cluster SUNO2API_REDIS_ADDRS=10.0.0.1:6379,10.0.0.2:6379 ./bin/server -conf ./configs
```

`make redis-modes-up` starts a local Sentinel (sentinels on :26392, master
`suno2api`) and Cluster (:27001-27003) to try them;
`make test-redis-modes` runs the Redis-backed code against all three.

## Docker

```bash
docker build --build-arg VERSION=$(git describe --tags --always) -t suno2api .
docker run --rm -p 8000:8000 -p 127.0.0.1:9464:9464 \
  -e SUNO2API_AUTH_SECRET_KEY="$(openssl rand -base64 48)" \
  -e SUNO2API_DATABASE_SOURCE='postgres://user:pass@db:5432/suno2api?sslmode=disable' \
  -e SUNO2API_REDIS_ADDR=redis:6379 \
  suno2api
```

The image carries the web UI and `configs/config.yaml` (at
`/data/conf/config.yaml`), so environment variables are enough; mount your
own `/data/conf` to replace the file instead. Run
`server -conf /data/conf migrate` as a separate step when
`SUNO2API_DATABASE_AUTO_MIGRATE=false`.

## License

Apache License 2.0; see [LICENSE](LICENSE). Parts come from MIT-licensed
projects whose notices are kept in [NOTICE](NOTICE).

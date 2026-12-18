# Frontend: built into internal/server/webui/dist, then embedded below.
FROM --platform=$BUILDPLATFORM node:26-alpine AS webui
WORKDIR /src/webui
COPY webui/package.json webui/pnpm-lock.yaml webui/pnpm-workspace.yaml ./
# Node 25+ no longer ships corepack: install the pnpm package.json pins.
RUN npm install -g "$(node -p "require('./package.json').packageManager")" \
    && pnpm install --frozen-lockfile
COPY webui/ ./
ARG VERSION=dev
RUN APP_VERSION=$VERSION pnpm build

FROM --platform=$BUILDPLATFORM golang:1.26 AS builder
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN GOPROXY=$GOPROXY go mod download
COPY . .
COPY --from=webui /src/internal/server/webui/dist ./internal/server/webui/dist
# aacfdk,mp3lame: the pure-Go AAC decoder and LAME MP3 encoder that every
# shipped build carries (see GO_TAG in the Makefile).
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -tags embedwebui,aacfdk,mp3lame -trimpath -ldflags "-s -w -X main.Version=$VERSION -X main.BuildChannel=container" -o /out/server ./cmd/server

FROM debian:stable-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
		ca-certificates \
        netbase \
        && rm -rf /var/lib/apt/lists/ \
        && apt-get autoremove -y && apt-get autoclean -y \
        && groupadd --system --gid 10001 suno2api \
        && useradd --system --uid 10001 --gid suno2api --no-create-home --shell /usr/sbin/nologin suno2api

COPY --from=builder --chown=suno2api:suno2api /out/server /app/server
# Ship project and third-party license notices alongside the binary
# (Apache-2.0 LICENSE/NOTICE, BSD-4-Clause tls-client, Fraunhofer FDK-AAC, LGPL-2.0-or-later LAME, MIT webui).
COPY --chown=suno2api:suno2api LICENSE NOTICE /app/
COPY --chown=suno2api:suno2api LICENSES /app/LICENSES
COPY --chown=suno2api:suno2api webui/LICENSE /app/webui/LICENSE
# The default configuration; override values with SUNO2API_* environment
# variables (see configs/config.yaml), or mount another /data/conf.
COPY --chown=suno2api:suno2api configs/config.yaml /data/conf/config.yaml
# Pre-create writable default data directory for single-container zero-config runs.
RUN mkdir -p /app/data && chown -R suno2api:suno2api /app/data && chmod 0700 /app/data

WORKDIR /app
USER suno2api:suno2api

EXPOSE 8000
# Prometheus scrape endpoint (server.metrics); keep it off the public network.
EXPOSE 9464

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/app/server", "healthcheck"]

# `server -conf /data/conf migrate` applies migrations as a separate step.
CMD ["./server", "-conf", "/data/conf"]

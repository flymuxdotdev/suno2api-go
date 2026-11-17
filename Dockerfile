# Frontend: built into internal/server/webui/dist, then embedded below.
FROM node:26-alpine AS webui
WORKDIR /src/webui
RUN corepack enable
COPY webui/package.json webui/pnpm-lock.yaml webui/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY webui/ ./
ARG VERSION=dev
RUN APP_VERSION=$VERSION pnpm build

FROM golang:1.26 AS builder
ARG VERSION=dev
ARG GOPROXY=https://goproxy.cn,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN GOPROXY=$GOPROXY go mod download
COPY . .
COPY --from=webui /src/internal/server/webui/dist ./internal/server/webui/dist
RUN CGO_ENABLED=0 go build -tags embedwebui -ldflags "-X main.Version=$VERSION" -o /out/server ./cmd/server

FROM debian:stable-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
		ca-certificates  \
        netbase \
        && rm -rf /var/lib/apt/lists/ \
        && apt-get autoremove -y && apt-get autoclean -y

COPY --from=builder /out/server /app/server

WORKDIR /app

EXPOSE 8000
# Prometheus scrape endpoint (server.metrics); keep it off the public network.
EXPOSE 9464
VOLUME /data/conf

# `server -conf /data/conf migrate` applies migrations as a separate step.
CMD ["./server", "-conf", "/data/conf"]

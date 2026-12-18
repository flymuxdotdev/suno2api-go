GOHOSTOS:=$(shell go env GOHOSTOS)
GOPATH:=$(shell go env GOPATH)
VERSION=$(shell git describe --tags --always --dirty)
# auth.secret_key has no default; local runs use this unless the
# environment already sets SUNO2API_AUTH_SECRET_KEY. Development only.
export SUNO2API_AUTH_SECRET_KEY ?= dev-only-insecure-secret-key-change-me-0000
# Voice cloning decodes the AAC that phones record, and go-mediatoolkit
# keeps its AAC decoders behind a build tag. Every build and test here
# carries it; a build without it still runs, but refuses M4A, MP4 and ADTS
# recordings (the server says so at startup when voice cloning is on).
GO_TAG ?= aacfdk,mp3lame
# The binaries are static and pure Go, as the Dockerfile and the release
# builds make them. With cgo on, go-mediatoolkit would link its C reference
# codecs instead of its Go ones, and a C compiler would be needed; this way
# none is, and what is tested is what ships.
export CGO_ENABLED := 0

.PHONY: init
# install the code generators
init:
	go install github.com/bufbuild/buf/cmd/buf@latest

.PHONY: config
# generate internal proto
config:
	buf generate --template buf.gen.config.yaml

.PHONY: api
# generate api proto
api:
	buf generate --template buf.gen.yaml

.PHONY: gen-client
# regenerate the web UI's API client from the protos
gen-client: api
	cd webui && pnpm gen:client

.PHONY: create-superuser
# create a super administrator in the configured database (prompts)
create-superuser:
	go run ./cmd/server -conf ./configs create-superuser

.PHONY: generate
# run go generate (ent) and tidy go.mod
generate:
	go generate ./...
	go mod tidy

.PHONY: all
# generate all
all:
	make api
	make config
	make generate

.PHONY: dev-up
# start Postgres, Redis, S3 (RustFS) and Mailpit for local development
dev-up:
	docker compose up -d --wait

.PHONY: redis-modes-up
# start a local Redis Sentinel and Redis Cluster (to try or test those modes)
redis-modes-up:
	docker compose --profile redis-modes up -d --wait redis-sentinel redis-cluster

.PHONY: dev-down
# stop the local services (data volumes are kept)
dev-down:
	docker compose --profile redis-modes down

.PHONY: run
# run the server against the local services (no embedded web UI)
run:
	go run -tags $(GO_TAG) ./cmd/server -conf ./configs

.PHONY: webui-dev
# run the Vite dev server; it proxies /api/ to :8000
webui-dev:
	cd webui && pnpm dev

.PHONY: dev
# local services, the API on :8000 and the web UI on :5173 together; Ctrl-C stops both
dev: dev-up
	mkdir -p bin/ && go build -tags $(GO_TAG) -o ./bin/server-dev ./cmd/server
	@./bin/server-dev -conf ./configs & api=$$!; \
	trap 'kill $$api 2>/dev/null; wait $$api 2>/dev/null' INT TERM EXIT; \
	echo "API: http://localhost:8000  Web UI: http://localhost:5173"; \
	cd webui && pnpm dev --strictPort

.PHONY: migration
# write a migration for the ent schema changes: make migration name=add_users
migration:
	@test -n "$(name)" || (echo 'usage: make migration name=<snake_case>' && exit 1)
	go run ./cmd/migration -name $(name)

.PHONY: migration-check
# fail if the ent schema has changes no migration covers
migration-check:
	go run ./cmd/migration -check

.PHONY: migration-sqlite migration-check-sqlite
migration-sqlite:
	@test -n "$(name)" || (echo 'usage: make migration-sqlite name=<snake_case>' && exit 1)
	go run ./cmd/migration -dialect sqlite -name $(name)

migration-check-sqlite:
	go run ./cmd/migration -dialect sqlite -check

.PHONY: migration-hash
# rewrite internal/data/migrations/atlas.sum after editing a migration by hand
migration-hash:
	go run ./cmd/migration -hash

.PHONY: migrate
# apply pending migrations to the configured database
migrate:
	go run ./cmd/server -conf ./configs migrate

.PHONY: test
# unit tests
test:
	go test -tags $(GO_TAG) ./...

.PHONY: test-integration
# unit tests plus the ones that need `make dev-up`, and the migration drift check
test-integration:
	SUNO2API_INTEGRATION=1 go test -tags $(GO_TAG) ./...
	go run ./cmd/migration -check

.PHONY: test-redis-modes
# Redis-backed code against standalone, sentinel and cluster (after dev-up and redis-modes-up)
test-redis-modes:
	SUNO2API_REDIS_MODES=1 go test -tags $(GO_TAG) ./internal/data/ -run 'Redis|EveryRedisMode' -v

.PHONY: probe-v0
# run the black-box /v0/ synthetic probe suite (default: 0-credit free suite; pass PROBE_ARGS="--suite=all ...")
probe-v0:
	go run ./tools/v0-probe $(PROBE_ARGS)

.PHONY: webui
# build the web UI into internal/server/webui/dist
webui:
	cd webui && pnpm install --frozen-lockfile && APP_VERSION=$(VERSION) pnpm build

.PHONY: build
# build the server with the web UI embedded
build: webui
	mkdir -p bin/ && go build -tags embedwebui,$(GO_TAG) -ldflags "-X main.Version=$(VERSION)" -o ./bin/ ./cmd/server

.PHONY: build-api
# build the server without the web UI
build-api:
	mkdir -p bin/ && go build -tags $(GO_TAG) -ldflags "-X main.Version=$(VERSION)" -o ./bin/ ./cmd/server

.PHONY: build-mcp
# build the standalone Streamable HTTP MCP server
build-mcp:
	mkdir -p bin/ && go build -ldflags "-X main.Version=$(VERSION)" -o ./bin/suno2api-mcp ./cmd/mcp

.PHONY: run-mcp
# run the standalone Streamable HTTP MCP server
run-mcp:
	go run ./cmd/mcp

# show help
help:
	@echo ''
	@echo 'Usage:'
	@echo ' make [target]'
	@echo ''
	@echo 'Targets:'
	@awk '/^[a-zA-Z\-\_0-9]+:/ { \
	helpMessage = match(lastLine, /^# (.*)/); \
		if (helpMessage) { \
			helpCommand = substr($$1, 0, index($$1, ":")); \
			helpMessage = substr(lastLine, RSTART + 2, RLENGTH); \
			printf "\033[36m%-22s\033[0m %s\n", helpCommand,helpMessage; \
		} \
	} \
	{ lastLine = $$0 }' $(MAKEFILE_LIST)

.DEFAULT_GOAL := help

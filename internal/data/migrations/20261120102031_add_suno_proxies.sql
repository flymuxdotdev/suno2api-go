-- +goose Up
-- create "suno_proxies" table
CREATE TABLE "suno_proxies" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "protocol" character varying NOT NULL DEFAULT 'http', "host" character varying NOT NULL, "port" bigint NOT NULL, "username" character varying NULL, "password_encrypted" character varying NULL, "status" character varying NOT NULL DEFAULT 'active', "max_accounts" bigint NULL, "expires_at" timestamptz NULL, "fallback" character varying NOT NULL DEFAULT 'none', "backup_proxy_id" uuid NULL, "note" character varying NOT NULL DEFAULT '', "last_check" jsonb NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_proxy_fallback" CHECK ((fallback)::text = ANY ((ARRAY['none'::character varying, 'backup'::character varying, 'direct'::character varying])::text[])), CONSTRAINT "suno_proxy_max_accounts" CHECK ((max_accounts IS NULL) OR (max_accounts >= 1)), CONSTRAINT "suno_proxy_port" CHECK ((port >= 1) AND (port <= 65535)), CONSTRAINT "suno_proxy_protocol" CHECK ((protocol)::text = ANY ((ARRAY['http'::character varying, 'https'::character varying, 'socks5'::character varying, 'socks5h'::character varying])::text[])), CONSTRAINT "suno_proxy_status" CHECK ((status)::text = ANY ((ARRAY['active'::character varying, 'disabled'::character varying, 'expired'::character varying])::text[])));
-- create index "sunoproxy_created_at" to table: "suno_proxies"
CREATE INDEX "sunoproxy_created_at" ON "suno_proxies" ("created_at");
-- create index "sunoproxy_expires_at" to table: "suno_proxies"
CREATE INDEX "sunoproxy_expires_at" ON "suno_proxies" ("expires_at");
-- create index "sunoproxy_status" to table: "suno_proxies"
CREATE INDEX "sunoproxy_status" ON "suno_proxies" ("status");
-- create index "sunoproxy_updated_at" to table: "suno_proxies"
CREATE INDEX "sunoproxy_updated_at" ON "suno_proxies" ("updated_at");

-- +goose Down
-- reverse: create index "sunoproxy_updated_at" to table: "suno_proxies"
DROP INDEX "sunoproxy_updated_at";
-- reverse: create index "sunoproxy_status" to table: "suno_proxies"
DROP INDEX "sunoproxy_status";
-- reverse: create index "sunoproxy_expires_at" to table: "suno_proxies"
DROP INDEX "sunoproxy_expires_at";
-- reverse: create index "sunoproxy_created_at" to table: "suno_proxies"
DROP INDEX "sunoproxy_created_at";
-- reverse: create "suno_proxies" table
DROP TABLE "suno_proxies";

-- +goose Up
-- create "suno_accounts" table
CREATE TABLE "suno_accounts" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "note" character varying NOT NULL DEFAULT '', "auth_type" character varying NOT NULL DEFAULT 'mcp', "status" character varying NOT NULL DEFAULT 'active', "status_message" character varying NULL, "tier" character varying NOT NULL DEFAULT 'free', "credentials_encrypted" character varying NOT NULL, "mcp_client_id" character varying NULL, "mcp_scopes" jsonb NULL, "token_expires_at" timestamptz NULL, "cooldown_until" timestamptz NULL, "cooldown_reason" character varying NULL, "priority" bigint NOT NULL DEFAULT 0, "weight" bigint NOT NULL DEFAULT 1, "position" bigint NOT NULL DEFAULT 0, "group_id" uuid NULL, "proxy_id" uuid NULL, "last_used_at" timestamptz NULL, "success_count" bigint NOT NULL DEFAULT 0, "failure_count" bigint NOT NULL DEFAULT 0, "refresh_failure_count" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "suno_account_auth_type" CHECK ((auth_type)::text = ANY ((ARRAY['mcp'::character varying, 'oauth'::character varying])::text[])), CONSTRAINT "suno_account_status" CHECK ((status)::text = ANY ((ARRAY['active'::character varying, 'disabled'::character varying, 'error'::character varying])::text[])), CONSTRAINT "suno_account_tier" CHECK ((tier)::text = ANY ((ARRAY['free'::character varying, 'pro'::character varying, 'premier'::character varying])::text[])), CONSTRAINT "suno_account_weight" CHECK (weight >= 1));
-- create index "sunoaccount_group_id" to table: "suno_accounts"
CREATE INDEX "sunoaccount_group_id" ON "suno_accounts" ("group_id");
-- create index "sunoaccount_position_created_at" to table: "suno_accounts"
CREATE INDEX "sunoaccount_position_created_at" ON "suno_accounts" ("position", "created_at");
-- create index "sunoaccount_proxy_id" to table: "suno_accounts"
CREATE INDEX "sunoaccount_proxy_id" ON "suno_accounts" ("proxy_id");
-- create index "sunoaccount_status" to table: "suno_accounts"
CREATE INDEX "sunoaccount_status" ON "suno_accounts" ("status");
-- create index "sunoaccount_updated_at" to table: "suno_accounts"
CREATE INDEX "sunoaccount_updated_at" ON "suno_accounts" ("updated_at");

-- +goose Down
-- reverse: create index "sunoaccount_updated_at" to table: "suno_accounts"
DROP INDEX "sunoaccount_updated_at";
-- reverse: create index "sunoaccount_status" to table: "suno_accounts"
DROP INDEX "sunoaccount_status";
-- reverse: create index "sunoaccount_proxy_id" to table: "suno_accounts"
DROP INDEX "sunoaccount_proxy_id";
-- reverse: create index "sunoaccount_position_created_at" to table: "suno_accounts"
DROP INDEX "sunoaccount_position_created_at";
-- reverse: create index "sunoaccount_group_id" to table: "suno_accounts"
DROP INDEX "sunoaccount_group_id";
-- reverse: create "suno_accounts" table
DROP TABLE "suno_accounts";

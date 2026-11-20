-- +goose Up
-- create "suno_api_keys" table
CREATE TABLE "suno_api_keys" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "description" character varying NOT NULL DEFAULT '', "key_hash" character varying NOT NULL, "masked_key" character varying NOT NULL, "disabled" boolean NOT NULL DEFAULT false, "group_id" uuid NULL, "billing_mode" character varying NOT NULL DEFAULT 'credits', "credit_limit" bigint NULL, "call_limit" bigint NULL, "total_calls" bigint NOT NULL DEFAULT 0, "successful_calls" bigint NOT NULL DEFAULT 0, "songs" bigint NOT NULL DEFAULT 0, "credits" bigint NOT NULL DEFAULT 0, "last_used_at" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_api_key_billing_mode" CHECK ((billing_mode)::text = ANY ((ARRAY['credits'::character varying, 'calls'::character varying])::text[])), CONSTRAINT "suno_api_key_call_limit" CHECK ((call_limit IS NULL) OR (call_limit >= 0)), CONSTRAINT "suno_api_key_credit_limit" CHECK ((credit_limit IS NULL) OR (credit_limit >= 0)));
-- create index "suno_api_keys_key_hash_key" to table: "suno_api_keys"
CREATE UNIQUE INDEX "suno_api_keys_key_hash_key" ON "suno_api_keys" ("key_hash");
-- create index "sunoapikey_created_at" to table: "suno_api_keys"
CREATE INDEX "sunoapikey_created_at" ON "suno_api_keys" ("created_at");
-- create index "sunoapikey_disabled" to table: "suno_api_keys"
CREATE INDEX "sunoapikey_disabled" ON "suno_api_keys" ("disabled");
-- create index "sunoapikey_group_id" to table: "suno_api_keys"
CREATE INDEX "sunoapikey_group_id" ON "suno_api_keys" ("group_id");
-- create index "sunoapikey_updated_at" to table: "suno_api_keys"
CREATE INDEX "sunoapikey_updated_at" ON "suno_api_keys" ("updated_at");

-- +goose Down
-- reverse: create index "sunoapikey_updated_at" to table: "suno_api_keys"
DROP INDEX "sunoapikey_updated_at";
-- reverse: create index "sunoapikey_group_id" to table: "suno_api_keys"
DROP INDEX "sunoapikey_group_id";
-- reverse: create index "sunoapikey_disabled" to table: "suno_api_keys"
DROP INDEX "sunoapikey_disabled";
-- reverse: create index "sunoapikey_created_at" to table: "suno_api_keys"
DROP INDEX "sunoapikey_created_at";
-- reverse: create index "suno_api_keys_key_hash_key" to table: "suno_api_keys"
DROP INDEX "suno_api_keys_key_hash_key";
-- reverse: create "suno_api_keys" table
DROP TABLE "suno_api_keys";

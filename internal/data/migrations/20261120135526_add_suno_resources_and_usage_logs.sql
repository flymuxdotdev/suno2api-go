-- +goose Up
-- create "suno_resources" table
CREATE TABLE "suno_resources" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "resource_type" character varying NOT NULL, "resource_id" character varying NOT NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_resource_type" CHECK ((resource_type)::text = ANY ((ARRAY['clip'::character varying, 'upload_session'::character varying, 'midi_upload'::character varying, 'stem_group'::character varying, 'voice'::character varying])::text[])));
-- create index "sunoresource_account_id" to table: "suno_resources"
CREATE INDEX "sunoresource_account_id" ON "suno_resources" ("account_id");
-- create index "sunoresource_api_key_id_resource_type" to table: "suno_resources"
CREATE INDEX "sunoresource_api_key_id_resource_type" ON "suno_resources" ("api_key_id", "resource_type");
-- create index "sunoresource_resource_type_resource_id" to table: "suno_resources"
CREATE UNIQUE INDEX "sunoresource_resource_type_resource_id" ON "suno_resources" ("resource_type", "resource_id");
-- create index "sunoresource_updated_at" to table: "suno_resources"
CREATE INDEX "sunoresource_updated_at" ON "suno_resources" ("updated_at");
-- create "suno_usage_logs" table
CREATE TABLE "suno_usage_logs" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "request_id" character varying NOT NULL, "task_id" character varying NULL, "api_key_id" uuid NOT NULL, "api_key_name" character varying NOT NULL, "operation" character varying NOT NULL, "model" character varying NOT NULL DEFAULT '', "endpoint" character varying NOT NULL, "status" character varying NOT NULL, "error_type" character varying NULL, "error_message" character varying NULL, "account_id" uuid NULL, "account_name" character varying NULL, "attempts" jsonb NULL, "clips" jsonb NULL, "credits" bigint NOT NULL DEFAULT 0, "duration_ms" bigint NOT NULL DEFAULT 0, "client_ip" character varying NOT NULL DEFAULT '', "user_agent" character varying NOT NULL DEFAULT '', PRIMARY KEY ("id"), CONSTRAINT "suno_usage_log_status" CHECK ((status)::text = ANY ((ARRAY['success'::character varying, 'failed'::character varying, 'running'::character varying])::text[])));
-- create index "suno_usage_logs_request_id_key" to table: "suno_usage_logs"
CREATE UNIQUE INDEX "suno_usage_logs_request_id_key" ON "suno_usage_logs" ("request_id");
-- create index "sunousagelog_account_id_created_at" to table: "suno_usage_logs"
CREATE INDEX "sunousagelog_account_id_created_at" ON "suno_usage_logs" ("account_id", "created_at");
-- create index "sunousagelog_api_key_id_created_at" to table: "suno_usage_logs"
CREATE INDEX "sunousagelog_api_key_id_created_at" ON "suno_usage_logs" ("api_key_id", "created_at");
-- create index "sunousagelog_created_at" to table: "suno_usage_logs"
CREATE INDEX "sunousagelog_created_at" ON "suno_usage_logs" ("created_at");
-- create index "sunousagelog_status_created_at" to table: "suno_usage_logs"
CREATE INDEX "sunousagelog_status_created_at" ON "suno_usage_logs" ("status", "created_at");
-- create index "sunousagelog_updated_at" to table: "suno_usage_logs"
CREATE INDEX "sunousagelog_updated_at" ON "suno_usage_logs" ("updated_at");

-- +goose Down
-- reverse: create index "sunousagelog_updated_at" to table: "suno_usage_logs"
DROP INDEX "sunousagelog_updated_at";
-- reverse: create index "sunousagelog_status_created_at" to table: "suno_usage_logs"
DROP INDEX "sunousagelog_status_created_at";
-- reverse: create index "sunousagelog_created_at" to table: "suno_usage_logs"
DROP INDEX "sunousagelog_created_at";
-- reverse: create index "sunousagelog_api_key_id_created_at" to table: "suno_usage_logs"
DROP INDEX "sunousagelog_api_key_id_created_at";
-- reverse: create index "sunousagelog_account_id_created_at" to table: "suno_usage_logs"
DROP INDEX "sunousagelog_account_id_created_at";
-- reverse: create index "suno_usage_logs_request_id_key" to table: "suno_usage_logs"
DROP INDEX "suno_usage_logs_request_id_key";
-- reverse: create "suno_usage_logs" table
DROP TABLE "suno_usage_logs";
-- reverse: create index "sunoresource_updated_at" to table: "suno_resources"
DROP INDEX "sunoresource_updated_at";
-- reverse: create index "sunoresource_resource_type_resource_id" to table: "suno_resources"
DROP INDEX "sunoresource_resource_type_resource_id";
-- reverse: create index "sunoresource_api_key_id_resource_type" to table: "suno_resources"
DROP INDEX "sunoresource_api_key_id_resource_type";
-- reverse: create index "sunoresource_account_id" to table: "suno_resources"
DROP INDEX "sunoresource_account_id";
-- reverse: create "suno_resources" table
DROP TABLE "suno_resources";

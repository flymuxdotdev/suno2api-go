-- +goose Up
-- modify "suno_clips" table
ALTER TABLE "suno_clips" DROP COLUMN "upstream_clip_id", ADD COLUMN "task_id" uuid NULL;
-- create index "sunoclip_task_id_created_at" to table: "suno_clips"
CREATE INDEX "sunoclip_task_id_created_at" ON "suno_clips" ("task_id", "created_at");
-- create "suno_tasks" table
CREATE TABLE "suno_tasks" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "request_id" character varying NOT NULL, "api_key_id" uuid NOT NULL, "account_id" uuid NULL, "operation" character varying NOT NULL DEFAULT 'generate', "model" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'submitted', "error_stage" character varying NOT NULL DEFAULT '', "error_message" character varying NOT NULL DEFAULT '', "credits_used" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "suno_task_status" CHECK ((status)::text = ANY ((ARRAY['submitted'::character varying, 'queued'::character varying, 'streaming'::character varying, 'complete'::character varying, 'error'::character varying, 'unknown'::character varying])::text[])));
-- create index "suno_tasks_request_id_key" to table: "suno_tasks"
CREATE UNIQUE INDEX "suno_tasks_request_id_key" ON "suno_tasks" ("request_id");
-- create index "sunotask_api_key_id_created_at" to table: "suno_tasks"
CREATE INDEX "sunotask_api_key_id_created_at" ON "suno_tasks" ("api_key_id", "created_at");
-- create index "sunotask_status_updated_at" to table: "suno_tasks"
CREATE INDEX "sunotask_status_updated_at" ON "suno_tasks" ("status", "updated_at");
-- create index "sunotask_updated_at" to table: "suno_tasks"
CREATE INDEX "sunotask_updated_at" ON "suno_tasks" ("updated_at");

-- +goose Down
-- reverse: create index "sunotask_updated_at" to table: "suno_tasks"
DROP INDEX "sunotask_updated_at";
-- reverse: create index "sunotask_status_updated_at" to table: "suno_tasks"
DROP INDEX "sunotask_status_updated_at";
-- reverse: create index "sunotask_api_key_id_created_at" to table: "suno_tasks"
DROP INDEX "sunotask_api_key_id_created_at";
-- reverse: create index "suno_tasks_request_id_key" to table: "suno_tasks"
DROP INDEX "suno_tasks_request_id_key";
-- reverse: create "suno_tasks" table
DROP TABLE "suno_tasks";
-- reverse: create index "sunoclip_task_id_created_at" to table: "suno_clips"
DROP INDEX "sunoclip_task_id_created_at";
-- reverse: modify "suno_clips" table
ALTER TABLE "suno_clips" DROP COLUMN "task_id", ADD COLUMN "upstream_clip_id" character varying NOT NULL DEFAULT '';

-- +goose Up
-- create "ace_accounts" table
CREATE TABLE "ace_accounts" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "note" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'active', "status_message" character varying NULL, "tier" character varying NOT NULL DEFAULT 'free', "plan_id" character varying NOT NULL DEFAULT '', "models" jsonb NULL, "model_mapping" jsonb NULL, "credentials_encrypted" character varying NOT NULL, "token_expires_at" timestamptz NULL, "cooldown_until" timestamptz NULL, "cooldown_reason" character varying NULL, "priority" bigint NOT NULL DEFAULT 0, "weight" bigint NOT NULL DEFAULT 1, "position" bigint NOT NULL DEFAULT 0, "group_id" uuid NULL, "proxy_id" uuid NULL, "last_used_at" timestamptz NULL, "success_count" bigint NOT NULL DEFAULT 0, "failure_count" bigint NOT NULL DEFAULT 0, "refresh_failure_count" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "ace_account_status" CHECK ((status)::text = ANY ((ARRAY['active'::character varying, 'disabled'::character varying, 'error'::character varying])::text[])), CONSTRAINT "ace_account_weight" CHECK (weight >= 1));
-- create index "aceaccount_group_id" to table: "ace_accounts"
CREATE INDEX "aceaccount_group_id" ON "ace_accounts" ("group_id");
-- create index "aceaccount_position_created_at" to table: "ace_accounts"
CREATE INDEX "aceaccount_position_created_at" ON "ace_accounts" ("position", "created_at");
-- create index "aceaccount_proxy_id" to table: "ace_accounts"
CREATE INDEX "aceaccount_proxy_id" ON "ace_accounts" ("proxy_id");
-- create index "aceaccount_status" to table: "ace_accounts"
CREATE INDEX "aceaccount_status" ON "ace_accounts" ("status");
-- create index "aceaccount_updated_at" to table: "ace_accounts"
CREATE INDEX "aceaccount_updated_at" ON "ace_accounts" ("updated_at");
-- create "ace_clips" table
CREATE TABLE "ace_clips" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "clip_id" character varying NOT NULL, "task_id" uuid NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, "request_id" character varying NOT NULL DEFAULT '', "operation" character varying NOT NULL DEFAULT 'generate', "upstream_status" character varying NOT NULL DEFAULT 'submitted', "media_status" character varying NOT NULL DEFAULT 'pending', "error_stage" character varying NOT NULL DEFAULT '', "error_message" character varying NOT NULL DEFAULT '', "title" character varying NOT NULL DEFAULT '', "model" character varying NOT NULL DEFAULT '', "style" character varying NOT NULL DEFAULT '', "lyrics" text NOT NULL DEFAULT '', "description" text NOT NULL DEFAULT '', "duration" double precision NULL, "song_url" character varying NOT NULL DEFAULT '', "upstream_created_at" character varying NOT NULL DEFAULT '', "upstream_audio_url" character varying NOT NULL DEFAULT '', "upstream_cover_url" character varying NOT NULL DEFAULT '', "audio_object_key" character varying NOT NULL DEFAULT '', "cover_object_key" character varying NOT NULL DEFAULT '', "wav_object_key" character varying NOT NULL DEFAULT '', "credits_used" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "ace_clip_media_status" CHECK ((media_status)::text = ANY ((ARRAY['pending'::character varying, 'processing'::character varying, 'ready'::character varying, 'failed'::character varying])::text[])), CONSTRAINT "ace_clip_upstream_status" CHECK ((upstream_status)::text = ANY ((ARRAY['submitted'::character varying, 'queued'::character varying, 'streaming'::character varying, 'complete'::character varying, 'error'::character varying, 'unknown'::character varying])::text[])));
-- create index "ace_clips_clip_id_key" to table: "ace_clips"
CREATE UNIQUE INDEX "ace_clips_clip_id_key" ON "ace_clips" ("clip_id");
-- create index "aceclip_account_id_created_at" to table: "ace_clips"
CREATE INDEX "aceclip_account_id_created_at" ON "ace_clips" ("account_id", "created_at");
-- create index "aceclip_api_key_id_created_at" to table: "ace_clips"
CREATE INDEX "aceclip_api_key_id_created_at" ON "ace_clips" ("api_key_id", "created_at");
-- create index "aceclip_task_id_created_at" to table: "ace_clips"
CREATE INDEX "aceclip_task_id_created_at" ON "ace_clips" ("task_id", "created_at");
-- create index "aceclip_updated_at" to table: "ace_clips"
CREATE INDEX "aceclip_updated_at" ON "ace_clips" ("updated_at");
-- create index "aceclip_upstream_status_media_status" to table: "ace_clips"
CREATE INDEX "aceclip_upstream_status_media_status" ON "ace_clips" ("upstream_status", "media_status");
-- create "ace_tasks" table
CREATE TABLE "ace_tasks" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "request_id" character varying NOT NULL, "api_key_id" uuid NOT NULL, "account_id" uuid NULL, "operation" character varying NOT NULL DEFAULT 'generate', "model" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'submitted', "error_stage" character varying NOT NULL DEFAULT '', "error_message" character varying NOT NULL DEFAULT '', "credits_used" bigint NOT NULL DEFAULT 0, "submit_deadline_at" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "ace_task_status" CHECK ((status)::text = ANY ((ARRAY['submitted'::character varying, 'queued'::character varying, 'streaming'::character varying, 'complete'::character varying, 'error'::character varying, 'unknown'::character varying])::text[])));
-- create index "ace_tasks_request_id_key" to table: "ace_tasks"
CREATE UNIQUE INDEX "ace_tasks_request_id_key" ON "ace_tasks" ("request_id");
-- create index "acetask_api_key_id_created_at" to table: "ace_tasks"
CREATE INDEX "acetask_api_key_id_created_at" ON "ace_tasks" ("api_key_id", "created_at");
-- create index "acetask_status_submit_deadline_at" to table: "ace_tasks"
CREATE INDEX "acetask_status_submit_deadline_at" ON "ace_tasks" ("status", "submit_deadline_at");
-- create index "acetask_status_updated_at" to table: "ace_tasks"
CREATE INDEX "acetask_status_updated_at" ON "ace_tasks" ("status", "updated_at");
-- create index "acetask_updated_at" to table: "ace_tasks"
CREATE INDEX "acetask_updated_at" ON "ace_tasks" ("updated_at");

-- +goose Down
-- reverse: create index "acetask_updated_at" to table: "ace_tasks"
DROP INDEX "acetask_updated_at";
-- reverse: create index "acetask_status_updated_at" to table: "ace_tasks"
DROP INDEX "acetask_status_updated_at";
-- reverse: create index "acetask_status_submit_deadline_at" to table: "ace_tasks"
DROP INDEX "acetask_status_submit_deadline_at";
-- reverse: create index "acetask_api_key_id_created_at" to table: "ace_tasks"
DROP INDEX "acetask_api_key_id_created_at";
-- reverse: create index "ace_tasks_request_id_key" to table: "ace_tasks"
DROP INDEX "ace_tasks_request_id_key";
-- reverse: create "ace_tasks" table
DROP TABLE "ace_tasks";
-- reverse: create index "aceclip_upstream_status_media_status" to table: "ace_clips"
DROP INDEX "aceclip_upstream_status_media_status";
-- reverse: create index "aceclip_updated_at" to table: "ace_clips"
DROP INDEX "aceclip_updated_at";
-- reverse: create index "aceclip_task_id_created_at" to table: "ace_clips"
DROP INDEX "aceclip_task_id_created_at";
-- reverse: create index "aceclip_api_key_id_created_at" to table: "ace_clips"
DROP INDEX "aceclip_api_key_id_created_at";
-- reverse: create index "aceclip_account_id_created_at" to table: "ace_clips"
DROP INDEX "aceclip_account_id_created_at";
-- reverse: create index "ace_clips_clip_id_key" to table: "ace_clips"
DROP INDEX "ace_clips_clip_id_key";
-- reverse: create "ace_clips" table
DROP TABLE "ace_clips";
-- reverse: create index "aceaccount_updated_at" to table: "ace_accounts"
DROP INDEX "aceaccount_updated_at";
-- reverse: create index "aceaccount_status" to table: "ace_accounts"
DROP INDEX "aceaccount_status";
-- reverse: create index "aceaccount_proxy_id" to table: "ace_accounts"
DROP INDEX "aceaccount_proxy_id";
-- reverse: create index "aceaccount_position_created_at" to table: "ace_accounts"
DROP INDEX "aceaccount_position_created_at";
-- reverse: create index "aceaccount_group_id" to table: "ace_accounts"
DROP INDEX "aceaccount_group_id";
-- reverse: create "ace_accounts" table
DROP TABLE "ace_accounts";

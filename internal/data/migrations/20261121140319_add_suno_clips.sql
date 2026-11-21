-- +goose Up
-- create "suno_clips" table
CREATE TABLE "suno_clips" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "clip_id" character varying NOT NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, "request_id" character varying NOT NULL DEFAULT '', "operation" character varying NOT NULL DEFAULT 'generate', "upstream_status" character varying NOT NULL DEFAULT 'submitted', "media_status" character varying NOT NULL DEFAULT 'pending', "error_stage" character varying NOT NULL DEFAULT '', "error_message" character varying NOT NULL DEFAULT '', "title" character varying NOT NULL DEFAULT '', "model" character varying NOT NULL DEFAULT '', "style" character varying NOT NULL DEFAULT '', "lyrics" text NOT NULL DEFAULT '', "description" text NOT NULL DEFAULT '', "clip_type" character varying NOT NULL DEFAULT '', "duration" double precision NULL, "song_url" character varying NOT NULL DEFAULT '', "upstream_created_at" character varying NOT NULL DEFAULT '', "upstream_audio_url" character varying NOT NULL DEFAULT '', "upstream_cover_url" character varying NOT NULL DEFAULT '', "upstream_cover_large_url" character varying NOT NULL DEFAULT '', "audio_object_key" character varying NOT NULL DEFAULT '', "cover_object_key" character varying NOT NULL DEFAULT '', "cover_large_object_key" character varying NOT NULL DEFAULT '', "credits_used" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "suno_clip_media_status" CHECK ((media_status)::text = ANY ((ARRAY['pending'::character varying, 'processing'::character varying, 'ready'::character varying, 'failed'::character varying])::text[])), CONSTRAINT "suno_clip_upstream_status" CHECK ((upstream_status)::text = ANY ((ARRAY['submitted'::character varying, 'queued'::character varying, 'streaming'::character varying, 'complete'::character varying, 'error'::character varying, 'unknown'::character varying])::text[])));
-- create index "suno_clips_clip_id_key" to table: "suno_clips"
CREATE UNIQUE INDEX "suno_clips_clip_id_key" ON "suno_clips" ("clip_id");
-- create index "sunoclip_account_id_created_at" to table: "suno_clips"
CREATE INDEX "sunoclip_account_id_created_at" ON "suno_clips" ("account_id", "created_at");
-- create index "sunoclip_api_key_id_created_at" to table: "suno_clips"
CREATE INDEX "sunoclip_api_key_id_created_at" ON "suno_clips" ("api_key_id", "created_at");
-- create index "sunoclip_updated_at" to table: "suno_clips"
CREATE INDEX "sunoclip_updated_at" ON "suno_clips" ("updated_at");
-- create index "sunoclip_upstream_status_media_status" to table: "suno_clips"
CREATE INDEX "sunoclip_upstream_status_media_status" ON "suno_clips" ("upstream_status", "media_status");

-- +goose Down
-- reverse: create index "sunoclip_upstream_status_media_status" to table: "suno_clips"
DROP INDEX "sunoclip_upstream_status_media_status";
-- reverse: create index "sunoclip_updated_at" to table: "suno_clips"
DROP INDEX "sunoclip_updated_at";
-- reverse: create index "sunoclip_api_key_id_created_at" to table: "suno_clips"
DROP INDEX "sunoclip_api_key_id_created_at";
-- reverse: create index "sunoclip_account_id_created_at" to table: "suno_clips"
DROP INDEX "sunoclip_account_id_created_at";
-- reverse: create index "suno_clips_clip_id_key" to table: "suno_clips"
DROP INDEX "suno_clips_clip_id_key";
-- reverse: create "suno_clips" table
DROP TABLE "suno_clips";

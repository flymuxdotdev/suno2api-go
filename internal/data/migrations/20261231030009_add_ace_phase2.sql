-- +goose Up
-- modify "ace_tasks" table
ALTER TABLE "ace_tasks" ADD COLUMN "result" jsonb NULL;
-- create "ace_uploads" table
CREATE TABLE "ace_uploads" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "api_key_id" uuid NOT NULL, "account_id" uuid NOT NULL, "kind" character varying NOT NULL DEFAULT 'audio', "status" character varying NOT NULL DEFAULT 'processing', "filename" character varying NOT NULL DEFAULT '', "title" character varying NOT NULL DEFAULT '', "content_type" character varying NOT NULL DEFAULT '', "size" bigint NOT NULL DEFAULT 0, "upstream_id" character varying NOT NULL DEFAULT '', "upstream_url" character varying NOT NULL DEFAULT '', "object_key" character varying NOT NULL DEFAULT '', "duration" double precision NULL, "lyrics" text NOT NULL DEFAULT '', "abc" text NOT NULL DEFAULT '', "error_message" text NOT NULL DEFAULT '', PRIMARY KEY ("id"), CONSTRAINT "ace_upload_kind" CHECK ((kind)::text = ANY ((ARRAY['audio'::character varying, 'sheet'::character varying, 'media'::character varying, 'step_ref'::character varying])::text[])), CONSTRAINT "ace_upload_status" CHECK ((status)::text = ANY ((ARRAY['uploading'::character varying, 'processing'::character varying, 'ready'::character varying, 'error'::character varying])::text[])));
-- create index "aceupload_account_id_created_at" to table: "ace_uploads"
CREATE INDEX "aceupload_account_id_created_at" ON "ace_uploads" ("account_id", "created_at");
-- create index "aceupload_api_key_id_created_at" to table: "ace_uploads"
CREATE INDEX "aceupload_api_key_id_created_at" ON "ace_uploads" ("api_key_id", "created_at");
-- create index "aceupload_status_updated_at" to table: "ace_uploads"
CREATE INDEX "aceupload_status_updated_at" ON "ace_uploads" ("status", "updated_at");
-- create index "aceupload_updated_at" to table: "ace_uploads"
CREATE INDEX "aceupload_updated_at" ON "ace_uploads" ("updated_at");
-- create index "aceupload_upstream_id" to table: "ace_uploads"
CREATE INDEX "aceupload_upstream_id" ON "ace_uploads" ("upstream_id");

-- +goose Down
-- reverse: create index "aceupload_upstream_id" to table: "ace_uploads"
DROP INDEX "aceupload_upstream_id";
-- reverse: create index "aceupload_updated_at" to table: "ace_uploads"
DROP INDEX "aceupload_updated_at";
-- reverse: create index "aceupload_status_updated_at" to table: "ace_uploads"
DROP INDEX "aceupload_status_updated_at";
-- reverse: create index "aceupload_api_key_id_created_at" to table: "ace_uploads"
DROP INDEX "aceupload_api_key_id_created_at";
-- reverse: create index "aceupload_account_id_created_at" to table: "ace_uploads"
DROP INDEX "aceupload_account_id_created_at";
-- reverse: create "ace_uploads" table
DROP TABLE "ace_uploads";
-- reverse: modify "ace_tasks" table
ALTER TABLE "ace_tasks" DROP COLUMN "result";

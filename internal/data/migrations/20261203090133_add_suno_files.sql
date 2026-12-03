-- +goose Up
-- create "suno_files" table
CREATE TABLE "suno_files" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "created_by_key_id" uuid NOT NULL, "status" character varying NOT NULL, "source" character varying NOT NULL, "filename" character varying NOT NULL DEFAULT '', "size" bigint NOT NULL DEFAULT 0, "object_key" character varying NOT NULL, "source_host" character varying NOT NULL DEFAULT '', "error_code" character varying NOT NULL DEFAULT '', "error_message" text NOT NULL DEFAULT '', "last_used_at" timestamptz NULL, "upload_expires_at" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_file_source" CHECK ((source)::text = ANY ((ARRAY['upload'::character varying, 'url'::character varying, 'presigned'::character varying])::text[])), CONSTRAINT "suno_file_status" CHECK ((status)::text = ANY ((ARRAY['awaiting_upload'::character varying, 'processing'::character varying, 'ready'::character varying, 'error'::character varying])::text[])));
-- create index "sunofile_status_last_used_at" to table: "suno_files"
CREATE INDEX "sunofile_status_last_used_at" ON "suno_files" ("status", "last_used_at");
-- create index "sunofile_status_updated_at" to table: "suno_files"
CREATE INDEX "sunofile_status_updated_at" ON "suno_files" ("status", "updated_at");
-- create index "sunofile_status_upload_expires_at" to table: "suno_files"
CREATE INDEX "sunofile_status_upload_expires_at" ON "suno_files" ("status", "upload_expires_at");
-- create index "sunofile_updated_at" to table: "suno_files"
CREATE INDEX "sunofile_updated_at" ON "suno_files" ("updated_at");

-- +goose Down
-- reverse: create index "sunofile_updated_at" to table: "suno_files"
DROP INDEX "sunofile_updated_at";
-- reverse: create index "sunofile_status_upload_expires_at" to table: "suno_files"
DROP INDEX "sunofile_status_upload_expires_at";
-- reverse: create index "sunofile_status_updated_at" to table: "suno_files"
DROP INDEX "sunofile_status_updated_at";
-- reverse: create index "sunofile_status_last_used_at" to table: "suno_files"
DROP INDEX "sunofile_status_last_used_at";
-- reverse: create "suno_files" table
DROP TABLE "suno_files";

-- +goose Up
-- modify "suno_clips" table
ALTER TABLE "suno_clips" ADD COLUMN "upstream_clip_id" character varying NOT NULL DEFAULT '';
-- create index "sunoclip_upstream_clip_id" to table: "suno_clips"
CREATE INDEX "sunoclip_upstream_clip_id" ON "suno_clips" ("upstream_clip_id");

-- +goose Down
-- reverse: create index "sunoclip_upstream_clip_id" to table: "suno_clips"
DROP INDEX "sunoclip_upstream_clip_id";
-- reverse: modify "suno_clips" table
ALTER TABLE "suno_clips" DROP COLUMN "upstream_clip_id";

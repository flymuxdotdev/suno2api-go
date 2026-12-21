-- +goose Up
-- modify "suno_groups" table
ALTER TABLE "suno_groups" ADD COLUMN "allowed_tiers" jsonb NULL;
-- modify "suno_clips" table
ALTER TABLE "suno_clips" ADD COLUMN "shadow_clip_id" character varying NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "suno_clips" table
ALTER TABLE "suno_clips" DROP COLUMN "shadow_clip_id";
-- reverse: modify "suno_groups" table
ALTER TABLE "suno_groups" DROP COLUMN "allowed_tiers";

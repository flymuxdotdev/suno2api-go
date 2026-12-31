-- +goose Up
-- modify "suno_groups" table
ALTER TABLE "suno_groups" DROP COLUMN "models", DROP COLUMN "allowed_tiers";

-- +goose Down
-- reverse: modify "suno_groups" table
ALTER TABLE "suno_groups" ADD COLUMN "allowed_tiers" jsonb NULL, ADD COLUMN "models" jsonb NULL;

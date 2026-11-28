-- +goose Up
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" ADD COLUMN "plan_id" character varying NOT NULL DEFAULT '', ADD COLUMN "models" jsonb NULL;

-- +goose Down
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP COLUMN "models", DROP COLUMN "plan_id";

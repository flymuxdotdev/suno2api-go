-- +goose Up
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" ADD COLUMN "model_mapping" jsonb NULL;

-- +goose Down
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP COLUMN "model_mapping";

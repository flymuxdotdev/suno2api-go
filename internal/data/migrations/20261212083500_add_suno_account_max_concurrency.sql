-- +goose Up
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" ADD COLUMN "max_concurrency" bigint NOT NULL DEFAULT 5, ADD CONSTRAINT "suno_account_max_concurrency" CHECK (max_concurrency >= 0);

-- +goose Down
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP CONSTRAINT "suno_account_max_concurrency", DROP COLUMN "max_concurrency";

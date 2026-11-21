-- +goose Up
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" ALTER COLUMN "auth_type" SET DEFAULT 'oauth';

-- +goose Down
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" ALTER COLUMN "auth_type" SET DEFAULT 'mcp';

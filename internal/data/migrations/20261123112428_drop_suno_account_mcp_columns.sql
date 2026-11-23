-- +goose Up
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP COLUMN "mcp_client_id", DROP COLUMN "mcp_scopes";

-- +goose Down
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" ADD COLUMN "mcp_scopes" jsonb NULL, ADD COLUMN "mcp_client_id" character varying NULL;

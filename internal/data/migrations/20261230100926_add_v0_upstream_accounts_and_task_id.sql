-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM "suno_accounts" WHERE "auth_type" NOT IN ('oauth', 'v0')) THEN
        RAISE EXCEPTION 'cannot tighten suno_account_auth_type constraint: unsupported legacy auth_type rows (e.g. mcp) still exist in suno_accounts; remove or migrate them first';
    END IF;
END $$;
-- +goose StatementEnd
-- modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP CONSTRAINT IF EXISTS "suno_account_auth_type", ADD COLUMN "base_url" character varying NOT NULL DEFAULT '', ADD CONSTRAINT "suno_account_auth_type" CHECK (auth_type IN ('oauth', 'v0'));
-- modify "suno_tasks" table
ALTER TABLE "suno_tasks" ADD COLUMN "upstream_task_id" character varying NOT NULL DEFAULT '';

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM "suno_accounts" WHERE "auth_type" = 'v0') THEN
        RAISE EXCEPTION 'cannot rollback migration: v0 upstream accounts still exist in suno_accounts';
    END IF;
    IF EXISTS (SELECT 1 FROM "suno_tasks" WHERE "upstream_task_id" <> '') THEN
        RAISE EXCEPTION 'cannot rollback migration: remote v0 tasks with upstream_task_id still exist in suno_tasks';
    END IF;
END $$;
-- +goose StatementEnd
-- reverse: modify "suno_tasks" table
ALTER TABLE "suno_tasks" DROP COLUMN "upstream_task_id";
-- reverse: modify "suno_accounts" table
ALTER TABLE "suno_accounts" DROP CONSTRAINT IF EXISTS "suno_account_auth_type", DROP COLUMN "base_url", ADD CONSTRAINT "suno_account_auth_type" CHECK (auth_type IN ('mcp', 'oauth'));

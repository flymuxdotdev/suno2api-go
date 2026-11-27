-- +goose Up
-- modify "suno_tasks" table
ALTER TABLE "suno_tasks" ADD COLUMN "result" jsonb NULL;

-- +goose Down
-- reverse: modify "suno_tasks" table
ALTER TABLE "suno_tasks" DROP COLUMN "result";

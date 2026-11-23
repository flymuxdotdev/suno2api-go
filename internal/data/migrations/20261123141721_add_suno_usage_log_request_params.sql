-- +goose Up
-- modify "suno_usage_logs" table
ALTER TABLE "suno_usage_logs" ADD COLUMN "request_params" jsonb NULL;

-- +goose Down
-- reverse: modify "suno_usage_logs" table
ALTER TABLE "suno_usage_logs" DROP COLUMN "request_params";

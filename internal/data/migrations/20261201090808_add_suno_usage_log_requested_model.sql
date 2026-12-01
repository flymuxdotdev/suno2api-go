-- +goose Up
-- modify "suno_usage_logs" table
ALTER TABLE "suno_usage_logs" ADD COLUMN "requested_model" character varying NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "suno_usage_logs" table
ALTER TABLE "suno_usage_logs" DROP COLUMN "requested_model";

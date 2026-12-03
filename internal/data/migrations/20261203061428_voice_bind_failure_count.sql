-- +goose Up
-- modify "suno_voices" table
ALTER TABLE "suno_voices" ADD COLUMN "bind_failure_count" bigint NOT NULL DEFAULT 0;

-- +goose Down
-- reverse: modify "suno_voices" table
ALTER TABLE "suno_voices" DROP COLUMN "bind_failure_count";

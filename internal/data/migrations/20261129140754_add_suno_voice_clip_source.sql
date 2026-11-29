-- +goose Up
-- modify "suno_voices" table
ALTER TABLE "suno_voices" ADD CONSTRAINT "suno_voice_source" CHECK ((source)::text = ANY ((ARRAY['recording'::character varying, 'generated_clip'::character varying])::text[])), ADD COLUMN "source" character varying NOT NULL DEFAULT 'recording', ADD COLUMN "root_clip_id" character varying NOT NULL DEFAULT '', ADD COLUMN "sample_object_key" text NOT NULL DEFAULT '', ADD COLUMN "sample_duration_s" double precision NOT NULL DEFAULT 0, ADD COLUMN "image_url" text NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "suno_voices" table
ALTER TABLE "suno_voices" DROP COLUMN "image_url", DROP COLUMN "sample_duration_s", DROP COLUMN "sample_object_key", DROP COLUMN "root_clip_id", DROP COLUMN "source", DROP CONSTRAINT "suno_voice_source";

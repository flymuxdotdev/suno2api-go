-- +goose Up
-- Backfill last_used_at on existing suno_voices rows so recently active voices
-- are not treated as immediately idle/evictable after the column was added.
UPDATE "suno_voices"
SET "last_used_at" = COALESCE("updated_at", "created_at", NOW())
WHERE "last_used_at" IS NULL;

-- +goose Down
-- Data backfill is intentionally a no-op on down migration.
SELECT 1;

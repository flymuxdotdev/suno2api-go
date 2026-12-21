-- +goose Up
-- disable the enforcement of foreign-keys constraints
PRAGMA foreign_keys = off;
-- create "new_suno_clips" table
CREATE TABLE `new_suno_clips` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `clip_id` text NOT NULL, `task_id` uuid NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `request_id` text NOT NULL DEFAULT (''), `operation` text NOT NULL DEFAULT ('generate'), `upstream_status` text NOT NULL DEFAULT ('submitted'), `media_status` text NOT NULL DEFAULT ('pending'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `title` text NOT NULL DEFAULT (''), `model` text NOT NULL DEFAULT (''), `style` text NOT NULL DEFAULT (''), `lyrics` text NOT NULL DEFAULT (''), `description` text NOT NULL DEFAULT (''), `clip_type` text NOT NULL DEFAULT (''), `duration` real NULL, `song_url` text NOT NULL DEFAULT (''), `upstream_created_at` text NOT NULL DEFAULT (''), `upstream_audio_url` text NOT NULL DEFAULT (''), `upstream_cover_url` text NOT NULL DEFAULT (''), `upstream_cover_large_url` text NOT NULL DEFAULT (''), `audio_object_key` text NOT NULL DEFAULT (''), `cover_object_key` text NOT NULL DEFAULT (''), `cover_large_object_key` text NOT NULL DEFAULT (''), `shadow_clip_id` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `suno_clip_media_status` CHECK (media_status IN ('pending', 'processing', 'ready', 'failed')), CONSTRAINT `suno_clip_upstream_status` CHECK (upstream_status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
-- copy rows from old table "suno_clips" to new temporary table "new_suno_clips"
INSERT INTO `new_suno_clips` (`id`, `created_at`, `updated_at`, `clip_id`, `task_id`, `account_id`, `api_key_id`, `request_id`, `operation`, `upstream_status`, `media_status`, `error_stage`, `error_message`, `title`, `model`, `style`, `lyrics`, `description`, `clip_type`, `duration`, `song_url`, `upstream_created_at`, `upstream_audio_url`, `upstream_cover_url`, `upstream_cover_large_url`, `audio_object_key`, `cover_object_key`, `cover_large_object_key`, `credits_used`) SELECT `id`, `created_at`, `updated_at`, `clip_id`, `task_id`, `account_id`, `api_key_id`, `request_id`, `operation`, `upstream_status`, `media_status`, `error_stage`, `error_message`, `title`, `model`, `style`, `lyrics`, `description`, `clip_type`, `duration`, `song_url`, `upstream_created_at`, `upstream_audio_url`, `upstream_cover_url`, `upstream_cover_large_url`, `audio_object_key`, `cover_object_key`, `cover_large_object_key`, `credits_used` FROM `suno_clips`;
-- drop "suno_clips" table after copying rows
DROP TABLE `suno_clips`;
-- rename temporary table "new_suno_clips" to "suno_clips"
ALTER TABLE `new_suno_clips` RENAME TO `suno_clips`;
-- create index "suno_clips_clip_id_key" to table: "suno_clips"
CREATE UNIQUE INDEX `suno_clips_clip_id_key` ON `suno_clips` (`clip_id`);
-- create index "sunoclip_updated_at" to table: "suno_clips"
CREATE INDEX `sunoclip_updated_at` ON `suno_clips` (`updated_at`);
-- create index "sunoclip_task_id_created_at" to table: "suno_clips"
CREATE INDEX `sunoclip_task_id_created_at` ON `suno_clips` (`task_id`, `created_at`);
-- create index "sunoclip_api_key_id_created_at" to table: "suno_clips"
CREATE INDEX `sunoclip_api_key_id_created_at` ON `suno_clips` (`api_key_id`, `created_at`);
-- create index "sunoclip_account_id_created_at" to table: "suno_clips"
CREATE INDEX `sunoclip_account_id_created_at` ON `suno_clips` (`account_id`, `created_at`);
-- create index "sunoclip_upstream_status_media_status" to table: "suno_clips"
CREATE INDEX `sunoclip_upstream_status_media_status` ON `suno_clips` (`upstream_status`, `media_status`);
-- add column "allowed_tiers" to table: "suno_groups"
ALTER TABLE `suno_groups` ADD COLUMN `allowed_tiers` json NULL;
-- enable back the enforcement of foreign-keys constraints
PRAGMA foreign_keys = on;

-- +goose Down
-- reverse: add column "allowed_tiers" to table: "suno_groups"
ALTER TABLE `suno_groups` DROP COLUMN `allowed_tiers`;
-- reverse: create index "sunoclip_upstream_status_media_status" to table: "suno_clips"
DROP INDEX `sunoclip_upstream_status_media_status`;
-- reverse: create index "sunoclip_account_id_created_at" to table: "suno_clips"
DROP INDEX `sunoclip_account_id_created_at`;
-- reverse: create index "sunoclip_api_key_id_created_at" to table: "suno_clips"
DROP INDEX `sunoclip_api_key_id_created_at`;
-- reverse: create index "sunoclip_task_id_created_at" to table: "suno_clips"
DROP INDEX `sunoclip_task_id_created_at`;
-- reverse: create index "sunoclip_updated_at" to table: "suno_clips"
DROP INDEX `sunoclip_updated_at`;
-- reverse: create index "suno_clips_clip_id_key" to table: "suno_clips"
DROP INDEX `suno_clips_clip_id_key`;
-- reverse: create "new_suno_clips" table
DROP TABLE `new_suno_clips`;

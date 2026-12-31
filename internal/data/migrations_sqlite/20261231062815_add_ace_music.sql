-- +goose Up
-- create "ace_accounts" table
CREATE TABLE `ace_accounts` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `note` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('active'), `status_message` text NULL, `tier` text NOT NULL DEFAULT ('free'), `plan_id` text NOT NULL DEFAULT (''), `models` json NULL, `model_mapping` json NULL, `credentials_encrypted` text NOT NULL, `token_expires_at` datetime NULL, `cooldown_until` datetime NULL, `cooldown_reason` text NULL, `priority` integer NOT NULL DEFAULT (0), `weight` integer NOT NULL DEFAULT (1), `position` integer NOT NULL DEFAULT (0), `group_id` uuid NULL, `proxy_id` uuid NULL, `last_used_at` datetime NULL, `success_count` integer NOT NULL DEFAULT (0), `failure_count` integer NOT NULL DEFAULT (0), `refresh_failure_count` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `ace_account_status` CHECK (status IN ('active', 'disabled', 'error')), CONSTRAINT `ace_account_weight` CHECK (weight >= 1));
-- create index "aceaccount_updated_at" to table: "ace_accounts"
CREATE INDEX `aceaccount_updated_at` ON `ace_accounts` (`updated_at`);
-- create index "aceaccount_position_created_at" to table: "ace_accounts"
CREATE INDEX `aceaccount_position_created_at` ON `ace_accounts` (`position`, `created_at`);
-- create index "aceaccount_status" to table: "ace_accounts"
CREATE INDEX `aceaccount_status` ON `ace_accounts` (`status`);
-- create index "aceaccount_group_id" to table: "ace_accounts"
CREATE INDEX `aceaccount_group_id` ON `ace_accounts` (`group_id`);
-- create index "aceaccount_proxy_id" to table: "ace_accounts"
CREATE INDEX `aceaccount_proxy_id` ON `ace_accounts` (`proxy_id`);
-- create "ace_clips" table
CREATE TABLE `ace_clips` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `clip_id` text NOT NULL, `task_id` uuid NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `request_id` text NOT NULL DEFAULT (''), `operation` text NOT NULL DEFAULT ('generate'), `upstream_status` text NOT NULL DEFAULT ('submitted'), `media_status` text NOT NULL DEFAULT ('pending'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `title` text NOT NULL DEFAULT (''), `model` text NOT NULL DEFAULT (''), `style` text NOT NULL DEFAULT (''), `lyrics` text NOT NULL DEFAULT (''), `description` text NOT NULL DEFAULT (''), `duration` real NULL, `song_url` text NOT NULL DEFAULT (''), `upstream_created_at` text NOT NULL DEFAULT (''), `upstream_audio_url` text NOT NULL DEFAULT (''), `upstream_cover_url` text NOT NULL DEFAULT (''), `audio_object_key` text NOT NULL DEFAULT (''), `cover_object_key` text NOT NULL DEFAULT (''), `wav_object_key` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `ace_clip_media_status` CHECK (media_status IN ('pending', 'processing', 'ready', 'failed')), CONSTRAINT `ace_clip_upstream_status` CHECK (upstream_status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
-- create index "ace_clips_clip_id_key" to table: "ace_clips"
CREATE UNIQUE INDEX `ace_clips_clip_id_key` ON `ace_clips` (`clip_id`);
-- create index "aceclip_updated_at" to table: "ace_clips"
CREATE INDEX `aceclip_updated_at` ON `ace_clips` (`updated_at`);
-- create index "aceclip_task_id_created_at" to table: "ace_clips"
CREATE INDEX `aceclip_task_id_created_at` ON `ace_clips` (`task_id`, `created_at`);
-- create index "aceclip_api_key_id_created_at" to table: "ace_clips"
CREATE INDEX `aceclip_api_key_id_created_at` ON `ace_clips` (`api_key_id`, `created_at`);
-- create index "aceclip_account_id_created_at" to table: "ace_clips"
CREATE INDEX `aceclip_account_id_created_at` ON `ace_clips` (`account_id`, `created_at`);
-- create index "aceclip_upstream_status_media_status" to table: "ace_clips"
CREATE INDEX `aceclip_upstream_status_media_status` ON `ace_clips` (`upstream_status`, `media_status`);
-- create "ace_tasks" table
CREATE TABLE `ace_tasks` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `request_id` text NOT NULL, `api_key_id` uuid NOT NULL, `account_id` uuid NULL, `operation` text NOT NULL DEFAULT ('generate'), `model` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('submitted'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), `result` json NULL, `submit_deadline_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `ace_task_status` CHECK (status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
-- create index "ace_tasks_request_id_key" to table: "ace_tasks"
CREATE UNIQUE INDEX `ace_tasks_request_id_key` ON `ace_tasks` (`request_id`);
-- create index "acetask_updated_at" to table: "ace_tasks"
CREATE INDEX `acetask_updated_at` ON `ace_tasks` (`updated_at`);
-- create index "acetask_api_key_id_created_at" to table: "ace_tasks"
CREATE INDEX `acetask_api_key_id_created_at` ON `ace_tasks` (`api_key_id`, `created_at`);
-- create index "acetask_status_updated_at" to table: "ace_tasks"
CREATE INDEX `acetask_status_updated_at` ON `ace_tasks` (`status`, `updated_at`);
-- create index "acetask_status_submit_deadline_at" to table: "ace_tasks"
CREATE INDEX `acetask_status_submit_deadline_at` ON `ace_tasks` (`status`, `submit_deadline_at`);
-- create "ace_uploads" table
CREATE TABLE `ace_uploads` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `api_key_id` uuid NOT NULL, `account_id` uuid NOT NULL, `kind` text NOT NULL DEFAULT ('audio'), `status` text NOT NULL DEFAULT ('processing'), `filename` text NOT NULL DEFAULT (''), `title` text NOT NULL DEFAULT (''), `content_type` text NOT NULL DEFAULT (''), `size` integer NOT NULL DEFAULT (0), `upstream_id` text NOT NULL DEFAULT (''), `upstream_url` text NOT NULL DEFAULT (''), `object_key` text NOT NULL DEFAULT (''), `duration` real NULL, `lyrics` text NOT NULL DEFAULT (''), `abc` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), PRIMARY KEY (`id`), CONSTRAINT `ace_upload_kind` CHECK (kind IN ('audio', 'sheet', 'media', 'step_ref')), CONSTRAINT `ace_upload_status` CHECK (status IN ('uploading', 'processing', 'ready', 'error')));
-- create index "aceupload_updated_at" to table: "ace_uploads"
CREATE INDEX `aceupload_updated_at` ON `ace_uploads` (`updated_at`);
-- create index "aceupload_api_key_id_created_at" to table: "ace_uploads"
CREATE INDEX `aceupload_api_key_id_created_at` ON `ace_uploads` (`api_key_id`, `created_at`);
-- create index "aceupload_account_id_created_at" to table: "ace_uploads"
CREATE INDEX `aceupload_account_id_created_at` ON `ace_uploads` (`account_id`, `created_at`);
-- create index "aceupload_upstream_id" to table: "ace_uploads"
CREATE INDEX `aceupload_upstream_id` ON `ace_uploads` (`upstream_id`);
-- create index "aceupload_status_updated_at" to table: "ace_uploads"
CREATE INDEX `aceupload_status_updated_at` ON `ace_uploads` (`status`, `updated_at`);

-- +goose Down
-- reverse: create index "aceupload_status_updated_at" to table: "ace_uploads"
DROP INDEX `aceupload_status_updated_at`;
-- reverse: create index "aceupload_upstream_id" to table: "ace_uploads"
DROP INDEX `aceupload_upstream_id`;
-- reverse: create index "aceupload_account_id_created_at" to table: "ace_uploads"
DROP INDEX `aceupload_account_id_created_at`;
-- reverse: create index "aceupload_api_key_id_created_at" to table: "ace_uploads"
DROP INDEX `aceupload_api_key_id_created_at`;
-- reverse: create index "aceupload_updated_at" to table: "ace_uploads"
DROP INDEX `aceupload_updated_at`;
-- reverse: create "ace_uploads" table
DROP TABLE `ace_uploads`;
-- reverse: create index "acetask_status_submit_deadline_at" to table: "ace_tasks"
DROP INDEX `acetask_status_submit_deadline_at`;
-- reverse: create index "acetask_status_updated_at" to table: "ace_tasks"
DROP INDEX `acetask_status_updated_at`;
-- reverse: create index "acetask_api_key_id_created_at" to table: "ace_tasks"
DROP INDEX `acetask_api_key_id_created_at`;
-- reverse: create index "acetask_updated_at" to table: "ace_tasks"
DROP INDEX `acetask_updated_at`;
-- reverse: create index "ace_tasks_request_id_key" to table: "ace_tasks"
DROP INDEX `ace_tasks_request_id_key`;
-- reverse: create "ace_tasks" table
DROP TABLE `ace_tasks`;
-- reverse: create index "aceclip_upstream_status_media_status" to table: "ace_clips"
DROP INDEX `aceclip_upstream_status_media_status`;
-- reverse: create index "aceclip_account_id_created_at" to table: "ace_clips"
DROP INDEX `aceclip_account_id_created_at`;
-- reverse: create index "aceclip_api_key_id_created_at" to table: "ace_clips"
DROP INDEX `aceclip_api_key_id_created_at`;
-- reverse: create index "aceclip_task_id_created_at" to table: "ace_clips"
DROP INDEX `aceclip_task_id_created_at`;
-- reverse: create index "aceclip_updated_at" to table: "ace_clips"
DROP INDEX `aceclip_updated_at`;
-- reverse: create index "ace_clips_clip_id_key" to table: "ace_clips"
DROP INDEX `ace_clips_clip_id_key`;
-- reverse: create "ace_clips" table
DROP TABLE `ace_clips`;
-- reverse: create index "aceaccount_proxy_id" to table: "ace_accounts"
DROP INDEX `aceaccount_proxy_id`;
-- reverse: create index "aceaccount_group_id" to table: "ace_accounts"
DROP INDEX `aceaccount_group_id`;
-- reverse: create index "aceaccount_status" to table: "ace_accounts"
DROP INDEX `aceaccount_status`;
-- reverse: create index "aceaccount_position_created_at" to table: "ace_accounts"
DROP INDEX `aceaccount_position_created_at`;
-- reverse: create index "aceaccount_updated_at" to table: "ace_accounts"
DROP INDEX `aceaccount_updated_at`;
-- reverse: create "ace_accounts" table
DROP TABLE `ace_accounts`;

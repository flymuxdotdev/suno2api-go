-- +goose Up
-- disable the enforcement of foreign-keys constraints
PRAGMA foreign_keys = off;
-- create "new_suno_accounts" table
CREATE TABLE `new_suno_accounts` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `note` text NOT NULL DEFAULT (''), `auth_type` text NOT NULL DEFAULT ('oauth'), `base_url` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('active'), `status_message` text NULL, `tier` text NOT NULL DEFAULT ('free'), `plan_id` text NOT NULL DEFAULT (''), `models` json NULL, `model_mapping` json NULL, `credentials_encrypted` text NOT NULL, `token_expires_at` datetime NULL, `cooldown_until` datetime NULL, `cooldown_reason` text NULL, `priority` integer NOT NULL DEFAULT (0), `weight` integer NOT NULL DEFAULT (1), `max_concurrency` integer NOT NULL DEFAULT (5), `position` integer NOT NULL DEFAULT (0), `group_id` uuid NULL, `proxy_id` uuid NULL, `last_used_at` datetime NULL, `success_count` integer NOT NULL DEFAULT (0), `failure_count` integer NOT NULL DEFAULT (0), `refresh_failure_count` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `suno_account_auth_type` CHECK (auth_type IN ('oauth', 'v0')), CONSTRAINT `suno_account_max_concurrency` CHECK (max_concurrency >= 0), CONSTRAINT `suno_account_status` CHECK (status IN ('active', 'disabled', 'error')), CONSTRAINT `suno_account_tier` CHECK (tier IN ('free', 'pro', 'premier')), CONSTRAINT `suno_account_weight` CHECK (weight >= 1));
-- copy rows from old table "suno_accounts" to new temporary table "new_suno_accounts"
INSERT INTO `new_suno_accounts` (`id`, `created_at`, `updated_at`, `name`, `note`, `auth_type`, `status`, `status_message`, `tier`, `plan_id`, `models`, `model_mapping`, `credentials_encrypted`, `token_expires_at`, `cooldown_until`, `cooldown_reason`, `priority`, `weight`, `max_concurrency`, `position`, `group_id`, `proxy_id`, `last_used_at`, `success_count`, `failure_count`, `refresh_failure_count`) SELECT `id`, `created_at`, `updated_at`, `name`, `note`, `auth_type`, `status`, `status_message`, `tier`, `plan_id`, `models`, `model_mapping`, `credentials_encrypted`, `token_expires_at`, `cooldown_until`, `cooldown_reason`, `priority`, `weight`, `max_concurrency`, `position`, `group_id`, `proxy_id`, `last_used_at`, `success_count`, `failure_count`, `refresh_failure_count` FROM `suno_accounts`;
-- drop "suno_accounts" table after copying rows
DROP TABLE `suno_accounts`;
-- rename temporary table "new_suno_accounts" to "suno_accounts"
ALTER TABLE `new_suno_accounts` RENAME TO `suno_accounts`;
-- create index "sunoaccount_updated_at" to table: "suno_accounts"
CREATE INDEX `sunoaccount_updated_at` ON `suno_accounts` (`updated_at`);
-- create index "sunoaccount_position_created_at" to table: "suno_accounts"
CREATE INDEX `sunoaccount_position_created_at` ON `suno_accounts` (`position`, `created_at`);
-- create index "sunoaccount_status" to table: "suno_accounts"
CREATE INDEX `sunoaccount_status` ON `suno_accounts` (`status`);
-- create index "sunoaccount_group_id" to table: "suno_accounts"
CREATE INDEX `sunoaccount_group_id` ON `suno_accounts` (`group_id`);
-- create index "sunoaccount_proxy_id" to table: "suno_accounts"
CREATE INDEX `sunoaccount_proxy_id` ON `suno_accounts` (`proxy_id`);
-- create "new_suno_tasks" table
CREATE TABLE `new_suno_tasks` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `request_id` text NOT NULL, `submitting_attempt` integer NULL, `api_key_id` uuid NOT NULL, `account_id` uuid NULL, `upstream_task_id` text NOT NULL DEFAULT (''), `operation` text NOT NULL DEFAULT ('generate'), `model` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('submitted'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), `result` json NULL, `submit_deadline_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_task_status` CHECK (status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
-- copy rows from old table "suno_tasks" to new temporary table "new_suno_tasks"
INSERT INTO `new_suno_tasks` (`id`, `created_at`, `updated_at`, `request_id`, `submitting_attempt`, `api_key_id`, `account_id`, `operation`, `model`, `status`, `error_stage`, `error_message`, `credits_used`, `result`, `submit_deadline_at`) SELECT `id`, `created_at`, `updated_at`, `request_id`, `submitting_attempt`, `api_key_id`, `account_id`, `operation`, `model`, `status`, `error_stage`, `error_message`, `credits_used`, `result`, `submit_deadline_at` FROM `suno_tasks`;
-- drop "suno_tasks" table after copying rows
DROP TABLE `suno_tasks`;
-- rename temporary table "new_suno_tasks" to "suno_tasks"
ALTER TABLE `new_suno_tasks` RENAME TO `suno_tasks`;
-- create index "suno_tasks_request_id_key" to table: "suno_tasks"
CREATE UNIQUE INDEX `suno_tasks_request_id_key` ON `suno_tasks` (`request_id`);
-- create index "sunotask_updated_at" to table: "suno_tasks"
CREATE INDEX `sunotask_updated_at` ON `suno_tasks` (`updated_at`);
-- create index "sunotask_api_key_id_created_at" to table: "suno_tasks"
CREATE INDEX `sunotask_api_key_id_created_at` ON `suno_tasks` (`api_key_id`, `created_at`);
-- create index "sunotask_status_updated_at" to table: "suno_tasks"
CREATE INDEX `sunotask_status_updated_at` ON `suno_tasks` (`status`, `updated_at`);
-- create index "sunotask_status_submit_deadline_at" to table: "suno_tasks"
CREATE INDEX `sunotask_status_submit_deadline_at` ON `suno_tasks` (`status`, `submit_deadline_at`);
-- enable back the enforcement of foreign-keys constraints
PRAGMA foreign_keys = on;

-- +goose Down
PRAGMA foreign_keys = off;
-- abort rollback if any remote v0 task reference exists so upstream_task_id is never silently dropped
CREATE TEMP TABLE `_guard_v0_down_tasks` (`ok` integer NOT NULL CHECK (`ok` = 1));
INSERT INTO `_guard_v0_down_tasks` SELECT CASE WHEN EXISTS (SELECT 1 FROM `suno_tasks` WHERE `upstream_task_id` <> '') THEN 0 ELSE 1 END;
DROP TABLE `_guard_v0_down_tasks`;
-- reverse: add column "upstream_task_id" to table "suno_tasks"
ALTER TABLE `suno_tasks` DROP COLUMN `upstream_task_id`;
-- reverse: add column "base_url" and relax auth_type check on table "suno_accounts"
-- copying all rows without filtering ensures the CHECK (auth_type = 'oauth') constraint aborts rollback if any v0 account still exists
CREATE TABLE `old_suno_accounts` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `note` text NOT NULL DEFAULT (''), `auth_type` text NOT NULL DEFAULT ('oauth'), `status` text NOT NULL DEFAULT ('active'), `status_message` text NULL, `tier` text NOT NULL DEFAULT ('free'), `plan_id` text NOT NULL DEFAULT (''), `models` json NULL, `model_mapping` json NULL, `credentials_encrypted` text NOT NULL, `token_expires_at` datetime NULL, `cooldown_until` datetime NULL, `cooldown_reason` text NULL, `priority` integer NOT NULL DEFAULT (0), `weight` integer NOT NULL DEFAULT (1), `max_concurrency` integer NOT NULL DEFAULT (5), `position` integer NOT NULL DEFAULT (0), `group_id` uuid NULL, `proxy_id` uuid NULL, `last_used_at` datetime NULL, `success_count` integer NOT NULL DEFAULT (0), `failure_count` integer NOT NULL DEFAULT (0), `refresh_failure_count` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `suno_account_auth_type` CHECK (auth_type = 'oauth'), CONSTRAINT `suno_account_max_concurrency` CHECK (max_concurrency >= 0), CONSTRAINT `suno_account_status` CHECK (status IN ('active', 'disabled', 'error')), CONSTRAINT `suno_account_tier` CHECK (tier IN ('free', 'pro', 'premier')), CONSTRAINT `suno_account_weight` CHECK (weight >= 1));
INSERT INTO `old_suno_accounts` (`id`, `created_at`, `updated_at`, `name`, `note`, `auth_type`, `status`, `status_message`, `tier`, `plan_id`, `models`, `model_mapping`, `credentials_encrypted`, `token_expires_at`, `cooldown_until`, `cooldown_reason`, `priority`, `weight`, `max_concurrency`, `position`, `group_id`, `proxy_id`, `last_used_at`, `success_count`, `failure_count`, `refresh_failure_count`) SELECT `id`, `created_at`, `updated_at`, `name`, `note`, `auth_type`, `status`, `status_message`, `tier`, `plan_id`, `models`, `model_mapping`, `credentials_encrypted`, `token_expires_at`, `cooldown_until`, `cooldown_reason`, `priority`, `weight`, `max_concurrency`, `position`, `group_id`, `proxy_id`, `last_used_at`, `success_count`, `failure_count`, `refresh_failure_count` FROM `suno_accounts`;
DROP TABLE `suno_accounts`;
ALTER TABLE `old_suno_accounts` RENAME TO `suno_accounts`;
CREATE INDEX `sunoaccount_updated_at` ON `suno_accounts` (`updated_at`);
CREATE INDEX `sunoaccount_position_created_at` ON `suno_accounts` (`position`, `created_at`);
CREATE INDEX `sunoaccount_status` ON `suno_accounts` (`status`);
CREATE INDEX `sunoaccount_group_id` ON `suno_accounts` (`group_id`);
CREATE INDEX `sunoaccount_proxy_id` ON `suno_accounts` (`proxy_id`);
PRAGMA foreign_keys = on;

-- +goose Up
-- add column "submitting_attempt" to table: "suno_tasks"
ALTER TABLE `suno_tasks` ADD COLUMN `submitting_attempt` integer NULL;
-- create "auth_email_tokens" table
CREATE TABLE `auth_email_tokens` (`id` integer NOT NULL PRIMARY KEY AUTOINCREMENT, `kind` text NOT NULL, `token_hash` text NOT NULL, `user_id` uuid NOT NULL, `issued_at` integer NOT NULL, `expires_at` integer NOT NULL);
-- create index "authemailtoken_kind_token_hash" to table: "auth_email_tokens"
CREATE UNIQUE INDEX `authemailtoken_kind_token_hash` ON `auth_email_tokens` (`kind`, `token_hash`);
-- create index "authemailtoken_user_id" to table: "auth_email_tokens"
CREATE INDEX `authemailtoken_user_id` ON `auth_email_tokens` (`user_id`);
-- create index "authemailtoken_expires_at" to table: "auth_email_tokens"
CREATE INDEX `authemailtoken_expires_at` ON `auth_email_tokens` (`expires_at`);
-- create "auth_sessions" table
CREATE TABLE `auth_sessions` (`token_hash` text NOT NULL, `user_id` uuid NOT NULL, `ip` text NOT NULL, `user_agent` text NOT NULL, `created_at` integer NOT NULL, `expires_at` integer NOT NULL, PRIMARY KEY (`token_hash`));
-- create index "authsession_user_id" to table: "auth_sessions"
CREATE INDEX `authsession_user_id` ON `auth_sessions` (`user_id`);
-- create index "authsession_expires_at" to table: "auth_sessions"
CREATE INDEX `authsession_expires_at` ON `auth_sessions` (`expires_at`);
-- create "background_jobs" table
CREATE TABLE `background_jobs` (`id` uuid NOT NULL, `type` text NOT NULL, `queue` text NOT NULL, `status` text NOT NULL, `payload` blob NOT NULL, `task_key` text NULL, `unique_key` text NULL, `unique_until` integer NOT NULL DEFAULT (0), `run_at` integer NOT NULL, `lease_until` integer NOT NULL DEFAULT (0), `lease_token` text NOT NULL DEFAULT (''), `attempts` integer NOT NULL DEFAULT (0), `max_retries` integer NOT NULL, `timeout_ms` integer NOT NULL, `cancel_requested` bool NOT NULL DEFAULT (false), `last_error` text NOT NULL DEFAULT (''), `deadline_at` integer NULL, `created_at` integer NOT NULL, `updated_at` integer NOT NULL, PRIMARY KEY (`id`));
-- create index "backgroundjob_queue_status_run_at_id" to table: "background_jobs"
CREATE INDEX `backgroundjob_queue_status_run_at_id` ON `background_jobs` (`queue`, `status`, `run_at`, `id`);
-- create index "backgroundjob_status_lease_until" to table: "background_jobs"
CREATE INDEX `backgroundjob_status_lease_until` ON `background_jobs` (`status`, `lease_until`);
-- create index "backgroundjob_status_updated_at" to table: "background_jobs"
CREATE INDEX `backgroundjob_status_updated_at` ON `background_jobs` (`status`, `updated_at`);
-- create index "backgroundjob_queue_task_key" to table: "background_jobs"
CREATE UNIQUE INDEX `backgroundjob_queue_task_key` ON `background_jobs` (`queue`, `task_key`);
-- create "background_job_uniques" table
CREATE TABLE `background_job_uniques` (`key` text NOT NULL, `owner_job_id` uuid NOT NULL, `until_ms` integer NOT NULL, PRIMARY KEY (`key`));
-- create index "backgroundjobunique_until_ms" to table: "background_job_uniques"
CREATE INDEX `backgroundjobunique_until_ms` ON `background_job_uniques` (`until_ms`);

-- +goose Down
-- reverse: create index "backgroundjobunique_until_ms" to table: "background_job_uniques"
DROP INDEX `backgroundjobunique_until_ms`;
-- reverse: create "background_job_uniques" table
DROP TABLE `background_job_uniques`;
-- reverse: create index "backgroundjob_queue_task_key" to table: "background_jobs"
DROP INDEX `backgroundjob_queue_task_key`;
-- reverse: create index "backgroundjob_status_updated_at" to table: "background_jobs"
DROP INDEX `backgroundjob_status_updated_at`;
-- reverse: create index "backgroundjob_status_lease_until" to table: "background_jobs"
DROP INDEX `backgroundjob_status_lease_until`;
-- reverse: create index "backgroundjob_queue_status_run_at_id" to table: "background_jobs"
DROP INDEX `backgroundjob_queue_status_run_at_id`;
-- reverse: create "background_jobs" table
DROP TABLE `background_jobs`;
-- reverse: create index "authsession_expires_at" to table: "auth_sessions"
DROP INDEX `authsession_expires_at`;
-- reverse: create index "authsession_user_id" to table: "auth_sessions"
DROP INDEX `authsession_user_id`;
-- reverse: create "auth_sessions" table
DROP TABLE `auth_sessions`;
-- reverse: create index "authemailtoken_expires_at" to table: "auth_email_tokens"
DROP INDEX `authemailtoken_expires_at`;
-- reverse: create index "authemailtoken_user_id" to table: "auth_email_tokens"
DROP INDEX `authemailtoken_user_id`;
-- reverse: create index "authemailtoken_kind_token_hash" to table: "auth_email_tokens"
DROP INDEX `authemailtoken_kind_token_hash`;
-- reverse: create "auth_email_tokens" table
DROP TABLE `auth_email_tokens`;
-- reverse: add column "submitting_attempt" to table: "suno_tasks"
ALTER TABLE `suno_tasks` DROP COLUMN `submitting_attempt`;

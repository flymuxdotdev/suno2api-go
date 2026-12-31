-- +goose Up
-- create "admin_api_keys" table
CREATE TABLE `admin_api_keys` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `key_hash` text NOT NULL, `masked_key` text NOT NULL, `expires_at` datetime NULL, `last_used_at` datetime NULL, `user_id` uuid NOT NULL, PRIMARY KEY (`id`), CONSTRAINT `admin_api_keys_users_admin_api_keys` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE);
-- create index "admin_api_keys_key_hash_key" to table: "admin_api_keys"
CREATE UNIQUE INDEX `admin_api_keys_key_hash_key` ON `admin_api_keys` (`key_hash`);
-- create index "adminapikey_updated_at" to table: "admin_api_keys"
CREATE INDEX `adminapikey_updated_at` ON `admin_api_keys` (`updated_at`);
-- create index "adminapikey_user_id" to table: "admin_api_keys"
CREATE INDEX `adminapikey_user_id` ON `admin_api_keys` (`user_id`);
-- create index "adminapikey_created_at" to table: "admin_api_keys"
CREATE INDEX `adminapikey_created_at` ON `admin_api_keys` (`created_at`);
-- create "roles" table
CREATE TABLE `roles` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `code` text NOT NULL, `name` text NOT NULL, `description` text NOT NULL DEFAULT (''), `is_builtin` bool NOT NULL DEFAULT (false), `is_super` bool NOT NULL DEFAULT (false), `permissions` json NOT NULL, PRIMARY KEY (`id`), CONSTRAINT `role_code_format` CHECK (instr(code,char(0))=0 AND length(code) BETWEEN 2 AND 64 AND substr(code,1,1) GLOB '[a-z]' AND code NOT GLOB '*[^a-z0-9_]*'));
-- create index "roles_code_key" to table: "roles"
CREATE UNIQUE INDEX `roles_code_key` ON `roles` (`code`);
-- create index "role_updated_at" to table: "roles"
CREATE INDEX `role_updated_at` ON `roles` (`updated_at`);
-- create "suno_api_keys" table
CREATE TABLE `suno_api_keys` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `description` text NOT NULL DEFAULT (''), `key_hash` text NOT NULL, `masked_key` text NOT NULL, `disabled` bool NOT NULL DEFAULT (false), `group_id` uuid NULL, `total_calls` integer NOT NULL DEFAULT (0), `successful_calls` integer NOT NULL DEFAULT (0), `songs` integer NOT NULL DEFAULT (0), `last_used_at` datetime NULL, PRIMARY KEY (`id`));
-- create index "suno_api_keys_key_hash_key" to table: "suno_api_keys"
CREATE UNIQUE INDEX `suno_api_keys_key_hash_key` ON `suno_api_keys` (`key_hash`);
-- create index "sunoapikey_updated_at" to table: "suno_api_keys"
CREATE INDEX `sunoapikey_updated_at` ON `suno_api_keys` (`updated_at`);
-- create index "sunoapikey_group_id" to table: "suno_api_keys"
CREATE INDEX `sunoapikey_group_id` ON `suno_api_keys` (`group_id`);
-- create index "sunoapikey_disabled" to table: "suno_api_keys"
CREATE INDEX `sunoapikey_disabled` ON `suno_api_keys` (`disabled`);
-- create index "sunoapikey_created_at" to table: "suno_api_keys"
CREATE INDEX `sunoapikey_created_at` ON `suno_api_keys` (`created_at`);
-- create "suno_accounts" table
CREATE TABLE `suno_accounts` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `note` text NOT NULL DEFAULT (''), `auth_type` text NOT NULL DEFAULT ('oauth'), `status` text NOT NULL DEFAULT ('active'), `status_message` text NULL, `tier` text NOT NULL DEFAULT ('free'), `plan_id` text NOT NULL DEFAULT (''), `models` json NULL, `model_mapping` json NULL, `credentials_encrypted` text NOT NULL, `token_expires_at` datetime NULL, `cooldown_until` datetime NULL, `cooldown_reason` text NULL, `priority` integer NOT NULL DEFAULT (0), `weight` integer NOT NULL DEFAULT (1), `max_concurrency` integer NOT NULL DEFAULT (5), `position` integer NOT NULL DEFAULT (0), `group_id` uuid NULL, `proxy_id` uuid NULL, `last_used_at` datetime NULL, `success_count` integer NOT NULL DEFAULT (0), `failure_count` integer NOT NULL DEFAULT (0), `refresh_failure_count` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `suno_account_auth_type` CHECK (auth_type = 'oauth'), CONSTRAINT `suno_account_max_concurrency` CHECK (max_concurrency >= 0), CONSTRAINT `suno_account_status` CHECK (status IN ('active', 'disabled', 'error')), CONSTRAINT `suno_account_tier` CHECK (tier IN ('free', 'pro', 'premier')), CONSTRAINT `suno_account_weight` CHECK (weight >= 1));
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
-- create "suno_clips" table
CREATE TABLE `suno_clips` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `clip_id` text NOT NULL, `task_id` uuid NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `request_id` text NOT NULL DEFAULT (''), `operation` text NOT NULL DEFAULT ('generate'), `upstream_status` text NOT NULL DEFAULT ('submitted'), `media_status` text NOT NULL DEFAULT ('pending'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `title` text NOT NULL DEFAULT (''), `model` text NOT NULL DEFAULT (''), `style` text NOT NULL DEFAULT (''), `lyrics` text NOT NULL DEFAULT (''), `description` text NOT NULL DEFAULT (''), `clip_type` text NOT NULL DEFAULT (''), `duration` real NULL, `song_url` text NOT NULL DEFAULT (''), `upstream_created_at` text NOT NULL DEFAULT (''), `upstream_audio_url` text NOT NULL DEFAULT (''), `upstream_cover_url` text NOT NULL DEFAULT (''), `upstream_cover_large_url` text NOT NULL DEFAULT (''), `audio_object_key` text NOT NULL DEFAULT (''), `cover_object_key` text NOT NULL DEFAULT (''), `cover_large_object_key` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), PRIMARY KEY (`id`), CONSTRAINT `suno_clip_media_status` CHECK (media_status IN ('pending', 'processing', 'ready', 'failed')), CONSTRAINT `suno_clip_upstream_status` CHECK (upstream_status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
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
-- create "suno_files" table
CREATE TABLE `suno_files` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `created_by_key_id` uuid NOT NULL, `status` text NOT NULL, `source` text NOT NULL, `filename` text NOT NULL DEFAULT (''), `size` integer NOT NULL DEFAULT (0), `object_key` text NOT NULL, `source_host` text NOT NULL DEFAULT (''), `error_code` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `last_used_at` datetime NULL, `upload_expires_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_file_source` CHECK (source IN ('upload', 'url', 'presigned')), CONSTRAINT `suno_file_status` CHECK (status IN ('awaiting_upload', 'processing', 'ready', 'error')));
-- create index "sunofile_updated_at" to table: "suno_files"
CREATE INDEX `sunofile_updated_at` ON `suno_files` (`updated_at`);
-- create index "sunofile_status_last_used_at" to table: "suno_files"
CREATE INDEX `sunofile_status_last_used_at` ON `suno_files` (`status`, `last_used_at`);
-- create index "sunofile_status_upload_expires_at" to table: "suno_files"
CREATE INDEX `sunofile_status_upload_expires_at` ON `suno_files` (`status`, `upload_expires_at`);
-- create index "sunofile_status_updated_at" to table: "suno_files"
CREATE INDEX `sunofile_status_updated_at` ON `suno_files` (`status`, `updated_at`);
-- create "suno_groups" table
CREATE TABLE `suno_groups` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `description` text NOT NULL DEFAULT (''), `dispatch` text NOT NULL DEFAULT ('inherit'), `priority_order` text NOT NULL DEFAULT ('inherit'), `models` json NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_group_dispatch` CHECK (dispatch IN ('inherit', 'priority', 'balanced')), CONSTRAINT `suno_group_priority_order` CHECK (priority_order IN ('inherit', 'high', 'low')));
-- create index "suno_groups_name_key" to table: "suno_groups"
CREATE UNIQUE INDEX `suno_groups_name_key` ON `suno_groups` (`name`);
-- create index "sunogroup_updated_at" to table: "suno_groups"
CREATE INDEX `sunogroup_updated_at` ON `suno_groups` (`updated_at`);
-- create index "sunogroup_created_at" to table: "suno_groups"
CREATE INDEX `sunogroup_created_at` ON `suno_groups` (`created_at`);
-- create "suno_proxies" table
CREATE TABLE `suno_proxies` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `protocol` text NOT NULL DEFAULT ('http'), `host` text NOT NULL, `port` integer NOT NULL, `username` text NULL, `password_encrypted` text NULL, `status` text NOT NULL DEFAULT ('active'), `max_accounts` integer NULL, `expires_at` datetime NULL, `fallback` text NOT NULL DEFAULT ('none'), `backup_proxy_id` uuid NULL, `note` text NOT NULL DEFAULT (''), `last_check` json NULL, `upstream_proxy_id` uuid NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_proxies_suno_proxies_downstream_proxies` FOREIGN KEY (`upstream_proxy_id`) REFERENCES `suno_proxies` (`id`) ON DELETE RESTRICT, CONSTRAINT `suno_proxy_fallback` CHECK (fallback IN ('none', 'backup', 'direct')), CONSTRAINT `suno_proxy_max_accounts` CHECK (max_accounts IS NULL OR max_accounts >= 1), CONSTRAINT `suno_proxy_no_self_upstream` CHECK (upstream_proxy_id IS NULL OR upstream_proxy_id <> id), CONSTRAINT `suno_proxy_port` CHECK (port >= 1 AND port <= 65535), CONSTRAINT `suno_proxy_protocol` CHECK (protocol IN ('http', 'https', 'socks5', 'socks5h')), CONSTRAINT `suno_proxy_status` CHECK (status IN ('active', 'disabled', 'expired')));
-- create index "sunoproxy_updated_at" to table: "suno_proxies"
CREATE INDEX `sunoproxy_updated_at` ON `suno_proxies` (`updated_at`);
-- create index "sunoproxy_status" to table: "suno_proxies"
CREATE INDEX `sunoproxy_status` ON `suno_proxies` (`status`);
-- create index "sunoproxy_expires_at" to table: "suno_proxies"
CREATE INDEX `sunoproxy_expires_at` ON `suno_proxies` (`expires_at`);
-- create index "sunoproxy_created_at" to table: "suno_proxies"
CREATE INDEX `sunoproxy_created_at` ON `suno_proxies` (`created_at`);
-- create index "sunoproxy_upstream_proxy_id" to table: "suno_proxies"
CREATE INDEX `sunoproxy_upstream_proxy_id` ON `suno_proxies` (`upstream_proxy_id`);
-- create "suno_resources" table
CREATE TABLE `suno_resources` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `resource_type` text NOT NULL, `resource_id` text NOT NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_resource_type` CHECK (resource_type IN ('clip', 'upload_session', 'midi_upload', 'stem_group', 'voice')));
-- create index "sunoresource_updated_at" to table: "suno_resources"
CREATE INDEX `sunoresource_updated_at` ON `suno_resources` (`updated_at`);
-- create index "sunoresource_resource_type_resource_id" to table: "suno_resources"
CREATE UNIQUE INDEX `sunoresource_resource_type_resource_id` ON `suno_resources` (`resource_type`, `resource_id`);
-- create index "sunoresource_api_key_id_resource_type" to table: "suno_resources"
CREATE INDEX `sunoresource_api_key_id_resource_type` ON `suno_resources` (`api_key_id`, `resource_type`);
-- create index "sunoresource_account_id" to table: "suno_resources"
CREATE INDEX `sunoresource_account_id` ON `suno_resources` (`account_id`);
-- create "suno_tasks" table
CREATE TABLE `suno_tasks` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `request_id` text NOT NULL, `api_key_id` uuid NOT NULL, `account_id` uuid NULL, `operation` text NOT NULL DEFAULT ('generate'), `model` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('submitted'), `error_stage` text NOT NULL DEFAULT (''), `error_message` text NOT NULL DEFAULT (''), `credits_used` integer NOT NULL DEFAULT (0), `result` json NULL, `submit_deadline_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_task_status` CHECK (status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')));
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
-- create "suno_usage_logs" table
CREATE TABLE `suno_usage_logs` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `request_id` text NOT NULL, `task_id` text NULL, `api_key_id` uuid NOT NULL, `api_key_name` text NOT NULL, `operation` text NOT NULL, `model` text NOT NULL DEFAULT (''), `requested_model` text NOT NULL DEFAULT (''), `endpoint` text NOT NULL, `status` text NOT NULL, `error_type` text NULL, `error_message` text NULL, `account_id` uuid NULL, `account_name` text NULL, `attempts` json NULL, `clips` json NULL, `request_params` json NULL, `credits` integer NOT NULL DEFAULT (0), `duration_ms` integer NOT NULL DEFAULT (0), `client_ip` text NOT NULL DEFAULT (''), `user_agent` text NOT NULL DEFAULT (''), PRIMARY KEY (`id`), CONSTRAINT `suno_usage_log_status` CHECK (status IN ('success', 'failed', 'running')));
-- create index "suno_usage_logs_request_id_key" to table: "suno_usage_logs"
CREATE UNIQUE INDEX `suno_usage_logs_request_id_key` ON `suno_usage_logs` (`request_id`);
-- create index "sunousagelog_updated_at" to table: "suno_usage_logs"
CREATE INDEX `sunousagelog_updated_at` ON `suno_usage_logs` (`updated_at`);
-- create index "sunousagelog_created_at" to table: "suno_usage_logs"
CREATE INDEX `sunousagelog_created_at` ON `suno_usage_logs` (`created_at`);
-- create index "sunousagelog_api_key_id_created_at" to table: "suno_usage_logs"
CREATE INDEX `sunousagelog_api_key_id_created_at` ON `suno_usage_logs` (`api_key_id`, `created_at`);
-- create index "sunousagelog_account_id_created_at" to table: "suno_usage_logs"
CREATE INDEX `sunousagelog_account_id_created_at` ON `suno_usage_logs` (`account_id`, `created_at`);
-- create index "sunousagelog_status_created_at" to table: "suno_usage_logs"
CREATE INDEX `sunousagelog_status_created_at` ON `suno_usage_logs` (`status`, `created_at`);
-- create "suno_voices" table
CREATE TABLE `suno_voices` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `api_key_id` uuid NOT NULL, `source` text NOT NULL DEFAULT ('recording'), `root_clip_id` text NOT NULL DEFAULT (''), `source_recording_id` text NOT NULL DEFAULT (''), `sample_object_key` text NOT NULL DEFAULT (''), `sample_duration_s` real NOT NULL DEFAULT (0), `image_url` text NOT NULL DEFAULT (''), `name` text NOT NULL DEFAULT (''), `description` text NOT NULL DEFAULT (''), `language` text NOT NULL DEFAULT ('zh'), `state` text NOT NULL DEFAULT ('ready'), `error_message` text NOT NULL DEFAULT (''), `bind_lease_until` datetime NULL, `bind_failure_count` integer NOT NULL DEFAULT (0), `last_used_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_voice_source` CHECK (source IN ('recording', 'generated_clip')), CONSTRAINT `suno_voice_state` CHECK (state IN ('ready', 'error')));
-- create index "sunovoice_updated_at" to table: "suno_voices"
CREATE INDEX `sunovoice_updated_at` ON `suno_voices` (`updated_at`);
-- create index "sunovoice_api_key_id_created_at" to table: "suno_voices"
CREATE INDEX `sunovoice_api_key_id_created_at` ON `suno_voices` (`api_key_id`, `created_at`);
-- create index "sunovoice_state" to table: "suno_voices"
CREATE INDEX `sunovoice_state` ON `suno_voices` (`state`);
-- create index "sunovoice_last_used_at" to table: "suno_voices"
CREATE INDEX `sunovoice_last_used_at` ON `suno_voices` (`last_used_at`);
-- create "suno_voice_instances" table
CREATE TABLE `suno_voice_instances` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `voice_id` uuid NOT NULL, `account_id` uuid NOT NULL, `native_persona_id` text NOT NULL DEFAULT (''), `source_recording_id` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('ready'), `unavailable_reason` text NOT NULL DEFAULT (''), `generation` integer NOT NULL DEFAULT (1), `last_checked_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_voice_instance_status` CHECK (status IN ('ready', 'unavailable')));
-- create index "sunovoiceinstance_updated_at" to table: "suno_voice_instances"
CREATE INDEX `sunovoiceinstance_updated_at` ON `suno_voice_instances` (`updated_at`);
-- create index "sunovoiceinstance_account_id_native_persona_id" to table: "suno_voice_instances"
CREATE UNIQUE INDEX `sunovoiceinstance_account_id_native_persona_id` ON `suno_voice_instances` (`account_id`, `native_persona_id`);
-- create index "sunovoiceinstance_voice_id_status" to table: "suno_voice_instances"
CREATE INDEX `sunovoiceinstance_voice_id_status` ON `suno_voice_instances` (`voice_id`, `status`);
-- create index "sunovoiceinstance_voice_id_account_id" to table: "suno_voice_instances"
CREATE UNIQUE INDEX `sunovoiceinstance_voice_id_account_id` ON `suno_voice_instances` (`voice_id`, `account_id`) WHERE status = 'ready';
-- create index "sunovoiceinstance_account_id_status" to table: "suno_voice_instances"
CREATE INDEX `sunovoiceinstance_account_id_status` ON `suno_voice_instances` (`account_id`, `status`);
-- create "suno_voice_phrases" table
CREATE TABLE `suno_voice_phrases` (`id` text NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `language` text NOT NULL DEFAULT ('zh'), `phrase_text` text NOT NULL DEFAULT (''), PRIMARY KEY (`id`));
-- create index "sunovoicephrase_updated_at" to table: "suno_voice_phrases"
CREATE INDEX `sunovoicephrase_updated_at` ON `suno_voice_phrases` (`updated_at`);
-- create index "sunovoicephrase_api_key_id_created_at" to table: "suno_voice_phrases"
CREATE INDEX `sunovoicephrase_api_key_id_created_at` ON `suno_voice_phrases` (`api_key_id`, `created_at`);
-- create "suno_voice_recordings" table
CREATE TABLE `suno_voice_recordings` (`id` text NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `kind` text NOT NULL DEFAULT ('source'), `processed_clip_id` text NOT NULL DEFAULT (''), `sample_object_key` text NOT NULL DEFAULT (''), `vocal_start_s` real NOT NULL DEFAULT (0), `vocal_end_s` real NOT NULL DEFAULT (0), `voice_id` uuid NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_voice_recording_kind` CHECK (kind IN ('source', 'verification')));
-- create index "sunovoicerecording_updated_at" to table: "suno_voice_recordings"
CREATE INDEX `sunovoicerecording_updated_at` ON `suno_voice_recordings` (`updated_at`);
-- create index "sunovoicerecording_api_key_id_kind_created_at" to table: "suno_voice_recordings"
CREATE INDEX `sunovoicerecording_api_key_id_kind_created_at` ON `suno_voice_recordings` (`api_key_id`, `kind`, `created_at`);
-- create index "sunovoicerecording_account_id" to table: "suno_voice_recordings"
CREATE INDEX `sunovoicerecording_account_id` ON `suno_voice_recordings` (`account_id`);
-- create index "sunovoicerecording_voice_id" to table: "suno_voice_recordings"
CREATE INDEX `sunovoicerecording_voice_id` ON `suno_voice_recordings` (`voice_id`);
-- create "suno_voice_verifications" table
CREATE TABLE `suno_voice_verifications` (`id` text NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `account_id` uuid NOT NULL, `api_key_id` uuid NOT NULL, `voice_recording_id` text NOT NULL DEFAULT (''), `verification_recording_id` text NOT NULL DEFAULT (''), `phrase_id` text NOT NULL DEFAULT (''), `phrase_text` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('pending'), `rejection_reason` text NOT NULL DEFAULT (''), `voice_id` uuid NULL, PRIMARY KEY (`id`), CONSTRAINT `suno_voice_verification_status` CHECK (status IN ('pending', 'approved', 'rejected', 'error')));
-- create index "sunovoiceverification_updated_at" to table: "suno_voice_verifications"
CREATE INDEX `sunovoiceverification_updated_at` ON `suno_voice_verifications` (`updated_at`);
-- create index "sunovoiceverification_api_key_id_created_at" to table: "suno_voice_verifications"
CREATE INDEX `sunovoiceverification_api_key_id_created_at` ON `suno_voice_verifications` (`api_key_id`, `created_at`);
-- create index "sunovoiceverification_voice_recording_id" to table: "suno_voice_verifications"
CREATE INDEX `sunovoiceverification_voice_recording_id` ON `suno_voice_verifications` (`voice_recording_id`);
-- create index "sunovoiceverification_account_id" to table: "suno_voice_verifications"
CREATE INDEX `sunovoiceverification_account_id` ON `suno_voice_verifications` (`account_id`);
-- create "system_settings" table
CREATE TABLE `system_settings` (`key` text NOT NULL, `value` json NOT NULL, `updated_at` datetime NOT NULL, PRIMARY KEY (`key`));
-- create "totp_recovery_codes" table
CREATE TABLE `totp_recovery_codes` (`id` uuid NOT NULL, `code_hash` text NOT NULL, `used_at` datetime NULL, `created_at` datetime NOT NULL, `user_id` uuid NOT NULL, PRIMARY KEY (`id`), CONSTRAINT `totp_recovery_codes_users_recovery_codes` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE);
-- create index "totp_recovery_codes_code_hash_key" to table: "totp_recovery_codes"
CREATE UNIQUE INDEX `totp_recovery_codes_code_hash_key` ON `totp_recovery_codes` (`code_hash`);
-- create index "totprecoverycode_user_id" to table: "totp_recovery_codes"
CREATE INDEX `totprecoverycode_user_id` ON `totp_recovery_codes` (`user_id`);
-- create "users" table
CREATE TABLE `users` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `email` text NOT NULL, `password_hash` text NOT NULL, `display_name` text NOT NULL DEFAULT (''), `status` text NOT NULL DEFAULT ('active'), `email_verified_at` datetime NULL, `totp_secret_encrypted` text NULL, `totp_enabled_at` datetime NULL, `last_login_at` datetime NULL, PRIMARY KEY (`id`), CONSTRAINT `user_email_lowercase` CHECK (email = lower(email)), CONSTRAINT `user_status` CHECK (status IN ('active', 'disabled')));
-- create index "users_email_key" to table: "users"
CREATE UNIQUE INDEX `users_email_key` ON `users` (`email`);
-- create index "user_updated_at" to table: "users"
CREATE INDEX `user_updated_at` ON `users` (`updated_at`);
-- create "user_identities" table
CREATE TABLE `user_identities` (`id` uuid NOT NULL, `issuer` text NOT NULL, `subject` text NOT NULL, `email` text NOT NULL DEFAULT (''), `created_at` datetime NOT NULL, `user_id` uuid NOT NULL, PRIMARY KEY (`id`), CONSTRAINT `user_identities_users_identities` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE);
-- create index "useridentity_issuer_subject" to table: "user_identities"
CREATE UNIQUE INDEX `useridentity_issuer_subject` ON `user_identities` (`issuer`, `subject`);
-- create index "useridentity_user_id" to table: "user_identities"
CREATE INDEX `useridentity_user_id` ON `user_identities` (`user_id`);
-- create "user_roles" table
CREATE TABLE `user_roles` (`user_id` uuid NOT NULL, `role_id` uuid NOT NULL, PRIMARY KEY (`user_id`, `role_id`), CONSTRAINT `user_roles_user_id` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`) ON DELETE CASCADE, CONSTRAINT `user_roles_role_id` FOREIGN KEY (`role_id`) REFERENCES `roles` (`id`) ON DELETE CASCADE);

-- +goose Down
-- reverse: create "user_roles" table
DROP TABLE `user_roles`;
-- reverse: create index "useridentity_user_id" to table: "user_identities"
DROP INDEX `useridentity_user_id`;
-- reverse: create index "useridentity_issuer_subject" to table: "user_identities"
DROP INDEX `useridentity_issuer_subject`;
-- reverse: create "user_identities" table
DROP TABLE `user_identities`;
-- reverse: create index "user_updated_at" to table: "users"
DROP INDEX `user_updated_at`;
-- reverse: create index "users_email_key" to table: "users"
DROP INDEX `users_email_key`;
-- reverse: create "users" table
DROP TABLE `users`;
-- reverse: create index "totprecoverycode_user_id" to table: "totp_recovery_codes"
DROP INDEX `totprecoverycode_user_id`;
-- reverse: create index "totp_recovery_codes_code_hash_key" to table: "totp_recovery_codes"
DROP INDEX `totp_recovery_codes_code_hash_key`;
-- reverse: create "totp_recovery_codes" table
DROP TABLE `totp_recovery_codes`;
-- reverse: create "system_settings" table
DROP TABLE `system_settings`;
-- reverse: create index "sunovoiceverification_account_id" to table: "suno_voice_verifications"
DROP INDEX `sunovoiceverification_account_id`;
-- reverse: create index "sunovoiceverification_voice_recording_id" to table: "suno_voice_verifications"
DROP INDEX `sunovoiceverification_voice_recording_id`;
-- reverse: create index "sunovoiceverification_api_key_id_created_at" to table: "suno_voice_verifications"
DROP INDEX `sunovoiceverification_api_key_id_created_at`;
-- reverse: create index "sunovoiceverification_updated_at" to table: "suno_voice_verifications"
DROP INDEX `sunovoiceverification_updated_at`;
-- reverse: create "suno_voice_verifications" table
DROP TABLE `suno_voice_verifications`;
-- reverse: create index "sunovoicerecording_voice_id" to table: "suno_voice_recordings"
DROP INDEX `sunovoicerecording_voice_id`;
-- reverse: create index "sunovoicerecording_account_id" to table: "suno_voice_recordings"
DROP INDEX `sunovoicerecording_account_id`;
-- reverse: create index "sunovoicerecording_api_key_id_kind_created_at" to table: "suno_voice_recordings"
DROP INDEX `sunovoicerecording_api_key_id_kind_created_at`;
-- reverse: create index "sunovoicerecording_updated_at" to table: "suno_voice_recordings"
DROP INDEX `sunovoicerecording_updated_at`;
-- reverse: create "suno_voice_recordings" table
DROP TABLE `suno_voice_recordings`;
-- reverse: create index "sunovoicephrase_api_key_id_created_at" to table: "suno_voice_phrases"
DROP INDEX `sunovoicephrase_api_key_id_created_at`;
-- reverse: create index "sunovoicephrase_updated_at" to table: "suno_voice_phrases"
DROP INDEX `sunovoicephrase_updated_at`;
-- reverse: create "suno_voice_phrases" table
DROP TABLE `suno_voice_phrases`;
-- reverse: create index "sunovoiceinstance_account_id_status" to table: "suno_voice_instances"
DROP INDEX `sunovoiceinstance_account_id_status`;
-- reverse: create index "sunovoiceinstance_voice_id_account_id" to table: "suno_voice_instances"
DROP INDEX `sunovoiceinstance_voice_id_account_id`;
-- reverse: create index "sunovoiceinstance_voice_id_status" to table: "suno_voice_instances"
DROP INDEX `sunovoiceinstance_voice_id_status`;
-- reverse: create index "sunovoiceinstance_account_id_native_persona_id" to table: "suno_voice_instances"
DROP INDEX `sunovoiceinstance_account_id_native_persona_id`;
-- reverse: create index "sunovoiceinstance_updated_at" to table: "suno_voice_instances"
DROP INDEX `sunovoiceinstance_updated_at`;
-- reverse: create "suno_voice_instances" table
DROP TABLE `suno_voice_instances`;
-- reverse: create index "sunovoice_last_used_at" to table: "suno_voices"
DROP INDEX `sunovoice_last_used_at`;
-- reverse: create index "sunovoice_state" to table: "suno_voices"
DROP INDEX `sunovoice_state`;
-- reverse: create index "sunovoice_api_key_id_created_at" to table: "suno_voices"
DROP INDEX `sunovoice_api_key_id_created_at`;
-- reverse: create index "sunovoice_updated_at" to table: "suno_voices"
DROP INDEX `sunovoice_updated_at`;
-- reverse: create "suno_voices" table
DROP TABLE `suno_voices`;
-- reverse: create index "sunousagelog_status_created_at" to table: "suno_usage_logs"
DROP INDEX `sunousagelog_status_created_at`;
-- reverse: create index "sunousagelog_account_id_created_at" to table: "suno_usage_logs"
DROP INDEX `sunousagelog_account_id_created_at`;
-- reverse: create index "sunousagelog_api_key_id_created_at" to table: "suno_usage_logs"
DROP INDEX `sunousagelog_api_key_id_created_at`;
-- reverse: create index "sunousagelog_created_at" to table: "suno_usage_logs"
DROP INDEX `sunousagelog_created_at`;
-- reverse: create index "sunousagelog_updated_at" to table: "suno_usage_logs"
DROP INDEX `sunousagelog_updated_at`;
-- reverse: create index "suno_usage_logs_request_id_key" to table: "suno_usage_logs"
DROP INDEX `suno_usage_logs_request_id_key`;
-- reverse: create "suno_usage_logs" table
DROP TABLE `suno_usage_logs`;
-- reverse: create index "sunotask_status_submit_deadline_at" to table: "suno_tasks"
DROP INDEX `sunotask_status_submit_deadline_at`;
-- reverse: create index "sunotask_status_updated_at" to table: "suno_tasks"
DROP INDEX `sunotask_status_updated_at`;
-- reverse: create index "sunotask_api_key_id_created_at" to table: "suno_tasks"
DROP INDEX `sunotask_api_key_id_created_at`;
-- reverse: create index "sunotask_updated_at" to table: "suno_tasks"
DROP INDEX `sunotask_updated_at`;
-- reverse: create index "suno_tasks_request_id_key" to table: "suno_tasks"
DROP INDEX `suno_tasks_request_id_key`;
-- reverse: create "suno_tasks" table
DROP TABLE `suno_tasks`;
-- reverse: create index "sunoresource_account_id" to table: "suno_resources"
DROP INDEX `sunoresource_account_id`;
-- reverse: create index "sunoresource_api_key_id_resource_type" to table: "suno_resources"
DROP INDEX `sunoresource_api_key_id_resource_type`;
-- reverse: create index "sunoresource_resource_type_resource_id" to table: "suno_resources"
DROP INDEX `sunoresource_resource_type_resource_id`;
-- reverse: create index "sunoresource_updated_at" to table: "suno_resources"
DROP INDEX `sunoresource_updated_at`;
-- reverse: create "suno_resources" table
DROP TABLE `suno_resources`;
-- reverse: create index "sunoproxy_upstream_proxy_id" to table: "suno_proxies"
DROP INDEX `sunoproxy_upstream_proxy_id`;
-- reverse: create index "sunoproxy_created_at" to table: "suno_proxies"
DROP INDEX `sunoproxy_created_at`;
-- reverse: create index "sunoproxy_expires_at" to table: "suno_proxies"
DROP INDEX `sunoproxy_expires_at`;
-- reverse: create index "sunoproxy_status" to table: "suno_proxies"
DROP INDEX `sunoproxy_status`;
-- reverse: create index "sunoproxy_updated_at" to table: "suno_proxies"
DROP INDEX `sunoproxy_updated_at`;
-- reverse: create "suno_proxies" table
DROP TABLE `suno_proxies`;
-- reverse: create index "sunogroup_created_at" to table: "suno_groups"
DROP INDEX `sunogroup_created_at`;
-- reverse: create index "sunogroup_updated_at" to table: "suno_groups"
DROP INDEX `sunogroup_updated_at`;
-- reverse: create index "suno_groups_name_key" to table: "suno_groups"
DROP INDEX `suno_groups_name_key`;
-- reverse: create "suno_groups" table
DROP TABLE `suno_groups`;
-- reverse: create index "sunofile_status_updated_at" to table: "suno_files"
DROP INDEX `sunofile_status_updated_at`;
-- reverse: create index "sunofile_status_upload_expires_at" to table: "suno_files"
DROP INDEX `sunofile_status_upload_expires_at`;
-- reverse: create index "sunofile_status_last_used_at" to table: "suno_files"
DROP INDEX `sunofile_status_last_used_at`;
-- reverse: create index "sunofile_updated_at" to table: "suno_files"
DROP INDEX `sunofile_updated_at`;
-- reverse: create "suno_files" table
DROP TABLE `suno_files`;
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
-- reverse: create "suno_clips" table
DROP TABLE `suno_clips`;
-- reverse: create index "sunoaccount_proxy_id" to table: "suno_accounts"
DROP INDEX `sunoaccount_proxy_id`;
-- reverse: create index "sunoaccount_group_id" to table: "suno_accounts"
DROP INDEX `sunoaccount_group_id`;
-- reverse: create index "sunoaccount_status" to table: "suno_accounts"
DROP INDEX `sunoaccount_status`;
-- reverse: create index "sunoaccount_position_created_at" to table: "suno_accounts"
DROP INDEX `sunoaccount_position_created_at`;
-- reverse: create index "sunoaccount_updated_at" to table: "suno_accounts"
DROP INDEX `sunoaccount_updated_at`;
-- reverse: create "suno_accounts" table
DROP TABLE `suno_accounts`;
-- reverse: create index "sunoapikey_created_at" to table: "suno_api_keys"
DROP INDEX `sunoapikey_created_at`;
-- reverse: create index "sunoapikey_disabled" to table: "suno_api_keys"
DROP INDEX `sunoapikey_disabled`;
-- reverse: create index "sunoapikey_group_id" to table: "suno_api_keys"
DROP INDEX `sunoapikey_group_id`;
-- reverse: create index "sunoapikey_updated_at" to table: "suno_api_keys"
DROP INDEX `sunoapikey_updated_at`;
-- reverse: create index "suno_api_keys_key_hash_key" to table: "suno_api_keys"
DROP INDEX `suno_api_keys_key_hash_key`;
-- reverse: create "suno_api_keys" table
DROP TABLE `suno_api_keys`;
-- reverse: create index "role_updated_at" to table: "roles"
DROP INDEX `role_updated_at`;
-- reverse: create index "roles_code_key" to table: "roles"
DROP INDEX `roles_code_key`;
-- reverse: create "roles" table
DROP TABLE `roles`;
-- reverse: create index "adminapikey_created_at" to table: "admin_api_keys"
DROP INDEX `adminapikey_created_at`;
-- reverse: create index "adminapikey_user_id" to table: "admin_api_keys"
DROP INDEX `adminapikey_user_id`;
-- reverse: create index "adminapikey_updated_at" to table: "admin_api_keys"
DROP INDEX `adminapikey_updated_at`;
-- reverse: create index "admin_api_keys_key_hash_key" to table: "admin_api_keys"
DROP INDEX `admin_api_keys_key_hash_key`;
-- reverse: create "admin_api_keys" table
DROP TABLE `admin_api_keys`;

-- +goose Up
-- disable the enforcement of foreign-keys constraints
PRAGMA foreign_keys = off;
-- create "new_suno_groups" table
CREATE TABLE `new_suno_groups` (`id` uuid NOT NULL, `created_at` datetime NOT NULL, `updated_at` datetime NOT NULL, `name` text NOT NULL, `description` text NOT NULL DEFAULT (''), `dispatch` text NOT NULL DEFAULT ('inherit'), `priority_order` text NOT NULL DEFAULT ('inherit'), PRIMARY KEY (`id`), CONSTRAINT `suno_group_dispatch` CHECK (dispatch IN ('inherit', 'priority', 'balanced')), CONSTRAINT `suno_group_priority_order` CHECK (priority_order IN ('inherit', 'high', 'low')));
-- copy rows from old table "suno_groups" to new temporary table "new_suno_groups"
INSERT INTO `new_suno_groups` (`id`, `created_at`, `updated_at`, `name`, `description`, `dispatch`, `priority_order`) SELECT `id`, `created_at`, `updated_at`, `name`, `description`, `dispatch`, `priority_order` FROM `suno_groups`;
-- drop "suno_groups" table after copying rows
DROP TABLE `suno_groups`;
-- rename temporary table "new_suno_groups" to "suno_groups"
ALTER TABLE `new_suno_groups` RENAME TO `suno_groups`;
-- create index "suno_groups_name_key" to table: "suno_groups"
CREATE UNIQUE INDEX `suno_groups_name_key` ON `suno_groups` (`name`);
-- create index "sunogroup_updated_at" to table: "suno_groups"
CREATE INDEX `sunogroup_updated_at` ON `suno_groups` (`updated_at`);
-- create index "sunogroup_created_at" to table: "suno_groups"
CREATE INDEX `sunogroup_created_at` ON `suno_groups` (`created_at`);
-- enable back the enforcement of foreign-keys constraints
PRAGMA foreign_keys = on;

-- +goose Down
-- reverse: drop columns "models" and "allowed_tiers" from table: "suno_groups"
ALTER TABLE `suno_groups` ADD COLUMN `models` json NULL;
ALTER TABLE `suno_groups` ADD COLUMN `allowed_tiers` json NULL;

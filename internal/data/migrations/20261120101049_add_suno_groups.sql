-- +goose Up
-- create "suno_groups" table
CREATE TABLE "suno_groups" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "description" character varying NOT NULL DEFAULT '', "dispatch" character varying NOT NULL DEFAULT 'inherit', "priority_order" character varying NOT NULL DEFAULT 'inherit', "models" jsonb NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_group_dispatch" CHECK ((dispatch)::text = ANY ((ARRAY['inherit'::character varying, 'priority'::character varying, 'balanced'::character varying])::text[])), CONSTRAINT "suno_group_priority_order" CHECK ((priority_order)::text = ANY ((ARRAY['inherit'::character varying, 'high'::character varying, 'low'::character varying])::text[])));
-- create index "suno_groups_name_key" to table: "suno_groups"
CREATE UNIQUE INDEX "suno_groups_name_key" ON "suno_groups" ("name");
-- create index "sunogroup_created_at" to table: "suno_groups"
CREATE INDEX "sunogroup_created_at" ON "suno_groups" ("created_at");
-- create index "sunogroup_updated_at" to table: "suno_groups"
CREATE INDEX "sunogroup_updated_at" ON "suno_groups" ("updated_at");

-- +goose Down
-- reverse: create index "sunogroup_updated_at" to table: "suno_groups"
DROP INDEX "sunogroup_updated_at";
-- reverse: create index "sunogroup_created_at" to table: "suno_groups"
DROP INDEX "sunogroup_created_at";
-- reverse: create index "suno_groups_name_key" to table: "suno_groups"
DROP INDEX "suno_groups_name_key";
-- reverse: create "suno_groups" table
DROP TABLE "suno_groups";

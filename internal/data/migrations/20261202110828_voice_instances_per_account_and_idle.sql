-- +goose Up
-- modify "suno_tasks" table
ALTER TABLE "suno_tasks" ADD COLUMN "submit_deadline_at" timestamptz NULL;
-- create index "sunotask_status_submit_deadline_at" to table: "suno_tasks"
CREATE INDEX "sunotask_status_submit_deadline_at" ON "suno_tasks" ("status", "submit_deadline_at");
-- drop index "sunovoiceinstance_voice_id" from table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_voice_id";
-- create index "sunovoiceinstance_account_id_status" to table: "suno_voice_instances"
CREATE INDEX "sunovoiceinstance_account_id_status" ON "suno_voice_instances" ("account_id", "status");
-- create index "sunovoiceinstance_voice_id_account_id" to table: "suno_voice_instances"
CREATE UNIQUE INDEX "sunovoiceinstance_voice_id_account_id" ON "suno_voice_instances" ("voice_id", "account_id") WHERE ((status)::text = 'ready'::text);
-- modify "suno_voices" table
ALTER TABLE "suno_voices" ADD COLUMN "last_used_at" timestamptz NULL;
-- create index "sunovoice_last_used_at" to table: "suno_voices"
CREATE INDEX "sunovoice_last_used_at" ON "suno_voices" ("last_used_at");

-- +goose Down
-- reverse: create index "sunovoice_last_used_at" to table: "suno_voices"
DROP INDEX "sunovoice_last_used_at";
-- reverse: modify "suno_voices" table
ALTER TABLE "suno_voices" DROP COLUMN "last_used_at";
-- reverse: create index "sunovoiceinstance_voice_id_account_id" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_voice_id_account_id";
-- reverse: create index "sunovoiceinstance_account_id_status" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_account_id_status";
-- reverse: drop index "sunovoiceinstance_voice_id" from table: "suno_voice_instances"
CREATE UNIQUE INDEX "sunovoiceinstance_voice_id" ON "suno_voice_instances" ("voice_id") WHERE ((status)::text = 'ready'::text);
-- reverse: create index "sunotask_status_submit_deadline_at" to table: "suno_tasks"
DROP INDEX "sunotask_status_submit_deadline_at";
-- reverse: modify "suno_tasks" table
ALTER TABLE "suno_tasks" DROP COLUMN "submit_deadline_at";

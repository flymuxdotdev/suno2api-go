-- +goose Up
-- create "suno_voices" table
CREATE TABLE "suno_voices" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "api_key_id" uuid NOT NULL, "source_recording_id" character varying NOT NULL DEFAULT '', "name" character varying NOT NULL DEFAULT '', "description" text NOT NULL DEFAULT '', "language" character varying NOT NULL DEFAULT 'zh', "state" character varying NOT NULL DEFAULT 'ready', "error_message" text NOT NULL DEFAULT '', "bind_lease_until" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_voice_state" CHECK ((state)::text = ANY ((ARRAY['ready'::character varying, 'error'::character varying])::text[])));
-- create index "sunovoice_api_key_id_created_at" to table: "suno_voices"
CREATE INDEX "sunovoice_api_key_id_created_at" ON "suno_voices" ("api_key_id", "created_at");
-- create index "sunovoice_state" to table: "suno_voices"
CREATE INDEX "sunovoice_state" ON "suno_voices" ("state");
-- create index "sunovoice_updated_at" to table: "suno_voices"
CREATE INDEX "sunovoice_updated_at" ON "suno_voices" ("updated_at");
-- create "suno_voice_instances" table
CREATE TABLE "suno_voice_instances" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "voice_id" uuid NOT NULL, "account_id" uuid NOT NULL, "native_persona_id" character varying NOT NULL DEFAULT '', "source_recording_id" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'ready', "unavailable_reason" character varying NOT NULL DEFAULT '', "generation" bigint NOT NULL DEFAULT 1, "last_checked_at" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_voice_instance_status" CHECK ((status)::text = ANY ((ARRAY['ready'::character varying, 'unavailable'::character varying])::text[])));
-- create index "sunovoiceinstance_account_id_native_persona_id" to table: "suno_voice_instances"
CREATE UNIQUE INDEX "sunovoiceinstance_account_id_native_persona_id" ON "suno_voice_instances" ("account_id", "native_persona_id");
-- create index "sunovoiceinstance_updated_at" to table: "suno_voice_instances"
CREATE INDEX "sunovoiceinstance_updated_at" ON "suno_voice_instances" ("updated_at");
-- create index "sunovoiceinstance_voice_id" to table: "suno_voice_instances"
CREATE UNIQUE INDEX "sunovoiceinstance_voice_id" ON "suno_voice_instances" ("voice_id") WHERE ((status)::text = 'ready'::text);
-- create index "sunovoiceinstance_voice_id_status" to table: "suno_voice_instances"
CREATE INDEX "sunovoiceinstance_voice_id_status" ON "suno_voice_instances" ("voice_id", "status");
-- create "suno_voice_phrases" table
CREATE TABLE "suno_voice_phrases" ("id" character varying NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, "language" character varying NOT NULL DEFAULT 'zh', "phrase_text" character varying NOT NULL DEFAULT '', PRIMARY KEY ("id"));
-- create index "sunovoicephrase_api_key_id_created_at" to table: "suno_voice_phrases"
CREATE INDEX "sunovoicephrase_api_key_id_created_at" ON "suno_voice_phrases" ("api_key_id", "created_at");
-- create index "sunovoicephrase_updated_at" to table: "suno_voice_phrases"
CREATE INDEX "sunovoicephrase_updated_at" ON "suno_voice_phrases" ("updated_at");
-- create "suno_voice_recordings" table
CREATE TABLE "suno_voice_recordings" ("id" character varying NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, "kind" character varying NOT NULL DEFAULT 'source', "processed_clip_id" character varying NOT NULL DEFAULT '', "sample_object_key" character varying NOT NULL DEFAULT '', "vocal_start_s" double precision NOT NULL DEFAULT 0, "vocal_end_s" double precision NOT NULL DEFAULT 0, "voice_id" uuid NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_voice_recording_kind" CHECK ((kind)::text = ANY ((ARRAY['source'::character varying, 'verification'::character varying])::text[])));
-- create index "sunovoicerecording_account_id" to table: "suno_voice_recordings"
CREATE INDEX "sunovoicerecording_account_id" ON "suno_voice_recordings" ("account_id");
-- create index "sunovoicerecording_api_key_id_kind_created_at" to table: "suno_voice_recordings"
CREATE INDEX "sunovoicerecording_api_key_id_kind_created_at" ON "suno_voice_recordings" ("api_key_id", "kind", "created_at");
-- create index "sunovoicerecording_updated_at" to table: "suno_voice_recordings"
CREATE INDEX "sunovoicerecording_updated_at" ON "suno_voice_recordings" ("updated_at");
-- create index "sunovoicerecording_voice_id" to table: "suno_voice_recordings"
CREATE INDEX "sunovoicerecording_voice_id" ON "suno_voice_recordings" ("voice_id");
-- create "suno_voice_verifications" table
CREATE TABLE "suno_voice_verifications" ("id" character varying NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "account_id" uuid NOT NULL, "api_key_id" uuid NOT NULL, "voice_recording_id" character varying NOT NULL DEFAULT '', "verification_recording_id" character varying NOT NULL DEFAULT '', "phrase_id" character varying NOT NULL DEFAULT '', "phrase_text" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'pending', "rejection_reason" character varying NOT NULL DEFAULT '', "voice_id" uuid NULL, PRIMARY KEY ("id"), CONSTRAINT "suno_voice_verification_status" CHECK ((status)::text = ANY ((ARRAY['pending'::character varying, 'approved'::character varying, 'rejected'::character varying, 'error'::character varying])::text[])));
-- create index "sunovoiceverification_account_id" to table: "suno_voice_verifications"
CREATE INDEX "sunovoiceverification_account_id" ON "suno_voice_verifications" ("account_id");
-- create index "sunovoiceverification_api_key_id_created_at" to table: "suno_voice_verifications"
CREATE INDEX "sunovoiceverification_api_key_id_created_at" ON "suno_voice_verifications" ("api_key_id", "created_at");
-- create index "sunovoiceverification_updated_at" to table: "suno_voice_verifications"
CREATE INDEX "sunovoiceverification_updated_at" ON "suno_voice_verifications" ("updated_at");
-- create index "sunovoiceverification_voice_recording_id" to table: "suno_voice_verifications"
CREATE INDEX "sunovoiceverification_voice_recording_id" ON "suno_voice_verifications" ("voice_recording_id");

-- +goose Down
-- reverse: create index "sunovoiceverification_voice_recording_id" to table: "suno_voice_verifications"
DROP INDEX "sunovoiceverification_voice_recording_id";
-- reverse: create index "sunovoiceverification_updated_at" to table: "suno_voice_verifications"
DROP INDEX "sunovoiceverification_updated_at";
-- reverse: create index "sunovoiceverification_api_key_id_created_at" to table: "suno_voice_verifications"
DROP INDEX "sunovoiceverification_api_key_id_created_at";
-- reverse: create index "sunovoiceverification_account_id" to table: "suno_voice_verifications"
DROP INDEX "sunovoiceverification_account_id";
-- reverse: create "suno_voice_verifications" table
DROP TABLE "suno_voice_verifications";
-- reverse: create index "sunovoicerecording_voice_id" to table: "suno_voice_recordings"
DROP INDEX "sunovoicerecording_voice_id";
-- reverse: create index "sunovoicerecording_updated_at" to table: "suno_voice_recordings"
DROP INDEX "sunovoicerecording_updated_at";
-- reverse: create index "sunovoicerecording_api_key_id_kind_created_at" to table: "suno_voice_recordings"
DROP INDEX "sunovoicerecording_api_key_id_kind_created_at";
-- reverse: create index "sunovoicerecording_account_id" to table: "suno_voice_recordings"
DROP INDEX "sunovoicerecording_account_id";
-- reverse: create "suno_voice_recordings" table
DROP TABLE "suno_voice_recordings";
-- reverse: create index "sunovoicephrase_updated_at" to table: "suno_voice_phrases"
DROP INDEX "sunovoicephrase_updated_at";
-- reverse: create index "sunovoicephrase_api_key_id_created_at" to table: "suno_voice_phrases"
DROP INDEX "sunovoicephrase_api_key_id_created_at";
-- reverse: create "suno_voice_phrases" table
DROP TABLE "suno_voice_phrases";
-- reverse: create index "sunovoiceinstance_voice_id_status" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_voice_id_status";
-- reverse: create index "sunovoiceinstance_voice_id" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_voice_id";
-- reverse: create index "sunovoiceinstance_updated_at" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_updated_at";
-- reverse: create index "sunovoiceinstance_account_id_native_persona_id" to table: "suno_voice_instances"
DROP INDEX "sunovoiceinstance_account_id_native_persona_id";
-- reverse: create "suno_voice_instances" table
DROP TABLE "suno_voice_instances";
-- reverse: create index "sunovoice_updated_at" to table: "suno_voices"
DROP INDEX "sunovoice_updated_at";
-- reverse: create index "sunovoice_state" to table: "suno_voices"
DROP INDEX "sunovoice_state";
-- reverse: create index "sunovoice_api_key_id_created_at" to table: "suno_voices"
DROP INDEX "sunovoice_api_key_id_created_at";
-- reverse: create "suno_voices" table
DROP TABLE "suno_voices";

-- +goose Up
-- modify "suno_api_keys" table
ALTER TABLE "suno_api_keys" DROP CONSTRAINT "suno_api_key_billing_mode", DROP CONSTRAINT "suno_api_key_call_limit", DROP CONSTRAINT "suno_api_key_credit_limit", DROP COLUMN "billing_mode", DROP COLUMN "credit_limit", DROP COLUMN "call_limit", DROP COLUMN "credits";

-- +goose Down
-- reverse: modify "suno_api_keys" table
ALTER TABLE "suno_api_keys" ADD COLUMN "credits" bigint NOT NULL DEFAULT 0, ADD COLUMN "call_limit" bigint NULL, ADD COLUMN "credit_limit" bigint NULL, ADD COLUMN "billing_mode" character varying NOT NULL DEFAULT 'credits', ADD CONSTRAINT "suno_api_key_credit_limit" CHECK ((credit_limit IS NULL) OR (credit_limit >= 0)), ADD CONSTRAINT "suno_api_key_call_limit" CHECK ((call_limit IS NULL) OR (call_limit >= 0)), ADD CONSTRAINT "suno_api_key_billing_mode" CHECK ((billing_mode)::text = ANY (ARRAY[('credits'::character varying)::text, ('calls'::character varying)::text]));

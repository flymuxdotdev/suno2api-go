-- +goose Up
-- create "admin_api_keys" table
CREATE TABLE "admin_api_keys" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "name" character varying NOT NULL, "key_hash" character varying NOT NULL, "masked_key" character varying NOT NULL, "expires_at" timestamptz NULL, "last_used_at" timestamptz NULL, "user_id" uuid NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "admin_api_keys_users_admin_api_keys" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "admin_api_keys_key_hash_key" to table: "admin_api_keys"
CREATE UNIQUE INDEX "admin_api_keys_key_hash_key" ON "admin_api_keys" ("key_hash");
-- create index "adminapikey_created_at" to table: "admin_api_keys"
CREATE INDEX "adminapikey_created_at" ON "admin_api_keys" ("created_at");
-- create index "adminapikey_updated_at" to table: "admin_api_keys"
CREATE INDEX "adminapikey_updated_at" ON "admin_api_keys" ("updated_at");
-- create index "adminapikey_user_id" to table: "admin_api_keys"
CREATE INDEX "adminapikey_user_id" ON "admin_api_keys" ("user_id");

-- +goose Down
-- reverse: create index "adminapikey_user_id" to table: "admin_api_keys"
DROP INDEX "adminapikey_user_id";
-- reverse: create index "adminapikey_updated_at" to table: "admin_api_keys"
DROP INDEX "adminapikey_updated_at";
-- reverse: create index "adminapikey_created_at" to table: "admin_api_keys"
DROP INDEX "adminapikey_created_at";
-- reverse: create index "admin_api_keys_key_hash_key" to table: "admin_api_keys"
DROP INDEX "admin_api_keys_key_hash_key";
-- reverse: create "admin_api_keys" table
DROP TABLE "admin_api_keys";

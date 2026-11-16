-- +goose Up
-- create "system_settings" table
CREATE TABLE "system_settings" ("key" character varying NOT NULL, "value" jsonb NOT NULL, "updated_at" timestamptz NOT NULL, PRIMARY KEY ("key"));
-- create "users" table
CREATE TABLE "users" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "email" character varying NOT NULL, "password_hash" character varying NOT NULL, "display_name" character varying NOT NULL DEFAULT '', "status" character varying NOT NULL DEFAULT 'active', "email_verified_at" timestamptz NULL, "totp_secret_encrypted" character varying NULL, "totp_enabled_at" timestamptz NULL, "last_login_at" timestamptz NULL, PRIMARY KEY ("id"), CONSTRAINT "user_email_lowercase" CHECK ((email)::text = lower((email)::text)), CONSTRAINT "user_status" CHECK ((status)::text = ANY ((ARRAY['active'::character varying, 'disabled'::character varying])::text[])));
-- create index "user_updated_at" to table: "users"
CREATE INDEX "user_updated_at" ON "users" ("updated_at");
-- create index "users_email_key" to table: "users"
CREATE UNIQUE INDEX "users_email_key" ON "users" ("email");
-- create "totp_recovery_codes" table
CREATE TABLE "totp_recovery_codes" ("id" uuid NOT NULL, "code_hash" character varying NOT NULL, "used_at" timestamptz NULL, "created_at" timestamptz NOT NULL, "user_id" uuid NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "totp_recovery_codes_users_recovery_codes" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "totp_recovery_codes_code_hash_key" to table: "totp_recovery_codes"
CREATE UNIQUE INDEX "totp_recovery_codes_code_hash_key" ON "totp_recovery_codes" ("code_hash");
-- create index "totprecoverycode_user_id" to table: "totp_recovery_codes"
CREATE INDEX "totprecoverycode_user_id" ON "totp_recovery_codes" ("user_id");
-- create "roles" table
CREATE TABLE "roles" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "code" character varying NOT NULL, "name" character varying NOT NULL, "description" character varying NOT NULL DEFAULT '', "is_builtin" boolean NOT NULL DEFAULT false, "is_super" boolean NOT NULL DEFAULT false, "permissions" jsonb NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "role_code_format" CHECK ((code)::text ~ '^[a-z][a-z0-9_]{1,63}$'::text));
-- create index "role_updated_at" to table: "roles"
CREATE INDEX "role_updated_at" ON "roles" ("updated_at");
-- create index "roles_code_key" to table: "roles"
CREATE UNIQUE INDEX "roles_code_key" ON "roles" ("code");
-- create "user_roles" table
CREATE TABLE "user_roles" ("user_id" uuid NOT NULL, "role_id" uuid NOT NULL, PRIMARY KEY ("user_id", "role_id"), CONSTRAINT "user_roles_role_id" FOREIGN KEY ("role_id") REFERENCES "roles" ("id") ON UPDATE NO ACTION ON DELETE CASCADE, CONSTRAINT "user_roles_user_id" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);

-- +goose Down
-- reverse: create "user_roles" table
DROP TABLE "user_roles";
-- reverse: create index "roles_code_key" to table: "roles"
DROP INDEX "roles_code_key";
-- reverse: create index "role_updated_at" to table: "roles"
DROP INDEX "role_updated_at";
-- reverse: create "roles" table
DROP TABLE "roles";
-- reverse: create index "totprecoverycode_user_id" to table: "totp_recovery_codes"
DROP INDEX "totprecoverycode_user_id";
-- reverse: create index "totp_recovery_codes_code_hash_key" to table: "totp_recovery_codes"
DROP INDEX "totp_recovery_codes_code_hash_key";
-- reverse: create "totp_recovery_codes" table
DROP TABLE "totp_recovery_codes";
-- reverse: create index "users_email_key" to table: "users"
DROP INDEX "users_email_key";
-- reverse: create index "user_updated_at" to table: "users"
DROP INDEX "user_updated_at";
-- reverse: create "users" table
DROP TABLE "users";
-- reverse: create "system_settings" table
DROP TABLE "system_settings";

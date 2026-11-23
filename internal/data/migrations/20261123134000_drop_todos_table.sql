-- +goose Up
-- drop "todos" table
DROP TABLE IF EXISTS "todos";

-- +goose Down
-- reverse: drop "todos" table
CREATE TABLE "todos" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "title" character varying NOT NULL DEFAULT '', "content" character varying NOT NULL DEFAULT '', "completed" boolean NOT NULL DEFAULT false, "status" integer NOT NULL DEFAULT 1, PRIMARY KEY ("id"));
CREATE INDEX "todo_status" ON "todos" ("status");
CREATE INDEX "todo_updated_at" ON "todos" ("updated_at");

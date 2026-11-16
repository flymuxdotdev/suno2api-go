-- +goose Up
-- create "todos" table
CREATE TABLE "todos" ("id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "title" character varying NOT NULL DEFAULT '', "content" character varying NOT NULL DEFAULT '', "completed" boolean NOT NULL DEFAULT false, "status" integer NOT NULL DEFAULT 1, PRIMARY KEY ("id"));
-- create index "todo_status" to table: "todos"
CREATE INDEX "todo_status" ON "todos" ("status");
-- create index "todo_updated_at" to table: "todos"
CREATE INDEX "todo_updated_at" ON "todos" ("updated_at");

-- +goose Down
-- reverse: create index "todo_updated_at" to table: "todos"
DROP INDEX "todo_updated_at";
-- reverse: create index "todo_status" to table: "todos"
DROP INDEX "todo_status";
-- reverse: create "todos" table
DROP TABLE "todos";

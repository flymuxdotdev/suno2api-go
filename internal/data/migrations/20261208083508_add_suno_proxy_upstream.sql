-- +goose Up
-- modify "suno_proxies" table
ALTER TABLE "suno_proxies" ADD CONSTRAINT "suno_proxy_no_self_upstream" CHECK ((upstream_proxy_id IS NULL) OR (upstream_proxy_id <> id)), ADD COLUMN "upstream_proxy_id" uuid NULL, ADD CONSTRAINT "suno_proxies_suno_proxies_downstream_proxies" FOREIGN KEY ("upstream_proxy_id") REFERENCES "suno_proxies" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT;
-- create index "sunoproxy_upstream_proxy_id" to table: "suno_proxies"
CREATE INDEX "sunoproxy_upstream_proxy_id" ON "suno_proxies" ("upstream_proxy_id");

-- +goose Down
-- reverse: create index "sunoproxy_upstream_proxy_id" to table: "suno_proxies"
DROP INDEX "sunoproxy_upstream_proxy_id";
-- reverse: modify "suno_proxies" table
ALTER TABLE "suno_proxies" DROP CONSTRAINT "suno_proxies_suno_proxies_downstream_proxies", DROP COLUMN "upstream_proxy_id", DROP CONSTRAINT "suno_proxy_no_self_upstream";

package data

import (
	"context"
	stdsql "database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

// Integration tests talk to the docker compose services (`make dev-up`).
// They run only with SUNO2API_INTEGRATION=1 (`make test-integration`), so a
// plain `go test ./...` needs nothing running.
func requireIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("SUNO2API_INTEGRATION") != "1" {
		t.Skip("set SUNO2API_INTEGRATION=1 and run `make dev-up` to run integration tests")
	}
}

func devMailConfig() biz.MailConfig {
	return biz.MailConfig{
		From:         "Suno2API <no-reply@example.com>",
		SMTPHost:     "127.0.0.1",
		SMTPPort:     21025,
		SMTPSecurity: "none",
		Timeout:      10 * time.Second,
	}
}

func devObjectStorageConfig() biz.ObjectStorageConfig {
	return biz.ObjectStorageConfig{
		Endpoint:     "http://127.0.0.1:29000",
		Region:       "us-east-1",
		AccessKey:    "suno2api",
		SecretKey:    "suno2api-secret",
		Bucket:       "suno2api-test",
		BucketLookup: "path",
		KeyPrefix:    "test",
		CreateBucket: true,
	}
}

// testRedisDB is the compose Redis database integration tests own; it is
// flushed before and after each test, so never point it at real data.
const testRedisDB = 15

// newIntegrationData returns a Data on a fresh, fully migrated Postgres
// database (dropped afterwards) and the compose Redis's test database.
func newIntegrationData(t *testing.T) *Data {
	t.Helper()
	return integrationDataWithRedis(t, &conf.Data_Redis{Addr: "127.0.0.1:26379", Db: testRedisDB})
}
func integrationDataWithRedis(t *testing.T, redisConfig *conf.Data_Redis) *Data {
	t.Helper()
	requireIntegration(t)
	ctx := context.Background()
	admin, err := stdsql.Open("pgx", "postgres://suno2api:suno2api@127.0.0.1:25432/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := "it_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	d, cleanup, err := NewData(&conf.Data{
		Database: &conf.Data_Database{Driver: "postgres", Source: "postgres://suno2api:suno2api@127.0.0.1:25432/" + name + "?sslmode=disable", AutoMigrate: true},
		Redis:    redisConfig,
	})
	if err != nil {
		t.Fatal(err)
	}
	if redisConfig == nil {
		t.Cleanup(cleanup)
		return d
	}
	if err := d.rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.rdb.FlushDB(context.Background())
		cleanup()
	})
	return d
}

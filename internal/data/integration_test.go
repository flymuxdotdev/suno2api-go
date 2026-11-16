package data

import (
	"context"
	stdsql "database/sql"
	"os"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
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

// devConf mirrors configs/config.yaml's local defaults.
func devConf() *conf.Data {
	return &conf.Data{
		Mail: &conf.Data_Mail{
			Backend:      "smtp",
			From:         "Suno2API <no-reply@example.com>",
			SmtpHost:     "127.0.0.1",
			SmtpPort:     21025,
			SmtpSecurity: "none",
			Timeout:      durationpb.New(10e9),
		},
		ObjectStorage: &conf.Data_ObjectStorage{
			Endpoint:     "http://127.0.0.1:29000",
			Region:       "us-east-1",
			AccessKey:    "suno2api",
			SecretKey:    "suno2api-secret",
			Bucket:       "suno2api-test",
			BucketLookup: "path",
			KeyPrefix:    "test",
			CreateBucket: true,
		},
	}
}

// newIntegrationData returns a Data on a fresh, fully migrated Postgres
// database (dropped afterwards) and the compose Redis under a unique key
// prefix (keys removed afterwards).
func newIntegrationData(t *testing.T) *Data {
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

	prefix := "it:" + name
	d, cleanup, err := NewData(&conf.Data{
		Database: &conf.Data_Database{Driver: "postgres", Source: "postgres://suno2api:suno2api@127.0.0.1:25432/" + name + "?sslmode=disable", AutoMigrate: true},
		Redis:    &conf.Data_Redis{Addr: "127.0.0.1:26379", KeyPrefix: prefix},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		keys, _ := d.rdb.Keys(context.Background(), prefix+":*").Result()
		if len(keys) > 0 {
			d.rdb.Del(context.Background(), keys...)
		}
		cleanup()
	})
	return d
}

package data

import (
	"os"
	"testing"

	"github.com/aapeli/suno2api-go/internal/conf"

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

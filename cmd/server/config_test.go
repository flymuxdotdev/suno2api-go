package main

import (
	"testing"
	"time"
)

// A duration is written in seconds, as everywhere in the config. Written
// any other way, the server is told so where it reads the file.
func TestADurationNotInSecondsIsRefused(t *testing.T) {
	t.Setenv("SUNO2API_HTTP_TIMEOUT", "15m")
	if _, _, err := loadConfig("../../configs"); err == nil {
		t.Fatal(`"15m" was taken for a duration; it has to be written "900s"`)
	}
}

// String config fields (secrets, passwords) must never be coerced to
// numbers/booleans or have surrounding quotes stripped when supplied via env.
func TestLoadConfigPreservesStringSecretsAndDefaults(t *testing.T) {
	t.Setenv("SUNO2API_AUTH_SECRET_KEY", "12345678901234567890123456789012")
	t.Setenv("SUNO2API_REDIS_PASSWORD", "true")
	t.Setenv("SUNO2API_REDIS_USERNAME", `"quoted$1user"`)
	t.Setenv("SUNO2API_WORKER_CONCURRENCY", "25")
	t.Setenv("SUNO2API_REDIS_TLS", "true")
	t.Setenv("SUNO2API_AUTH_COOKIE_SECURE", "true")

	bc, closeConfig, err := loadConfig("../../configs")
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}
	defer closeConfig()

	if got := bc.GetAuth().GetSecretKey(); got != "12345678901234567890123456789012" {
		t.Fatalf("auth.secret_key = %q, want exact numeric string", got)
	}
	if got := bc.GetData().GetRedis().GetPassword(); got != "true" {
		t.Fatalf("data.redis.password = %q, want %q", got, "true")
	}
	if got := bc.GetData().GetRedis().GetUsername(); got != `"quoted$1user"` {
		t.Fatalf("data.redis.username = %q, want exact quoted string with $1", got)
	}
	if got := bc.GetServer().GetWorker().GetConcurrency(); got != 25 {
		t.Fatalf("server.worker.concurrency = %d, want 25", got)
	}
	if !bc.GetData().GetRedis().GetTls() {
		t.Fatal("data.redis.tls = false, want true")
	}
	if !bc.GetAuth().GetCookieSecure() {
		t.Fatal("auth.cookie_secure = false, want true")
	}
	if got := bc.GetServer().GetHttp().GetTimeout().AsDuration(); got != 60*time.Second {
		t.Fatalf("server.http.timeout = %v, want 60s", got)
	}
	if got := bc.GetData().GetRedis().GetReadTimeout().AsDuration(); got != 3*time.Second {
		t.Fatalf("data.redis.read_timeout = %v, want 3s", got)
	}
	if got := bc.GetData().GetRedis().GetWriteTimeout().AsDuration(); got != 3*time.Second {
		t.Fatalf("data.redis.write_timeout = %v, want 3s", got)
	}
}

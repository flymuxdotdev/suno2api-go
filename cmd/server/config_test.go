package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
)

// withoutSunoOverrides makes the test see the shipped config as it is,
// whatever SUNO2API_SUNO_* variables the machine running it has set.
func withoutSunoOverrides(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, found := strings.Cut(kv, "="); found && strings.HasPrefix(name, "SUNO2API_SUNO_") {
			// Setenv remembers what to put back when the test is over.
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
}

// tuningFromShippedConfig loads configs/config.yaml the way the server
// does, and reads the tuning out of it.
func tuningFromShippedConfig(t *testing.T) (biz.SunoTuning, error) {
	t.Helper()
	bc, closeConfig, err := loadConfig("../../configs")
	if err != nil {
		return biz.SunoTuning{}, err
	}
	defer closeConfig()
	return biz.SunoTuningFromConfig(bc.Suno)
}

// The shipped config says of every key exactly what the code does by
// default, so that leaving the section out and reading it are the same.
func TestShippedConfigGivesTheDefaultTuning(t *testing.T) {
	withoutSunoOverrides(t)
	got, err := tuningFromShippedConfig(t)
	if err != nil {
		t.Fatalf("the shipped config: %v", err)
	}
	if want := biz.DefaultSunoTuning(); got != want {
		t.Fatalf("the shipped config gives %+v\nwant the defaults %+v", got, want)
	}
}

// Every key can be set from the environment. The placeholder in
// configs/config.yaml has to be spelled exactly as the variable's name for
// that to work, and nothing says so when it is not: the default is used.
func TestEverySunoKeyCanBeSetFromTheEnvironment(t *testing.T) {
	sec := time.Second
	cases := []struct {
		name  string
		value string
		set   func(t *biz.SunoTuning)
	}{
		{"SUNO_FAILOVER_ATTEMPTS", "5", func(t *biz.SunoTuning) { t.FailoverAttempts = 5 }},
		{"SUNO_COOLDOWN_RATE_LIMITED", "121s", func(t *biz.SunoTuning) { t.CooldownRateLimited = 121 * sec }},
		{"SUNO_COOLDOWN_OUT_OF_CREDITS", "901s", func(t *biz.SunoTuning) { t.CooldownOutOfCredits = 901 * sec }},
		{"SUNO_COOLDOWN_UPSTREAM_ERROR", "61s", func(t *biz.SunoTuning) { t.CooldownUpstream = 61 * sec }},
		{"SUNO_COOLDOWN_TOKEN_REFRESH", "119s", func(t *biz.SunoTuning) { t.CooldownTokenRefresh = 119 * sec }},
		{"SUNO_COOLDOWN_PROXY_INVALID", "601s", func(t *biz.SunoTuning) { t.CooldownProxyInvalid = 601 * sec }},
		{"SUNO_TOKEN_REFUSAL_THRESHOLD", "4", func(t *biz.SunoTuning) { t.TokenRefusalThreshold = 4 }},
		{"SUNO_TOKEN_REFUSAL_WINDOW", "86401s", func(t *biz.SunoTuning) { t.TokenRefusalWindow = 86401 * sec }},
		{"SUNO_REFRESH_LOCK_TTL", "46s", func(t *biz.SunoTuning) { t.RefreshLockTTL = 46 * sec }},
		{"SUNO_REFRESH_LOCK_WAIT", "6s", func(t *biz.SunoTuning) { t.RefreshLockWait = 6 * sec }},
		{"SUNO_CLIP_SUBMIT_TIMEOUT", "301s", func(t *biz.SunoTuning) { t.SubmitTimeout = 301 * sec }},
		{"SUNO_CLIP_SUBMIT_RETRY_INTERVAL", "14s", func(t *biz.SunoTuning) { t.SubmitRetryInterval = 14 * sec }},
		{"SUNO_CLIP_POLL_TIMEOUT", "601s", func(t *biz.SunoTuning) { t.PollTimeout = 601 * sec }},
		{"SUNO_CLIP_INGEST_TIMEOUT", "901s", func(t *biz.SunoTuning) { t.IngestTimeout = 901 * sec }},
		{"SUNO_CLIP_SUBMIT_ATTEMPT_TIMEOUT", "181s", func(t *biz.SunoTuning) { t.SubmitAttemptTimeout = 181 * sec }},
		{"SUNO_CLIP_POLL_ATTEMPT_TIMEOUT", "29s", func(t *biz.SunoTuning) { t.PollAttemptTimeout = 29 * sec }},
		{"SUNO_CLIP_INGEST_ATTEMPT_TIMEOUT", "179s", func(t *biz.SunoTuning) { t.IngestAttemptTimeout = 179 * sec }},
		{"SUNO_CLIP_STALE_AFTER", "301s", func(t *biz.SunoTuning) { t.StaleAfter = 301 * sec }},
		{"SUNO_MAINTENANCE_ACCOUNT_POOL_INTERVAL", "301s", func(t *biz.SunoTuning) { t.AccountPoolInterval = 301 * sec }},
		{"SUNO_MAINTENANCE_CLIP_SWEEP_INTERVAL", "61s", func(t *biz.SunoTuning) { t.ClipSweepInterval = 61 * sec }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withoutSunoOverrides(t)
			t.Setenv("SUNO2API_"+tc.name, tc.value)
			got, err := tuningFromShippedConfig(t)
			if err != nil {
				t.Fatalf("with %s=%s: %v", tc.name, tc.value, err)
			}
			want := biz.DefaultSunoTuning()
			tc.set(&want)
			if got != want {
				t.Fatalf("with %s=%s the tuning is %+v\nwant %+v\nIs the placeholder in configs/config.yaml spelled %q?",
					tc.name, tc.value, got, want, tc.name)
			}
		})
	}
}

// A duration is written in seconds, as everywhere in the config. Written
// any other way, the server is told so where it reads the file.
func TestADurationNotInSecondsIsRefused(t *testing.T) {
	withoutSunoOverrides(t)
	t.Setenv("SUNO2API_SUNO_CLIP_POLL_TIMEOUT", "15m")
	if _, err := tuningFromShippedConfig(t); err == nil {
		t.Fatal(`"15m" was taken for a duration; it has to be written "900s"`)
	}
}

// A value that cannot be used stops the server with the key's name.
func TestAValueThatCannotBeUsedNamesItsKey(t *testing.T) {
	withoutSunoOverrides(t)
	t.Setenv("SUNO2API_SUNO_COOLDOWN_RATE_LIMITED", "-5s")
	_, err := tuningFromShippedConfig(t)
	if err == nil || !strings.Contains(err.Error(), "suno.cooldown.rate_limited") {
		t.Fatalf("error = %v; want one that names suno.cooldown.rate_limited", err)
	}
}

// String config fields (secrets, passwords, API keys) must never be coerced to
// numbers/booleans or have surrounding quotes stripped when supplied via env.
func TestLoadConfigPreservesStringSecretsAndDefaults(t *testing.T) {
	t.Setenv("SUNO2API_AUTH_SECRET_KEY", "12345678901234567890123456789012")
	t.Setenv("SUNO2API_REDIS_PASSWORD", "true")
	t.Setenv("SUNO2API_VOICE_API_KEY", `"quoted$1secret"`)
	t.Setenv("SUNO2API_WORKER_CONCURRENCY", "25")
	t.Setenv("SUNO2API_REDIS_TLS", "true")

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
	if got := bc.GetVoice().GetApiKey(); got != `"quoted$1secret"` {
		t.Fatalf("voice.api_key = %q, want exact quoted string with $1", got)
	}
	if got := bc.GetServer().GetWorker().GetConcurrency(); got != 25 {
		t.Fatalf("server.worker.concurrency = %d, want 25", got)
	}
	if !bc.GetData().GetRedis().GetTls() {
		t.Fatal("data.redis.tls = false, want true")
	}
	if bc.GetServer().GetHttp().GetEnableDocs() {
		t.Fatal("server.http.enable_docs defaults to true, want false")
	}
	if got := bc.GetData().GetRedis().GetReadTimeout().AsDuration(); got != 3*time.Second {
		t.Fatalf("data.redis.read_timeout = %v, want 3s", got)
	}
	if got := bc.GetData().GetRedis().GetWriteTimeout().AsDuration(); got != 3*time.Second {
		t.Fatalf("data.redis.write_timeout = %v, want 3s", got)
	}

	// Verify HTTP_ENABLE_DOCS can be turned on via env override.
	t.Setenv("SUNO2API_HTTP_ENABLE_DOCS", "true")
	bc2, closeConfig2, err := loadConfig("../../configs")
	if err != nil {
		t.Fatalf("loadConfig with HTTP_ENABLE_DOCS=true failed: %v", err)
	}
	defer closeConfig2()
	if !bc2.GetServer().GetHttp().GetEnableDocs() {
		t.Fatal("SUNO2API_HTTP_ENABLE_DOCS=true did not enable docs")
	}
}

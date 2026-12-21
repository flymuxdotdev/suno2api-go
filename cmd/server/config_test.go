package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A duration is written in seconds, as everywhere in the config. Written
// any other way, the server is told so where it reads the file.
func TestADurationNotInSecondsIsRefused(t *testing.T) {
	t.Setenv("SUNO2API_HTTP_TIMEOUT", "15m")
	if _, _, _, err := loadBootstrapConfig("../../configs", ""); err == nil {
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

	bc, _, closeConfig, err := loadBootstrapConfig("../../configs", "")
	if err != nil {
		t.Fatalf("loadBootstrapConfig failed: %v", err)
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

func TestDatabaseConfigAndReservedPaths(t *testing.T) {
	// Exercise the zero-config standalone defaults even when the parent shell sets overrides.
	for _, key := range []string{
		"SUNO2API_DATABASE_DRIVER",
		"SUNO2API_DATABASE_SOURCE",
		"SUNO2API_REDIS_MODE",
		"SUNO2API_REDIS_ADDR",
		"SUNO2API_REDIS_ADDRS",
		"SUNO2API_STORAGE_LOCAL_DIR",
		"SUNO2API_AUTH_SECRET_KEY",
		"SUNO2API_AUTH_SECRET_KEY_FILE",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	bc, _, closeConfig, err := loadBootstrapConfig("../../configs", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConfig()
	if bc.GetData().GetDatabase().GetDriver() != "" {
		t.Fatalf("database.driver = %q; want empty (inferred)", bc.GetData().GetDatabase().GetDriver())
	}
	if bc.GetData().GetDatabase().GetSource() != "./data/suno2api.db" {
		t.Fatalf("database.source = %q; want ./data/suno2api.db", bc.GetData().GetDatabase().GetSource())
	}
	if bc.GetData().GetRedis().GetMode() != "standalone" || bc.GetData().GetRedis().GetAddr() != "" {
		t.Fatalf("redis defaults = mode=%q addr=%q; want standalone and empty addr", bc.GetData().GetRedis().GetMode(), bc.GetData().GetRedis().GetAddr())
	}
	if bc.GetData().GetStorage().GetLocalDir() != "./data/media" {
		t.Fatalf("storage.local_dir = %q; want ./data/media", bc.GetData().GetStorage().GetLocalDir())
	}
	if bc.GetAuth().GetSecretKey() != "" || bc.GetAuth().GetSecretKeyFile() != "./data/secret.key" {
		t.Fatalf("auth secret defaults = key=%q file=%q; want empty and ./data/secret.key", bc.GetAuth().GetSecretKey(), bc.GetAuth().GetSecretKeyFile())
	}

	t.Setenv("SUNO2API_STORAGE_LOCAL_DIR", "media path")
	t.Setenv("SUNO2API_AUTH_SECRET_KEY_FILE", "key path")
	bc2, _, closeConfig2, err := loadBootstrapConfig("../../configs", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConfig2()
	if bc2.GetData().GetStorage().GetLocalDir() != "media path" || bc2.GetAuth().GetSecretKeyFile() != "key path" {
		t.Fatal("reserved path overrides not loaded")
	}

	for _, tc := range []struct{ name, driver string }{{"explicit", "sqlite"}, {"inferred", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "configured.db")
			t.Setenv("SUNO2API_DATABASE_DRIVER", tc.driver)
			t.Setenv("SUNO2API_DATABASE_SOURCE", path)
			cfg, _, closeConfig, err := loadBootstrapConfig("../../configs", "")
			if err != nil {
				t.Fatal(err)
			}
			defer closeConfig()
			db := cfg.GetData().GetDatabase()
			if db.GetDriver() != tc.driver || db.GetSource() != path {
				t.Fatal("database environment overrides not loaded")
			}
			if err := migrate(cfg.GetData()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBootstrapConfigDiscoveryEmbeddedAndExplicitErrors(t *testing.T) {
	for _, key := range []string{
		"SUNO2API_DATABASE_DRIVER",
		"SUNO2API_DATABASE_SOURCE",
		"SUNO2API_REDIS_ADDR",
		"SUNO2API_STORAGE_LOCAL_DIR",
		"SUNO2API_AUTH_SECRET_KEY",
		"SUNO2API_AUTH_SECRET_KEY_FILE",
		"SUNO2API_WORKER_ENABLED",
		"SUNO2API_HTTP_TRUSTED_PROXIES",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Explicit -conf that does not exist must fail (never fall back silently).
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	if _, _, _, err := loadBootstrapConfig(missing, ""); err == nil {
		t.Fatal("expected error for missing explicit -conf path")
	}

	// 2. Empty working directory (no ./configs, no ../../configs, no exe configs) uses embedded template.
	base := t.TempDir()
	deep := filepath.Join(base, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	// Place a stray configs/config.yaml 3 levels up: must NOT be discovered by upward walk.
	if err := os.MkdirAll(filepath.Join(base, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "configs", "config.yaml"), []byte("server:\n  http:\n    addr: 127.0.0.1:9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(deep)

	bc, src, closeFn, err := loadBootstrapConfig("", filepath.Join(deep, "server"))
	if err != nil {
		t.Fatalf("embedded fallback failed: %v", err)
	}
	defer closeFn()
	if src != "embedded" {
		t.Fatalf("source = %q; want embedded", src)
	}
	if bc.GetServer().GetHttp().GetAddr() != "0.0.0.0:8000" {
		t.Fatalf("http.addr = %q; want 0.0.0.0:8000 from embedded template", bc.GetServer().GetHttp().GetAddr())
	}
	if bc.GetData().GetDatabase().GetSource() != "./data/suno2api.db" || bc.GetData().GetStorage().GetLocalDir() != "./data/media" || bc.GetAuth().GetSecretKeyFile() != "./data/secret.key" {
		t.Fatalf("unexpected embedded defaults: db=%q media=%q keyfile=%q",
			bc.GetData().GetDatabase().GetSource(),
			bc.GetData().GetStorage().GetLocalDir(),
			bc.GetAuth().GetSecretKeyFile(),
		)
	}

	// 3. Executable-adjacent configs/config.yaml is discovered when cwd has none.
	exeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(exeDir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	exeConf := filepath.Join(exeDir, "configs", "config.yaml")
	overrideYAML := `
server:
  http:
    addr: 127.0.0.1:8123
    trusted_proxies: ["10.0.0.0/8"]
  worker:
    enabled: false
data:
  database:
    driver: postgres
    source: postgres://u:p@db:5432/app
`
	if err := os.WriteFile(exeConf, []byte(overrideYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	bcExe, srcExe, closeExe, err := loadBootstrapConfig("", filepath.Join(exeDir, "server"))
	if err != nil {
		t.Fatalf("exe-adjacent config failed: %v", err)
	}
	defer closeExe()
	if srcExe != exeConf {
		t.Fatalf("source = %q; want %q", srcExe, exeConf)
	}
	if bcExe.GetServer().GetHttp().GetAddr() != "127.0.0.1:8123" {
		t.Fatalf("http.addr = %q; want 127.0.0.1:8123", bcExe.GetServer().GetHttp().GetAddr())
	}
	if bcExe.GetServer().GetWorker().GetEnabled() {
		t.Fatal("worker.enabled = true; want false override preserved")
	}
	if got := bcExe.GetServer().GetHttp().GetTrustedProxies(); len(got) != 1 || got[0] != "10.0.0.0/8" {
		t.Fatalf("trusted_proxies = %v; want [10.0.0.0/8]", got)
	}
	if bcExe.GetData().GetDatabase().GetDriver() != "postgres" || bcExe.GetData().GetDatabase().GetSource() != "postgres://u:p@db:5432/app" {
		t.Fatalf("database override = %+v", bcExe.GetData().GetDatabase())
	}

	// 4. Local ./configs/config.yaml takes priority over executable-adjacent config.
	if err := os.MkdirAll(filepath.Join(deep, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwdConf := filepath.Join("configs", "config.yaml")
	if err := os.WriteFile(cwdConf, []byte("server:\n  http:\n    addr: 127.0.0.1:8234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bcCwd, srcCwd, closeCwd, err := loadBootstrapConfig("", filepath.Join(exeDir, "server"))
	if err != nil {
		t.Fatalf("cwd config failed: %v", err)
	}
	defer closeCwd()
	if srcCwd != cwdConf || bcCwd.GetServer().GetHttp().GetAddr() != "127.0.0.1:8234" {
		t.Fatalf("cwd config = src=%q addr=%q; want %q / 127.0.0.1:8234", srcCwd, bcCwd.GetServer().GetHttp().GetAddr(), cwdConf)
	}
}

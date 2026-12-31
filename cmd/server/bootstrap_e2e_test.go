package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	stdhttp "net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
)

func reserveFreeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestZeroConfigBootstrapLifecycleAcrossRestart(t *testing.T) {
	// Clear all SUNO2API_* env vars to verify pure zero-config embedded defaults.
	for _, key := range []string{
		"SUNO2API_DATABASE_DRIVER",
		"SUNO2API_DATABASE_SOURCE",
		"SUNO2API_REDIS_MODE",
		"SUNO2API_REDIS_ADDR",
		"SUNO2API_REDIS_ADDRS",
		"SUNO2API_STORAGE_LOCAL_DIR",
		"SUNO2API_AUTH_SECRET_KEY",
		"SUNO2API_AUTH_SECRET_KEY_FILE",
		"SUNO2API_AUTH_COOKIE_SECURE",
		"SUNO2API_HTTP_ADDR",
		"SUNO2API_METRICS_ADDR",
		"SUNO2API_WORKER_ENABLED",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	// Run from a completely empty working directory (no configs/ directory).
	workDir := t.TempDir()
	t.Chdir(workDir)

	bc, src, closeConfig, err := loadBootstrapConfig("", filepath.Join(workDir, "server"))
	if err != nil {
		t.Fatalf("loadBootstrapConfig: %v", err)
	}
	defer closeConfig()
	if src != "embedded" {
		t.Fatalf("config source = %q; want embedded", src)
	}

	// 1. create-superuser must work without AUTH_SECRET_KEY and must NOT create secret.key.
	t.Setenv("SUPERUSER_EMAIL", "admin@example.com")
	t.Setenv("SUPERUSER_PASSWORD", "Str0ngPass!123")
	t.Setenv("SUPERUSER_NAME", "Admin")
	if err := createSuperuser(bc.Data, nil); err != nil {
		t.Fatalf("createSuperuser: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "data", "suno2api.db")); err != nil {
		t.Fatalf("expected ./data/suno2api.db created by create-superuser: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(workDir, "data", "secret.key")); !os.IsNotExist(err) {
		t.Fatalf("create-superuser must not create secret.key: err=%v", err)
	}

	// Prepare HTTP client with cookie jar that persists across server restarts.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &stdhttp.Client{Jar: jar, Timeout: 5 * time.Second}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	startServer := func(addr string) (stop func()) {
		t.Helper()
		bcRun, _, closeRun, err := loadBootstrapConfig("", filepath.Join(workDir, "server"))
		if err != nil {
			t.Fatalf("loadBootstrapConfig(run): %v", err)
		}
		bcRun.Server.Http.Addr = addr
		bcRun.Server.Metrics.Addr = ""
		bcRun.Server.Worker.Enabled = false

		app, cleanup, err := buildApp(bcRun.Server, bcRun.Data, bcRun.Auth, bcRun.Update, biz.BuildInfo{
			Version: "test",
			Channel: biz.BuildChannelSource,
		}, logger)
		if err != nil {
			closeRun()
			t.Fatalf("buildApp: %v", err)
		}
		errCh := make(chan error, 1)
		go func() { errCh <- app.Run() }()

		// Wait until /api/health returns 200.
		deadline := time.Now().Add(5 * time.Second)
		for {
			resp, gerr := client.Get("http://" + addr + "/api/health")
			if gerr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == stdhttp.StatusOK {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("server on %s did not become healthy in time", addr)
			}
			time.Sleep(25 * time.Millisecond)
		}
		return func() {
			_ = app.Stop()
			select {
			case <-errCh:
			case <-time.After(5 * time.Second):
				t.Error("server did not stop within 5s")
			}
			cleanup()
			closeRun()
		}
	}

	// 2. First startup: generates ./data/secret.key (0600), signs in, puts media, generates signed /media/* URL.
	addr1 := reserveFreeTCPAddr(t)
	stop1 := startServer(addr1)

	keyInfo, err := os.Lstat(filepath.Join(workDir, "data", "secret.key"))
	if err != nil {
		stop1()
		t.Fatalf("expected ./data/secret.key generated on startup: %v", err)
	}
	if runtime.GOOS != "windows" && keyInfo.Mode().Perm() != 0o600 {
		stop1()
		t.Fatalf("secret.key mode = %v; want 0600", keyInfo.Mode().Perm())
	}

	loginReq, _ := stdhttp.NewRequest(stdhttp.MethodPost, "http://"+addr1+"/api/auth/login", strings.NewReader(`{"email":"admin@example.com","password":"Str0ngPass!123"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	loginResp, err := client.Do(loginReq)
	if err != nil {
		stop1()
		t.Fatalf("login failed: %v", err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != stdhttp.StatusOK {
		stop1()
		t.Fatalf("login status = %d; want 200", loginResp.StatusCode)
	}

	// Put a media object using the exact auto-persisted secret.key and sign its /media/* URL.
	keyBytes, err := os.ReadFile(filepath.Join(workDir, "data", "secret.key"))
	if err != nil {
		stop1()
		t.Fatal(err)
	}
	authWithKey := bc.Auth
	authWithKey.SecretKey = strings.TrimSpace(string(keyBytes))
	mediaKey, err := biz.NewMediaSigningKey(authWithKey)
	if err != nil {
		stop1()
		t.Fatal(err)
	}
	store := data.NewObjectStore(nil, nil, data.LocalStorageOptions{
		LocalDir:   filepath.Join(workDir, "data", "media"),
		SigningKey: mediaKey,
	})
	mediaPayload := []byte("hello zero-config local media")
	if _, err := store.Put(context.Background(), "clips/demo/audio.mp3", bytes.NewReader(mediaPayload), int64(len(mediaPayload)), "audio/mpeg"); err != nil {
		stop1()
		t.Fatalf("store.Put: %v", err)
	}
	signedPath, err := store.PresignGet(context.Background(), "clips/demo/audio.mp3", time.Hour, "demo.mp3")
	if err != nil {
		stop1()
		t.Fatalf("store.PresignGet: %v", err)
	}
	if !strings.HasPrefix(signedPath, "/media/") {
		stop1()
		t.Fatalf("signedPath = %q; want /media/...", signedPath)
	}

	mediaResp1, err := client.Get("http://" + addr1 + signedPath)
	if err != nil {
		stop1()
		t.Fatalf("GET signed media before restart: %v", err)
	}
	gotBody1, _ := io.ReadAll(mediaResp1.Body)
	_ = mediaResp1.Body.Close()
	if mediaResp1.StatusCode != stdhttp.StatusOK || !bytes.Equal(gotBody1, mediaPayload) {
		stop1()
		t.Fatalf("GET media before restart = %d %q; want 200 %q", mediaResp1.StatusCode, string(gotBody1), string(mediaPayload))
	}

	stop1()

	// 3. Restart on the SAME host/port (so the cookie jar sends the original cookie) and verify
	//    both the existing session cookie AND the original signed /media/* URL remain valid!
	stop2 := startServer(addr1)
	defer stop2()

	meResp, err := client.Get("http://" + addr1 + "/api/auth/me")
	if err != nil {
		t.Fatalf("GET /api/auth/me after restart: %v", err)
	}
	var me struct {
		User struct {
			Email string `json:"email"`
		} `json:"user"`
	}
	_ = json.NewDecoder(meResp.Body).Decode(&me)
	_ = meResp.Body.Close()
	if meResp.StatusCode != stdhttp.StatusOK || me.User.Email != "admin@example.com" {
		t.Fatalf("/api/auth/me after restart = %d %+v; want 200 admin@example.com", meResp.StatusCode, me)
	}

	mediaResp2, err := client.Get("http://" + addr1 + signedPath)
	if err != nil {
		t.Fatalf("GET signed media after restart: %v", err)
	}
	gotBody2, _ := io.ReadAll(mediaResp2.Body)
	_ = mediaResp2.Body.Close()
	if mediaResp2.StatusCode != stdhttp.StatusOK || !bytes.Equal(gotBody2, mediaPayload) {
		t.Fatalf("GET media after restart = %d %q; want 200 %q", mediaResp2.StatusCode, string(gotBody2), string(mediaPayload))
	}
}

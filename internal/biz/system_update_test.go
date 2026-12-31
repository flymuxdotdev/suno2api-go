package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

type memSystemUpdateStore struct {
	mu     sync.Mutex
	entry  *SystemUpdateCacheEntry
	locked string
}

func (s *memSystemUpdateStore) GetCachedRelease(_ context.Context) (*SystemUpdateCacheEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entry == nil {
		return nil, nil
	}
	cp := *s.entry
	return &cp, nil
}

func (s *memSystemUpdateStore) SetCachedRelease(_ context.Context, entry *SystemUpdateCacheEntry, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *entry
	s.entry = &cp
	return nil
}

func (s *memSystemUpdateStore) AcquireUpdateLock(_ context.Context, _ time.Duration) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locked != "" {
		return "", false, nil
	}
	s.locked = "tok-1"
	return s.locked, true, nil
}

func (s *memSystemUpdateStore) ReleaseUpdateLock(_ context.Context, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locked == token {
		s.locked = ""
	}
	return nil
}

type fakeReleaseClient struct {
	mu      sync.Mutex
	calls   int
	release *ReleaseInfo
	err     error
	assets  map[string][]byte
}

func (c *fakeReleaseClient) LatestRelease(_ context.Context, _ string) (*ReleaseInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	cp := *c.release
	return &cp, nil
}

func (c *fakeReleaseClient) DownloadAsset(_ context.Context, rawURL string, _ int64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.assets[rawURL]
	if !ok {
		return nil, errors.New("asset not found")
	}
	return b, nil
}

type fakeBinaryUpdater struct {
	mu           sync.Mutex
	replacedName string
	replacedSHA  string
	replaceErr   error
	restarted    bool
	restartDelay time.Duration
}

func (u *fakeBinaryUpdater) ReplaceCurrentBinary(_ context.Context, archiveName string, _ []byte, expectedSHA256 string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.replaceErr != nil {
		return u.replaceErr
	}
	u.replacedName = archiveName
	u.replacedSHA = expectedSHA256
	return nil
}

func (u *fakeBinaryUpdater) ScheduleGracefulRestart(delay time.Duration) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.restarted = true
	u.restartDelay = delay
	return nil
}

func TestIsNewerRelease(t *testing.T) {
	cases := []struct {
		candidate string
		current   string
		want      bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v0.1.0-rc.20", "v0.1.0-rc.19", true},
		{"v0.1.0-rc.10", "v0.1.0-rc.2", true},
		{"v0.1.0", "v0.1.0-rc.20", true},
		{"v0.1.0-rc.20", "v0.1.0", false},
		{"v0.1.0", "dev", false},
		{"v0.1.0", "", false},
		{"invalid", "v0.1.0", false},
	}
	for _, tc := range cases {
		if got := IsNewerRelease(tc.candidate, tc.current); got != tc.want {
			t.Errorf("IsNewerRelease(%q, %q) = %v; want %v", tc.candidate, tc.current, got, tc.want)
		}
	}
}

func TestParseSHA256Sums(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	content := hash + "  suno2api_v0.2.0_linux_amd64.tar.gz\n" +
		hash + " *suno2api_v0.2.0_windows_amd64.zip\n"
	if got, ok := ParseSHA256Sums(content, "suno2api_v0.2.0_linux_amd64.tar.gz"); !ok || got != hash {
		t.Fatalf("ParseSHA256Sums linux = (%q, %v)", got, ok)
	}
	if got, ok := ParseSHA256Sums(content, "suno2api_v0.2.0_windows_amd64.zip"); !ok || got != hash {
		t.Fatalf("ParseSHA256Sums windows = (%q, %v)", got, ok)
	}
	if _, ok := ParseSHA256Sums(content, "missing.tar.gz"); ok {
		t.Fatal("expected missing entry to fail")
	}
}

func TestSystemUpdateCheckCachesAndFallsBackOnError(t *testing.T) {
	store := &memSystemUpdateStore{}
	client := &fakeReleaseClient{
		release: &ReleaseInfo{
			TagName: "v0.2.0",
			Name:    "v0.2.0",
			Body:    "Release notes",
			HTMLURL: "https://github.com/flymuxdotdev/suno2api-go/releases/tag/v0.2.0",
		},
	}
	uc := NewSystemUpdateUsecase(
		BuildInfo{Version: "v0.1.0", Channel: BuildChannelContainer},
		&conf.Update{SelfUpdateEnabled: true},
		store, client, &fakeBinaryUpdater{},
	)
	uc.detectRuntime = func() string { return "" }

	// Missing permission -> 403.
	if _, err := uc.CheckUpdate(context.Background(), false); !kerrors.IsForbidden(err) && !kerrors.IsUnauthorized(err) {
		t.Fatalf("unauthenticated CheckUpdate err = %v; want 401/403", err)
	}

	ctx := superCtx()
	// First check hits GitHub and caches.
	info, err := uc.CheckUpdate(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasUpdate || info.LatestVersion != "v0.2.0" || info.Cached || info.BuildChannel != BuildChannelContainer || info.CanSelfUpdate {
		t.Fatalf("first CheckUpdate = %+v; want has_update=true, cached=false, channel=container, can_self_update=false", info)
	}
	if client.calls != 1 {
		t.Fatalf("github calls = %d; want 1", client.calls)
	}

	// Second check uses Redis cache.
	info2, err := uc.CheckUpdate(ctx, false)
	if err != nil || !info2.Cached || client.calls != 1 {
		t.Fatalf("second CheckUpdate = %+v, err=%v, calls=%d; want cached hit", info2, err, client.calls)
	}

	// Force refresh with GitHub failure falls back to cached info + warning.
	client.err = errors.New("network timeout")
	info3, err := uc.CheckUpdate(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !info3.Cached || info3.LatestVersion != "v0.2.0" || info3.Warning == "" {
		t.Fatalf("fallback CheckUpdate = %+v; want cached fallback with warning", info3)
	}
}

func TestSystemUpdateContainerBlocksSelfUpdate(t *testing.T) {
	for _, runtimeChannel := range []string{BuildChannelContainer, BuildChannelKubernetes} {
		t.Run(runtimeChannel, func(t *testing.T) {
			uc := NewSystemUpdateUsecase(
				BuildInfo{Version: "v0.1.0", Channel: BuildChannelBinary},
				&conf.Update{SelfUpdateEnabled: true},
				&memSystemUpdateStore{}, &fakeReleaseClient{release: &ReleaseInfo{TagName: "v0.2.0"}}, &fakeBinaryUpdater{},
			)
			// Even if BuildChannel was binary, runtime container/Kubernetes detection disables self-update.
			uc.detectRuntime = func() string { return runtimeChannel }

			info, err := uc.CheckUpdate(superCtx(), false)
			if err != nil {
				t.Fatalf("CheckUpdate = %v", err)
			}
			if info.BuildChannel != runtimeChannel || info.CanSelfUpdate {
				t.Fatalf("CheckUpdate = %+v; want channel=%s can_self_update=false", info, runtimeChannel)
			}
			if _, err := uc.ApplyUpdate(superCtx()); !errors.Is(err, ErrSelfUpdateDisabled) {
				t.Fatalf("ApplyUpdate inside %s = %v; want ErrSelfUpdateDisabled", runtimeChannel, err)
			}
			if err := uc.Restart(superCtx()); !errors.Is(err, ErrSelfUpdateDisabled) {
				t.Fatalf("Restart inside %s = %v; want ErrSelfUpdateDisabled", runtimeChannel, err)
			}
		})
	}
}

func TestSystemUpdateApplyAndRestartBareBinary(t *testing.T) {
	archiveData := []byte("fake tar.gz archive payload")
	sum := sha256.Sum256(archiveData)
	shaHex := hex.EncodeToString(sum[:])

	archiveName := "suno2api_v0.2.0_linux_amd64.tar.gz"
	store := &memSystemUpdateStore{}
	client := &fakeReleaseClient{
		release: &ReleaseInfo{
			TagName: "v0.2.0",
			Assets: []ReleaseAsset{
				{Name: archiveName, DownloadURL: "https://github.com/dl/" + archiveName},
				{Name: "SHA256SUMS.txt", DownloadURL: "https://github.com/dl/SHA256SUMS.txt"},
			},
		},
		assets: map[string][]byte{
			"https://github.com/dl/" + archiveName: archiveData,
			"https://github.com/dl/SHA256SUMS.txt": []byte(fmt.Sprintf("%s  %s\n", shaHex, archiveName)),
		},
	}
	updater := &fakeBinaryUpdater{}
	uc := NewSystemUpdateUsecase(
		BuildInfo{Version: "v0.1.0", Channel: BuildChannelBinary},
		&conf.Update{SelfUpdateEnabled: true},
		store, client, updater,
	)
	uc.detectRuntime = func() string { return "" }
	uc.goos = "linux"
	uc.goarch = "amd64"

	// Lock conflict returns ErrUpdateInProgress.
	store.locked = "other-worker"
	if _, err := uc.ApplyUpdate(superCtx()); !errors.Is(err, ErrUpdateInProgress) {
		t.Fatalf("ApplyUpdate while locked = %v; want ErrUpdateInProgress", err)
	}
	store.locked = ""

	res, err := uc.ApplyUpdate(superCtx())
	if err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	if res.PreviousVersion != "v0.1.0" || res.InstalledVersion != "v0.2.0" || !res.RestartRequired {
		t.Fatalf("ApplyUpdate result = %+v", res)
	}
	if updater.replacedName != archiveName || updater.replacedSHA != shaHex {
		t.Fatalf("updater = %+v; want %s / %s", updater, archiveName, shaHex)
	}
	if store.locked != "" {
		t.Fatalf("lock was not released: %q", store.locked)
	}

	// Subsequent CheckUpdate reports restart_required=true.
	info, err := uc.CheckUpdate(superCtx(), false)
	if err != nil || !info.RestartRequired {
		t.Fatalf("CheckUpdate after apply = %+v, err=%v; want restart_required=true", info, err)
	}

	if err := uc.Restart(superCtx()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if !updater.restarted {
		t.Fatal("expected ScheduleGracefulRestart to be invoked")
	}
}

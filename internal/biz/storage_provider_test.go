package biz

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type captureStorageTester struct {
	lastCfg ObjectStorageConfig
	exists  bool
	err     error
}

func (f *captureStorageTester) Test(_ context.Context, cfg ObjectStorageConfig) (bool, error) {
	f.lastCfg = cfg
	return f.exists, f.err
}

func TestObjectStorageProviderValidationAndSwitch(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("z", 32), "test-storage-provider")
	if err != nil {
		t.Fatal(err)
	}
	tester := &captureStorageTester{exists: true}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
	super := superCtx()
	delegated := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "ops@example.com"},
		Access: &Access{Permissions: []string{PermSettingRead, PermSettingUpdate}},
	})

	// 1. Default provider is "s3".
	initial, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("initial ObjectStorage: %v", err)
	}
	if initial.Provider != ObjectStorageProviderS3 {
		t.Fatalf("default provider = %q, want %q", initial.Provider, ObjectStorageProviderS3)
	}

	// 2. Reject unknown provider.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  "unknown_cloud",
		Endpoint:  "https://example.com",
		Bucket:    "suno-bucket",
		AccessKey: "ak",
		SecretKey: "sk",
	}); err == nil {
		t.Fatal("expected error for unsupported provider")
	}

	// 3. UCloud US3 needs no region: it only signed client uploads, which
	// now come through the gateway.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  ObjectStorageProviderUCloudUS3,
		Endpoint:  "https://example-bucket.internal-us-ca.ufileos.com",
		Bucket:    "example-bucket",
		AccessKey: "TOKEN_pub",
		SecretKey: "priv_sec",
	}); err != nil {
		t.Fatalf("UCloud US3 without a region: %v", err)
	}

	// 4. Save valid UCloud US3 config.
	saved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:        true,
		Provider:       ObjectStorageProviderUCloudUS3,
		Endpoint:       "https://example-bucket.internal-us-ca.ufileos.com",
		PublicEndpoint: "https://cdn.example.com",
		Region:         "us-ca",
		Bucket:         "example-bucket",
		AccessKey:      "TOKEN_pub",
		SecretKey:      "priv_sec",
		KeyPrefix:      "suno2api",
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage(ucloud_us3): %v", err)
	}
	if saved.Provider != ObjectStorageProviderUCloudUS3 || saved.Region != "us-ca" || saved.CreateBucket {
		t.Fatalf("unexpected saved ucloud_us3 settings: %+v", saved)
	}

	// 5. TestObjectStorage passes provider="ucloud_us3" and reuses stored secret when unchanged.
	res, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderUCloudUS3,
		Endpoint:       "https://example-bucket.internal-us-ca.ufileos.com",
		PublicEndpoint: "https://cdn.example.com",
		Region:         "us-ca",
		Bucket:         "example-bucket",
		AccessKey:      "TOKEN_pub",
	})
	if err != nil || !res.OK || tester.lastCfg.Provider != ObjectStorageProviderUCloudUS3 || tester.lastCfg.SecretKey != "priv_sec" {
		t.Fatalf("TestObjectStorage = (%+v, %v), lastCfg=%+v", res, err, tester.lastCfg)
	}

	// 6. Switching provider requires re-entering secretKey and super-admin privilege.
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderS3,
		Endpoint:  "https://example-bucket.internal-us-ca.ufileos.com",
		Region:    "us-ca",
		Bucket:    "example-bucket",
		AccessKey: "TOKEN_pub",
	}); err == nil {
		t.Fatal("expected error when switching provider without re-entering secretKey")
	}
	if _, err := uc.SaveObjectStorage(delegated, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  ObjectStorageProviderS3,
		Endpoint:  "https://example-bucket.internal-us-ca.ufileos.com",
		Region:    "us-ca",
		Bucket:    "example-bucket",
		AccessKey: "TOKEN_pub",
		SecretKey: "new_sec",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated provider switch err = %v, want ErrForbidden", err)
	}

	// 7. LoadObjectStorageConfig returns decrypted config with provider.
	cfg, err := LoadObjectStorageConfig(context.Background(), repo, box)
	if err != nil || cfg == nil || cfg.Provider != ObjectStorageProviderUCloudUS3 || cfg.SecretKey != "priv_sec" {
		t.Fatalf("LoadObjectStorageConfig = (%+v, %v)", cfg, err)
	}

	// 8. Qiniu Kodo requires publicEndpoint (bound CDN domain), allows empty endpoint
	// (auto-discovered via UC), and forces CreateBucket=false.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  ObjectStorageProviderQiniuKodo,
		Bucket:    "qiniu-bucket",
		AccessKey: "qiniu_ak",
		SecretKey: "qiniu_sk",
	}); err == nil {
		t.Fatal("expected error when Qiniu Kodo publicEndpoint is empty")
	}
	qSaved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:        true,
		Provider:       ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "https://cdn.qiniu-example.com/",
		Bucket:         "qiniu-bucket",
		AccessKey:      "qiniu_ak",
		SecretKey:      "qiniu_sk",
		KeyPrefix:      "suno2api",
		CreateBucket:   true,
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage(qiniu_kodo): %v", err)
	}
	if qSaved.Provider != ObjectStorageProviderQiniuKodo || qSaved.Endpoint != "" || qSaved.PublicEndpoint != "https://cdn.qiniu-example.com" || qSaved.CreateBucket {
		t.Fatalf("unexpected saved qiniu_kodo settings: %+v", qSaved)
	}

	// 9. TestObjectStorage reuses stored secret for unchanged Qiniu Kodo config,
	// and rejects changing PublicEndpoint without re-entering secretKey.
	res, err = uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "https://cdn.qiniu-example.com",
		Bucket:         "qiniu-bucket",
		AccessKey:      "qiniu_ak",
	})
	if err != nil || !res.OK || tester.lastCfg.Provider != ObjectStorageProviderQiniuKodo || tester.lastCfg.SecretKey != "qiniu_sk" {
		t.Fatalf("TestObjectStorage(qiniu_kodo) = (%+v, %v), lastCfg=%+v", res, err, tester.lastCfg)
	}
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "https://attacker.example.com",
		Bucket:         "qiniu-bucket",
		AccessKey:      "qiniu_ak",
	}); err == nil {
		t.Fatal("expected error when changing Qiniu Kodo publicEndpoint without re-entering secretKey")
	}

	// 10. Qiniu Kodo rejects upload-only hosts (*.qiniup.com / up*.qbox.me) in publicEndpoint.
	for _, badHost := range []string{"https://up-z0.qiniup.com", "https://upload-na0.qiniup.com", "https://up.qbox.me"} {
		if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Enabled:        true,
			Provider:       ObjectStorageProviderQiniuKodo,
			PublicEndpoint: badHost,
			Bucket:         "qiniu-bucket",
			AccessKey:      "qiniu_ak",
			SecretKey:      "qiniu_sk",
		}); err == nil {
			t.Fatalf("expected SaveObjectStorage to reject upload-only host %q as publicEndpoint", badHost)
		}
	}
}

func TestObjectStorageFilesystemProviderAndFallbackView(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("k", 32), "test-storage-fs")
	if err != nil {
		t.Fatal(err)
	}
	tester := &captureStorageTester{exists: true}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
	super := superCtx()

	// Without local_dir configured, disabled storage reports empty EffectiveProvider
	// and rejects enabling or testing filesystem storage.
	view, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage: %v", err)
	}
	if view.EffectiveProvider != "" || view.LocalDir != "" {
		t.Fatalf("unconfigured view = %+v, want empty EffectiveProvider and LocalDir", view)
	}
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:  true,
		Provider: ObjectStorageProviderFilesystem,
	}); err == nil {
		t.Fatal("expected SaveObjectStorage(filesystem) to fail when local_dir is empty")
	}
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderFilesystem,
	}); err == nil {
		t.Fatal("expected TestObjectStorage(filesystem) to fail when local_dir is empty")
	}

	// With local_dir configured, disabled DB storage reports EffectiveProvider="filesystem".
	uc.SetLocalStorageDir("/var/lib/suno2api/media")
	view, err = uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage(with local_dir): %v", err)
	}
	if view.EffectiveProvider != ObjectStorageProviderFilesystem || view.LocalDir != "/var/lib/suno2api/media" {
		t.Fatalf("fallback view = %+v, want filesystem fallback with LocalDir", view)
	}

	// Save S3 first so a stored SecretKeyBox exists, then switch to filesystem:
	// cloud credentials must be cleared and not reused.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  ObjectStorageProviderS3,
		Endpoint:  "https://s3.us-east-1.amazonaws.com",
		Bucket:    "suno-bucket",
		AccessKey: "ak",
		SecretKey: "sk",
	}); err != nil {
		t.Fatalf("SaveObjectStorage(s3): %v", err)
	}

	// Invalid relative key_prefix values must be rejected for filesystem.
	for _, badPrefix := range []string{
		"/abs",
		"../escape",
		"a/../b",
		".",
		"a/./b",
		"a//b",
		`a\b`,
		"a\x00b",
		"C:drive",
		"CON",
		"sub/nul.txt",
		"COM\u00b9",
		"COM\u00b2.mp3",
		"LPT\u00b3",
		"con .txt",
		"foo .mp3",
		"sub /bar",
		"sub./bar",
		".suno2api-tmp",
		"sub/.suno2api-tmp",
	} {
		if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Enabled:   true,
			Provider:  ObjectStorageProviderFilesystem,
			KeyPrefix: badPrefix,
		}); err == nil {
			t.Fatalf("expected filesystem SaveObjectStorage to reject keyPrefix %q", badPrefix)
		}
	}

	saved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:        true,
		Provider:       ObjectStorageProviderFilesystem,
		PublicEndpoint: "https://media.example.com/",
		KeyPrefix:      "prod/media/",
		PublicRead:     true,
		// Stale cloud fields must be stripped.
		Endpoint:     "https://s3.us-east-1.amazonaws.com",
		Bucket:       "stale-bucket",
		AccessKey:    "stale-ak",
		SecretKey:    "stale-sk",
		CreateBucket: true,
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage(filesystem): %v", err)
	}
	if saved.Provider != ObjectStorageProviderFilesystem ||
		saved.EffectiveProvider != ObjectStorageProviderFilesystem ||
		saved.KeyPrefix != "prod/media" ||
		saved.PublicEndpoint != "https://media.example.com" ||
		!saved.PublicRead ||
		saved.SecretKeySet ||
		saved.Endpoint != "" ||
		saved.Bucket != "" ||
		saved.AccessKey != "" ||
		saved.CreateBucket {
		t.Fatalf("unexpected saved filesystem settings: %+v", saved)
	}

	// TestObjectStorage works for filesystem without secretKey.
	res, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderFilesystem,
		KeyPrefix: "prod/media",
	})
	if err != nil || !res.OK || tester.lastCfg.Provider != ObjectStorageProviderFilesystem {
		t.Fatalf("TestObjectStorage(filesystem) = (%+v, %v), lastCfg=%+v", res, err, tester.lastCfg)
	}

	// Switching back to S3 must require re-entering secretKey (old cloud secret was cleared).
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Enabled:   true,
		Provider:  ObjectStorageProviderS3,
		Endpoint:  "https://s3.us-east-1.amazonaws.com",
		Bucket:    "suno-bucket",
		AccessKey: "ak",
	}); err == nil {
		t.Fatal("expected switching from filesystem back to S3 without secretKey to fail")
	}
}

func TestLoadExplicitPublicBaseURLAndSanitizeFilename(t *testing.T) {
	ctx := context.Background()
	repo := newMemSettingRepo()

	if got, err := LoadExplicitPublicBaseURL(ctx, repo); err != nil || got != "" {
		t.Fatalf("missing auth setting = (%q, %v), want empty", got, err)
	}
	// Saving default http://localhost:5173 must NOT be treated as an explicit public URL.
	if err := repo.Save(ctx, settingAuth, AuthSettings{PublicBaseURL: DefaultPublicBaseURL}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadExplicitPublicBaseURL(ctx, repo); err != nil || got != "" {
		t.Fatalf("default publicBaseUrl = (%q, %v), want empty", got, err)
	}
	if err := repo.Save(ctx, settingAuth, AuthSettings{PublicBaseURL: "https://Suno.Example.com/"}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadExplicitPublicBaseURL(ctx, repo); err != nil || got != "https://Suno.Example.com" {
		t.Fatalf("explicit publicBaseUrl = (%q, %v), want https://Suno.Example.com", got, err)
	}

	if got := SanitizeMediaFilename("  ../My\r\nSong/\\Name\x00.mp3  "); got != "..MySongName.mp3" {
		t.Fatalf("SanitizeMediaFilename = %q", got)
	}
	if got := SanitizeMediaFilename(".."); got != "" {
		t.Fatalf("SanitizeMediaFilename('..') = %q, want empty", got)
	}
}

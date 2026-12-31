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

	// 1. Without local_dir and with no DB record, provider is empty (unconfigured).
	initial, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("initial ObjectStorage: %v", err)
	}
	if initial.Provider != "" {
		t.Fatalf("default provider without local_dir = %q, want empty", initial.Provider)
	}

	// 2. Reject unknown or empty provider.
	for _, badProvider := range []string{"", "unknown_cloud"} {
		if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Provider:  badProvider,
			Endpoint:  "https://example.com",
			Bucket:    "suno-bucket",
			AccessKey: "ak",
			SecretKey: "sk",
		}); err == nil {
			t.Fatalf("expected error for unsupported provider %q", badProvider)
		}
	}

	// 3. UCloud US3 needs no region: it only signed client uploads, which
	// now come through the gateway.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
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
	if saved.Provider != ObjectStorageProviderUCloudUS3 || saved.CloudProvider != ObjectStorageProviderUCloudUS3 || saved.Region != "us-ca" || saved.CreateBucket {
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

	// 6. Switching cloud provider requires re-entering secretKey and super-admin privilege.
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
	cfg, err := LoadObjectStorageConfig(context.Background(), repo, box, "")
	if err != nil || cfg == nil || cfg.Provider != ObjectStorageProviderUCloudUS3 || cfg.SecretKey != "priv_sec" {
		t.Fatalf("LoadObjectStorageConfig = (%+v, %v)", cfg, err)
	}

	// 8. Qiniu Kodo requires publicEndpoint (bound CDN domain), allows empty endpoint
	// (auto-discovered via UC), and forces CreateBucket=false.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderQiniuKodo,
		Bucket:    "qiniu-bucket",
		AccessKey: "qiniu_ak",
		SecretKey: "qiniu_sk",
	}); err == nil {
		t.Fatal("expected error when Qiniu Kodo publicEndpoint is empty")
	}
	qSaved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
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

func TestObjectStorageFilesystemDefaultPreservesCloudAndRejectsKeyPrefix(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("k", 32), "test-storage-fs")
	if err != nil {
		t.Fatal(err)
	}
	tester := &captureStorageTester{exists: true}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
	savedCallbacks := 0
	uc.SetOnObjectStorageSaved(func() { savedCallbacks++ })
	super := superCtx()

	// Without local_dir configured, empty DB reports empty Provider and rejects
	// saving or testing filesystem storage.
	view, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage: %v", err)
	}
	if view.Provider != "" || view.LocalDir != "" {
		t.Fatalf("unconfigured view = %+v, want empty Provider and LocalDir", view)
	}
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderFilesystem,
	}); err == nil {
		t.Fatal("expected SaveObjectStorage(filesystem) to fail when local_dir is empty")
	}
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderFilesystem,
	}); err == nil {
		t.Fatal("expected TestObjectStorage(filesystem) to fail when local_dir is empty")
	}

	// With local_dir configured, empty DB defaults directly to first-class "filesystem".
	uc.SetLocalStorageDir("/var/lib/suno2api/media")
	view, err = uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage(with local_dir): %v", err)
	}
	if view.Provider != ObjectStorageProviderFilesystem || view.LocalDir != "/var/lib/suno2api/media" {
		t.Fatalf("default view = %+v, want first-class filesystem with LocalDir", view)
	}
	// TestObjectStorage works out-of-the-box for filesystem with no DB record.
	res, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderFilesystem,
	})
	if err != nil || !res.OK || tester.lastCfg.Provider != ObjectStorageProviderFilesystem {
		t.Fatalf("TestObjectStorage(filesystem default) = (%+v, %v), lastCfg=%+v", res, err, tester.lastCfg)
	}

	// Save S3 first so a stored SecretKeyBox and cloud connection exist.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderS3,
		Endpoint:       "https://s3.us-east-1.amazonaws.com",
		PublicEndpoint: "https://cdn.s3.example.com",
		Bucket:         "suno-bucket",
		AccessKey:      "ak",
		SecretKey:      "sk",
		KeyPrefix:      "suno",
		PublicRead:     true,
	}); err != nil {
		t.Fatalf("SaveObjectStorage(s3): %v", err)
	}
	if savedCallbacks != 1 {
		t.Fatalf("savedCallbacks = %d, want 1", savedCallbacks)
	}

	// Filesystem rejects any non-empty keyPrefix.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderFilesystem,
		KeyPrefix: "prod/media",
	}); err == nil {
		t.Fatal("expected filesystem SaveObjectStorage to reject non-empty keyPrefix")
	}
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderFilesystem,
		KeyPrefix: "prod/media",
	}); err == nil {
		t.Fatal("expected filesystem TestObjectStorage to reject non-empty keyPrefix")
	}

	// Switching to filesystem preserves cloud connection fields & SecretKeySet
	// while storing filesystem's own publicEndpoint & publicRead, and exposes
	// both local_* and cloud_* public fields in the settings view.
	saved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderFilesystem,
		PublicEndpoint: "https://media.example.com/",
		PublicRead:     false,
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage(filesystem): %v", err)
	}
	if saved.Provider != ObjectStorageProviderFilesystem ||
		saved.CloudProvider != ObjectStorageProviderS3 ||
		saved.PublicEndpoint != "https://media.example.com" ||
		saved.PublicRead ||
		saved.LocalPublicEndpoint != "https://media.example.com" ||
		saved.LocalPublicRead ||
		saved.CloudPublicEndpoint != "https://cdn.s3.example.com" ||
		!saved.CloudPublicRead ||
		!saved.SecretKeySet ||
		saved.Endpoint != "https://s3.us-east-1.amazonaws.com" ||
		saved.Bucket != "suno-bucket" ||
		saved.AccessKey != "ak" ||
		saved.KeyPrefix != "suno" {
		t.Fatalf("unexpected saved filesystem settings: %+v", saved)
	}
	if savedCallbacks != 2 {
		t.Fatalf("savedCallbacks = %d, want 2", savedCallbacks)
	}

	// Active LoadObjectStorageConfig returns filesystem (never cloud KeyPrefix/SecretKey).
	activeCfg, err := LoadObjectStorageConfig(context.Background(), repo, box, "/var/lib/suno2api/media")
	if err != nil || activeCfg == nil || activeCfg.Provider != ObjectStorageProviderFilesystem || activeCfg.KeyPrefix != "" || activeCfg.PublicEndpoint != "https://media.example.com" || activeCfg.PublicRead {
		t.Fatalf("LoadObjectStorageConfig(filesystem) = (%+v, %v)", activeCfg, err)
	}

	// Switching back to the SAME S3 target reuses the preserved secretKey
	// and keeps local_public_endpoint / local_public_read visible in the view.
	resBack, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderS3,
		Endpoint:       "https://s3.us-east-1.amazonaws.com",
		PublicEndpoint: "https://cdn.s3.example.com",
		Bucket:         "suno-bucket",
		AccessKey:      "ak",
		KeyPrefix:      "suno",
	})
	if err != nil || !resBack.OK || tester.lastCfg.SecretKey != "sk" {
		t.Fatalf("TestObjectStorage(switch back to preserved S3) = (%+v, %v), lastCfg=%+v", resBack, err, tester.lastCfg)
	}
	savedBack, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderS3,
		Endpoint:       "https://s3.us-east-1.amazonaws.com",
		PublicEndpoint: "https://cdn.s3.example.com",
		Bucket:         "suno-bucket",
		AccessKey:      "ak",
		KeyPrefix:      "suno",
		PublicRead:     true,
	})
	if err != nil ||
		savedBack.Provider != ObjectStorageProviderS3 ||
		!savedBack.SecretKeySet ||
		savedBack.PublicEndpoint != "https://cdn.s3.example.com" ||
		!savedBack.PublicRead ||
		savedBack.CloudPublicEndpoint != "https://cdn.s3.example.com" ||
		!savedBack.CloudPublicRead ||
		savedBack.LocalPublicEndpoint != "https://media.example.com" ||
		savedBack.LocalPublicRead {
		t.Fatalf("SaveObjectStorage(switch back to preserved S3) = (%+v, %v)", savedBack, err)
	}

	// Switching from filesystem to a DIFFERENT cloud provider or endpoint still requires secretKey.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderFilesystem,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderUCloudUS3,
		Endpoint:  "https://s3.us-east-1.amazonaws.com",
		Bucket:    "suno-bucket",
		AccessKey: "ak",
	}); err == nil {
		t.Fatal("expected switching to a different cloud provider without secretKey to fail")
	}
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderS3,
		Endpoint:  "https://evil.example.com",
		Bucket:    "suno-bucket",
		AccessKey: "ak",
	}); err == nil {
		t.Fatal("expected switching to a different endpoint without secretKey to fail")
	}

	// Legacy pre-refactor record with enabled=false migrates transparently to
	// first-class filesystem when local_dir != "" while keeping cloud fields.
	if err := repo.Save(context.Background(), settingObjectStorage, map[string]any{
		"enabled":        false,
		"provider":       ObjectStorageProviderS3,
		"endpoint":       "https://legacy-s3.example.com",
		"bucket":         "legacy-bkt",
		"access_key":     "legacy-ak",
		"secret_key_box": box.Seal("legacy-sk"),
	}); err != nil {
		t.Fatal(err)
	}
	legacyView, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage(legacy enabled=false): %v", err)
	}
	if legacyView.Provider != ObjectStorageProviderFilesystem || legacyView.CloudProvider != ObjectStorageProviderS3 || legacyView.Endpoint != "https://legacy-s3.example.com" || !legacyView.SecretKeySet {
		t.Fatalf("legacy view = %+v, want filesystem with preserved legacy S3", legacyView)
	}

	// Legacy pre-multi-provider record with enabled=true and NO provider field
	// MUST stay active S3 even when local_dir != "" (never silently downgraded to filesystem).
	if err := repo.Save(context.Background(), settingObjectStorage, map[string]any{
		"enabled":         true,
		"endpoint":        "https://legacy-enabled-s3.example.com",
		"public_endpoint": "https://legacy-cdn.example.com",
		"bucket":          "legacy-enabled-bkt",
		"access_key":      "legacy-ak",
		"secret_key_box":  box.Seal("legacy-enabled-sk"),
		"public_read":     true,
	}); err != nil {
		t.Fatal(err)
	}
	legacyEnabledView, err := uc.ObjectStorage(super)
	if err != nil {
		t.Fatalf("ObjectStorage(legacy enabled=true without provider): %v", err)
	}
	if legacyEnabledView.Provider != ObjectStorageProviderS3 ||
		legacyEnabledView.CloudProvider != ObjectStorageProviderS3 ||
		legacyEnabledView.Endpoint != "https://legacy-enabled-s3.example.com" ||
		legacyEnabledView.CloudPublicEndpoint != "https://legacy-cdn.example.com" ||
		!legacyEnabledView.CloudPublicRead ||
		!legacyEnabledView.SecretKeySet {
		t.Fatalf("legacy enabled=true view = %+v, want active s3", legacyEnabledView)
	}
	legacyCfg, err := LoadObjectStorageConfig(context.Background(), repo, box, "/var/lib/suno2api/media")
	if err != nil || legacyCfg == nil || legacyCfg.Provider != ObjectStorageProviderS3 || legacyCfg.Endpoint != "https://legacy-enabled-s3.example.com" || legacyCfg.SecretKey != "legacy-enabled-sk" {
		t.Fatalf("LoadObjectStorageConfig(legacy enabled=true) = (%+v, %v), want active s3", legacyCfg, err)
	}
	if p, lcfg, err := LoadLocalObjectStorageConfig(context.Background(), repo, "/var/lib/suno2api/media"); err != nil || p != ObjectStorageProviderS3 || lcfg != nil {
		t.Fatalf("LoadLocalObjectStorageConfig(legacy enabled=true) = (%q, %+v, %v), want (s3, nil, nil)", p, lcfg, err)
	}
}

func TestIsPublicClipObjectKey(t *testing.T) {
	for _, pub := range []string{
		"clips/c1/audio.mp3",
		"clips/c1/audio.m4a",
		"clips/c1/audio.ogg",
		"clips/c1/audio.wav",
		"clips/c1/audio_fallback.wav",
		"clips/c1/cover.jpg",
		"clips/c1/cover_large.jpg",
		"clips/c1/transcription.mid",
	} {
		if !IsPublicClipObjectKey(pub) {
			t.Errorf("IsPublicClipObjectKey(%q) = false, want true", pub)
		}
	}
	for _, priv := range []string{
		"",
		"files/f1",
		"voices/recordings/r1/sample.wav",
		"clips/test/c1/audio.mp3",
		"clips/archive/files/f1",
		"clips/c1/notes.json",
		"clips/c1/evil.html",
		"clips/c1/evil.svg",
		"clips/../files/f1",
		"clips/.suno2api-tmp/audio.mp3",
	} {
		if IsPublicClipObjectKey(priv) {
			t.Errorf("IsPublicClipObjectKey(%q) = true, want false", priv)
		}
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

func TestObjectStorageCloudflareR2ValidationAndDefaults(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("r", 32), "test-storage-r2")
	if err != nil {
		t.Fatal(err)
	}
	tester := &captureStorageTester{exists: true}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
	super := superCtx()

	const accountID = "0123456789abcdef0123456789abcdef"
	const canonicalEP = "https://" + accountID + ".r2.cloudflarestorage.com"

	// 1. Account ID auto-expands to https://<account_id>.r2.cloudflarestorage.com
	// and locks region=auto, bucket_lookup=path, create_bucket=false.
	saved, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderCloudflareR2,
		Endpoint:       strings.ToUpper(accountID),
		PublicEndpoint: "https://pub-abc123.r2.dev/",
		Region:         "us-east-1",
		Bucket:         "suno-r2",
		AccessKey:      "r2-ak",
		SecretKey:      "r2-sk",
		BucketLookup:   "dns",
		KeyPrefix:      "media",
		CreateBucket:   true,
		PublicRead:     false,
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage(cloudflare_r2 account ID): %v", err)
	}
	if saved.Provider != ObjectStorageProviderCloudflareR2 ||
		saved.CloudProvider != ObjectStorageProviderCloudflareR2 ||
		saved.Endpoint != canonicalEP ||
		saved.PublicEndpoint != "https://pub-abc123.r2.dev" ||
		saved.Region != "auto" ||
		saved.BucketLookup != "path" ||
		saved.CreateBucket ||
		saved.PublicRead {
		t.Fatalf("unexpected saved cloudflare_r2 settings: %+v", saved)
	}

	// 2. TestObjectStorage reuses stored secret even when caller submits the bare
	// Account ID while canonical URL is stored.
	res, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderCloudflareR2,
		Endpoint:       accountID,
		PublicEndpoint: "https://pub-abc123.r2.dev",
		Bucket:         "suno-r2",
		AccessKey:      "r2-ak",
		KeyPrefix:      "media",
	})
	if err != nil || !res.OK ||
		tester.lastCfg.Provider != ObjectStorageProviderCloudflareR2 ||
		tester.lastCfg.Endpoint != canonicalEP ||
		tester.lastCfg.Region != "auto" ||
		tester.lastCfg.BucketLookup != "path" ||
		tester.lastCfg.CreateBucket ||
		tester.lastCfg.SecretKey != "r2-sk" {
		t.Fatalf("TestObjectStorage(cloudflare_r2 bare account ID) = (%+v, %v), lastCfg=%+v", res, err, tester.lastCfg)
	}

	// 3. Changing Account ID or jurisdictional endpoint without re-entering secretKey fails.
	if _, err := uc.TestObjectStorage(super, ObjectStorageSettingsInput{
		Provider:  ObjectStorageProviderCloudflareR2,
		Endpoint:  "https://" + accountID + ".eu.r2.cloudflarestorage.com",
		Bucket:    "suno-r2",
		AccessKey: "r2-ak",
	}); err == nil {
		t.Fatal("expected error when switching R2 endpoint to jurisdictional host without secretKey")
	}

	// 4. Jurisdictional endpoints (eu, fedramp) are accepted directly.
	for _, ep := range []string{
		"https://" + accountID + ".eu.r2.cloudflarestorage.com",
		"https://" + accountID + ".fedramp.r2.cloudflarestorage.com",
		accountID + ".eu.r2.cloudflarestorage.com",
	} {
		s, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Provider:       ObjectStorageProviderCloudflareR2,
			Endpoint:       ep,
			PublicEndpoint: "https://cdn.example.com",
			Bucket:         "suno-r2",
			AccessKey:      "r2-ak",
			SecretKey:      "r2-sk",
			PublicRead:     true,
		})
		if err != nil {
			t.Fatalf("SaveObjectStorage(cloudflare_r2 %q): %v", ep, err)
		}
		if !strings.HasPrefix(s.Endpoint, "https://") || !strings.HasSuffix(s.Endpoint, ".r2.cloudflarestorage.com") {
			t.Fatalf("normalized endpoint = %q", s.Endpoint)
		}
		if s.Region != "auto" || s.BucketLookup != "path" || s.CreateBucket || !s.PublicRead {
			t.Fatalf("unexpected R2 settings for %q: %+v", ep, s)
		}
	}

	// 5. Reject invalid endpoints (non-R2 host, http scheme, r2.dev, path, bare root).
	for _, badEP := range []string{
		"",
		"http://" + accountID + ".r2.cloudflarestorage.com",
		"https://s3.us-east-1.amazonaws.com",
		"https://pub-abc123.r2.dev",
		"https://r2.cloudflarestorage.com",
		"https://" + accountID + ".r2.cloudflarestorage.com/suno-r2",
		"https://a.b.c.r2.cloudflarestorage.com",
		"https://" + accountID + ".r2.cloudflarestorage.com:443",
		"not a valid account id",
	} {
		if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Provider:  ObjectStorageProviderCloudflareR2,
			Endpoint:  badEP,
			Bucket:    "suno-r2",
			AccessKey: "r2-ak",
			SecretKey: "r2-sk",
		}); err == nil {
			t.Errorf("SaveObjectStorage(cloudflare_r2) accepted invalid endpoint %q", badEP)
		}
	}

	// 6. public_read=true requires a valid https:// public_endpoint (not empty, not http, not r2.cloudflarestorage.com).
	for _, badPub := range []string{
		"",
		"http://pub-abc123.r2.dev",
		"http://cdn.example.com",
		"https://cdn.example.com/subpath",
		canonicalEP,
	} {
		if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
			Provider:       ObjectStorageProviderCloudflareR2,
			Endpoint:       accountID,
			PublicEndpoint: badPub,
			Bucket:         "suno-r2",
			AccessKey:      "r2-ak",
			SecretKey:      "r2-sk",
			PublicRead:     true,
		}); err == nil {
			t.Errorf("SaveObjectStorage(cloudflare_r2 publicRead=true) accepted invalid publicEndpoint %q", badPub)
		}
	}

	// 7. Reject r2.cloudflarestorage.com in publicEndpoint even when publicRead=false.
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderCloudflareR2,
		Endpoint:       accountID,
		PublicEndpoint: canonicalEP,
		Bucket:         "suno-r2",
		AccessKey:      "r2-ak",
		SecretKey:      "r2-sk",
		PublicRead:     false,
	}); err == nil {
		t.Fatal("expected publicEndpoint pointing at r2.cloudflarestorage.com to be rejected")
	}

	// 8. LoadObjectStorageConfig decrypts and keeps R2 locked defaults.
	cfg, err := LoadObjectStorageConfig(context.Background(), repo, box, "")
	if err != nil || cfg == nil ||
		cfg.Provider != ObjectStorageProviderCloudflareR2 ||
		cfg.Region != "auto" ||
		cfg.BucketLookup != "path" ||
		cfg.CreateBucket ||
		cfg.SecretKey != "r2-sk" {
		t.Fatalf("LoadObjectStorageConfig(cloudflare_r2) = (%+v, %v)", cfg, err)
	}
}

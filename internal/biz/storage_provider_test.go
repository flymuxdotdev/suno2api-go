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

package biz

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type memSettingRepo struct {
	data map[string][]byte
}

func newMemSettingRepo() *memSettingRepo {
	return &memSettingRepo{data: map[string][]byte{}}
}

func (r *memSettingRepo) Load(_ context.Context, key string, v any) (bool, error) {
	raw, ok := r.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func (r *memSettingRepo) Save(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.data[key] = raw
	return nil
}

type fakeCaptchaProvider struct {
	balance float64
	lastKey string
	token   string
}

func (f *fakeCaptchaProvider) Balance(_ context.Context, cfg CaptchaConfig) (float64, error) {
	f.lastKey = cfg.ClientKey
	return f.balance, nil
}

func (f *fakeCaptchaProvider) Solve(_ context.Context, cfg CaptchaConfig, _ CaptchaChallenge) (CaptchaSolution, error) {
	f.lastKey = cfg.ClientKey
	return CaptchaSolution{Token: f.token}, nil
}

type fakeStorageTester struct {
	exists     bool
	lastSecret string
}

func (f *fakeStorageTester) Test(_ context.Context, cfg ObjectStorageConfig) (bool, error) {
	f.lastSecret = cfg.SecretKey
	return f.exists, nil
}

func TestCaptchaSettingsLifecycleAndSolver(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("x", 32), "test-settings")
	if err != nil {
		t.Fatal(err)
	}
	capProv := &fakeCaptchaProvider{balance: 88.5, token: "tok-ok"}
	uc := NewSettingUsecase(repo, nil, box, nil, capProv, nil, nil, nil, nil)
	ctx := superCtx()

	// Enabling without a key must fail.
	if _, err := uc.SaveCaptcha(ctx, CaptchaSettingsInput{Enabled: true, Provider: CaptchaProviderYesCaptcha}); err == nil {
		t.Fatal("expected error enabling captcha without clientKey")
	}

	// Save with key -> sealed in storage, ClientKeySet=true.
	saved, err := uc.SaveCaptcha(ctx, CaptchaSettingsInput{
		Enabled:        true,
		Provider:       CaptchaProviderYesCaptcha,
		ClientKey:      "my-secret-yc-key",
		TimeoutSeconds: 90,
	})
	if err != nil {
		t.Fatalf("SaveCaptcha: %v", err)
	}
	if !saved.Enabled || !saved.ClientKeySet || saved.TimeoutSeconds != 90 {
		t.Fatalf("unexpected saved captcha: %+v", saved)
	}
	if strings.Contains(string(repo.data[settingCaptcha]), "my-secret-yc-key") {
		t.Fatal("client key stored in plaintext!")
	}

	// Updating with empty clientKey preserves stored secret.
	saved2, err := uc.SaveCaptcha(ctx, CaptchaSettingsInput{
		Enabled:        true,
		Provider:       CaptchaProviderYesCaptcha,
		TimeoutSeconds: 150,
	})
	if err != nil || !saved2.ClientKeySet || saved2.TimeoutSeconds != 150 {
		t.Fatalf("SaveCaptcha keep-secret: %+v, %v", saved2, err)
	}

	// TestCaptcha with empty clientKey uses stored key.
	res, err := uc.TestCaptcha(ctx, CaptchaSettingsInput{Provider: CaptchaProviderYesCaptcha})
	if err != nil || !res.OK || res.Balance != 88.5 || capProv.lastKey != "my-secret-yc-key" {
		t.Fatalf("TestCaptcha = %+v (lastKey=%q), err=%v", res, capProv.lastKey, err)
	}

	// Runtime CaptchaSolver hot-loads live settings.
	solver := NewCaptchaSolver(repo, box, capProv)
	sol, err := solver.Solve(ctx, CaptchaChallenge{Kind: CaptchaKindTurnstile, WebsiteURL: "https://suno.com", WebsiteKey: "k"})
	if err != nil || sol.Token != "tok-ok" {
		t.Fatalf("Solver.Solve = %+v, %v", sol, err)
	}
}

func TestObjectStorageSettingsLifecycle(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("y", 32), "test-settings")
	if err != nil {
		t.Fatal(err)
	}
	tester := &fakeStorageTester{exists: true}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
	ctx := superCtx()

	saved, err := uc.SaveObjectStorage(ctx, ObjectStorageSettingsInput{
		Provider:     ObjectStorageProviderS3,
		Endpoint:     "https://s3.us-east-1.amazonaws.com",
		Region:       "us-east-1",
		Bucket:       "suno-media",
		AccessKey:    "AKIA123",
		SecretKey:    "super-s3-secret",
		BucketLookup: "path",
		KeyPrefix:    "clips",
		CreateBucket: true,
	})
	if err != nil {
		t.Fatalf("SaveObjectStorage: %v", err)
	}
	if saved.Provider != ObjectStorageProviderS3 || !saved.SecretKeySet || saved.Bucket != "suno-media" {
		t.Fatalf("unexpected saved object storage: %+v", saved)
	}
	if strings.Contains(string(repo.data[settingObjectStorage]), "super-s3-secret") {
		t.Fatal("secret key stored in plaintext!")
	}

	// TestObjectStorage with empty secretKey uses stored secret.
	res, err := uc.TestObjectStorage(ctx, ObjectStorageSettingsInput{
		Provider:     ObjectStorageProviderS3,
		Endpoint:     "https://s3.us-east-1.amazonaws.com",
		Bucket:       "suno-media",
		AccessKey:    "AKIA123",
		BucketLookup: "path",
	})
	if err != nil || !res.OK || !res.BucketExists || tester.lastSecret != "super-s3-secret" {
		t.Fatalf("TestObjectStorage = %+v (lastSecret=%q), err=%v", res, tester.lastSecret, err)
	}

	// LoadObjectStorageConfig decrypts live config.
	cfg, err := LoadObjectStorageConfig(ctx, repo, box, "")
	if err != nil || cfg == nil || cfg.SecretKey != "super-s3-secret" || cfg.Bucket != "suno-media" {
		t.Fatalf("LoadObjectStorageConfig = %+v, %v", cfg, err)
	}
}

type fakeMailTester struct {
	lastCfg MailConfig
	lastTo  string
	err     error
}

func (f *fakeMailTester) Test(_ context.Context, cfg MailConfig, to string) error {
	f.lastCfg = cfg
	f.lastTo = to
	return f.err
}

func TestMailSettingsLifecycle(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("z", 32), "test-settings")
	if err != nil {
		t.Fatal(err)
	}
	tester := &fakeMailTester{}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, tester, nil, nil)
	ctx := superCtx()

	saved, err := uc.SaveMail(ctx, MailSettingsInput{
		Enabled:        true,
		From:           "Suno2API <no-reply@example.com>",
		SMTPHost:       "smtp.example.com",
		SMTPPort:       587,
		SMTPUsername:   "mailer",
		SMTPPassword:   "super-smtp-pass",
		SMTPSecurity:   "starttls",
		TimeoutSeconds: 25,
	})
	if err != nil {
		t.Fatalf("SaveMail: %v", err)
	}
	if !saved.Enabled || !saved.SMTPPasswordSet || saved.SMTPHost != "smtp.example.com" {
		t.Fatalf("unexpected saved mail settings: %+v", saved)
	}
	if strings.Contains(string(repo.data[settingMail]), "super-smtp-pass") {
		t.Fatal("smtp password stored in plaintext!")
	}

	// TestMail with empty password reuses stored sealed password.
	res, err := uc.TestMail(ctx, MailSettingsInput{
		From:         "Suno2API <no-reply@example.com>",
		SMTPHost:     "smtp.example.com",
		SMTPPort:     587,
		SMTPUsername: "mailer",
		SMTPSecurity: "starttls",
	}, "admin@example.com")
	if err != nil || !res.OK || res.To != "admin@example.com" || tester.lastCfg.SMTPPassword != "super-smtp-pass" {
		t.Fatalf("TestMail = %+v (lastPass=%q), err=%v", res, tester.lastCfg.SMTPPassword, err)
	}

	// LoadMailConfig decrypts live config when enabled.
	cfg, err := LoadMailConfig(ctx, repo, box)
	if err != nil || cfg == nil || cfg.SMTPPassword != "super-smtp-pass" || cfg.SMTPHost != "smtp.example.com" {
		t.Fatalf("LoadMailConfig = %+v, %v", cfg, err)
	}

	// Changing SMTP host without re-entering password must refuse to test with old secret.
	if _, err := uc.TestMail(ctx, MailSettingsInput{
		From:         "Suno2API <no-reply@example.com>",
		SMTPHost:     "evil.example.com",
		SMTPPort:     587,
		SMTPUsername: "mailer",
		SMTPSecurity: "starttls",
	}, "admin@example.com"); err == nil {
		t.Fatal("expected TestMail to reject reusing stored password on a different SMTP host")
	}

	// Saving with a different SMTP host and empty password must clear the stored password.
	saved, err = uc.SaveMail(ctx, MailSettingsInput{
		Enabled:      true,
		From:         "Suno2API <no-reply@example.com>",
		SMTPHost:     "evil.example.com",
		SMTPPort:     587,
		SMTPUsername: "mailer",
		SMTPSecurity: "starttls",
	})
	if err != nil {
		t.Fatalf("SaveMail: %v", err)
	}
	if saved.SMTPPasswordSet {
		t.Fatal("expected stored SMTP password to be cleared when host changes")
	}
}

func TestDelegatedSettingRoleCannotChangeSensitiveTargetsOrProbe(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("z", 32), "test-settings-rbac")
	if err != nil {
		t.Fatal(err)
	}
	capProv := &fakeCaptchaProvider{balance: 10}
	storageTester := &fakeStorageTester{exists: true}
	voiceFactory := &stubVoiceClonerFactory{aacSupported: true}
	uc := NewSettingUsecase(repo, nil, box, nil, capProv, storageTester, nil, voiceFactory, nil)

	super := superCtx()
	delegated := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "ops@example.com"},
		Access: &Access{Permissions: []string{PermSettingRead, PermSettingUpdate}},
	})

	// Seed baseline settings as super admin.
	if _, err := uc.SaveAuth(super, AuthSettings{
		PublicBaseURL:           "https://suno.example.com",
		SessionTTLSeconds:       3600,
		EmailVerifyTTLSeconds:   3600,
		PasswordResetTTLSeconds: 1800,
	}); err != nil {
		t.Fatalf("seed SaveAuth: %v", err)
	}
	if _, err := uc.SaveObjectStorage(super, ObjectStorageSettingsInput{
		Provider:       ObjectStorageProviderS3,
		Endpoint:       "https://s3.example.com",
		PublicEndpoint: "https://cdn.example.com",
		Region:         "us-east-1",
		Bucket:         "media",
		AccessKey:      "ak",
		SecretKey:      "sk",
		KeyPrefix:      "prod",
	}); err != nil {
		t.Fatalf("seed SaveObjectStorage: %v", err)
	}
	if _, err := uc.SaveVoice(super, VoiceSettingsInput{
		Enabled:        true,
		Provider:       VoiceProviderVolcengine,
		BaseURL:        "https://openspeech.bytedance.com/api/v1",
		APIKey:         "voice-key",
		TimeoutSeconds: 45,
	}); err != nil {
		t.Fatalf("seed SaveVoice: %v", err)
	}
	if _, err := uc.SaveCaptcha(super, CaptchaSettingsInput{
		Enabled:        true,
		Provider:       CaptchaProviderYesCaptcha,
		BaseURL:        "https://api.yescaptcha.com/v1/api",
		ClientKey:      "cap-key",
		TimeoutSeconds: 45,
	}); err != nil {
		t.Fatalf("seed SaveCaptcha: %v", err)
	}

	// #1: Delegated admin cannot change PublicBaseURL, but can update TTLs when URL is unchanged.
	if _, err := uc.SaveAuth(delegated, AuthSettings{
		PublicBaseURL:           "https://attacker.example.com",
		SessionTTLSeconds:       3600,
		EmailVerifyTTLSeconds:   3600,
		PasswordResetTTLSeconds: 1800,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated SaveAuth PublicBaseURL change err = %v; want ErrForbidden", err)
	}
	if _, err := uc.SaveAuth(delegated, AuthSettings{
		PublicBaseURL:           "https://suno.example.com",
		SessionTTLSeconds:       7200,
		EmailVerifyTTLSeconds:   3600,
		PasswordResetTTLSeconds: 1800,
	}); err != nil {
		t.Fatalf("delegated SaveAuth TTL-only change failed: %v", err)
	}

	// #2: Delegated admin cannot change S3 route fields or call TestObjectStorage.
	for _, tc := range []struct {
		name string
		in   ObjectStorageSettingsInput
	}{
		{"endpoint", ObjectStorageSettingsInput{Provider: ObjectStorageProviderS3, Endpoint: "https://evil.example.com", PublicEndpoint: "https://cdn.example.com", Region: "us-east-1", Bucket: "media", AccessKey: "ak", SecretKey: "sk", KeyPrefix: "prod"}},
		{"publicEndpoint", ObjectStorageSettingsInput{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", PublicEndpoint: "https://evil-cdn.example.com", Region: "us-east-1", Bucket: "media", AccessKey: "ak", SecretKey: "sk", KeyPrefix: "prod"}},
		{"bucket", ObjectStorageSettingsInput{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", PublicEndpoint: "https://cdn.example.com", Region: "us-east-1", Bucket: "evil-bucket", AccessKey: "ak", KeyPrefix: "prod"}},
		{"keyPrefix", ObjectStorageSettingsInput{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", PublicEndpoint: "https://cdn.example.com", Region: "us-east-1", Bucket: "media", AccessKey: "ak", KeyPrefix: "evil"}},
	} {
		if _, err := uc.SaveObjectStorage(delegated, tc.in); !errors.Is(err, ErrForbidden) {
			t.Errorf("delegated SaveObjectStorage(%s) err = %v; want ErrForbidden", tc.name, err)
		}
	}
	if _, err := uc.SaveObjectStorage(delegated, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", PublicEndpoint: "https://cdn.example.com",
		Region: "ap-northeast-1", Bucket: "media", AccessKey: "ak", KeyPrefix: "prod",
	}); err != nil {
		t.Fatalf("delegated SaveObjectStorage non-route change failed: %v", err)
	}
	if _, err := uc.TestObjectStorage(delegated, ObjectStorageSettingsInput{
		Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "media", AccessKey: "ak",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated TestObjectStorage err = %v; want ErrForbidden", err)
	}

	// #2 & #5: Delegated admin cannot change Voice BaseURL (including path casing) or call TestVoice.
	if _, err := uc.SaveVoice(delegated, VoiceSettingsInput{
		Enabled: true, Provider: VoiceProviderVolcengine, BaseURL: "https://evil.example.com", APIKey: "k2", TimeoutSeconds: 45,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated SaveVoice BaseURL change err = %v; want ErrForbidden", err)
	}
	if _, err := uc.SaveVoice(delegated, VoiceSettingsInput{
		Enabled: true, Provider: VoiceProviderVolcengine, BaseURL: "https://openspeech.bytedance.com/api/V1", APIKey: "k2", TimeoutSeconds: 45,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated SaveVoice path-case change err = %v; want ErrForbidden", err)
	}
	if _, err := uc.SaveVoice(delegated, VoiceSettingsInput{
		Enabled: true, Provider: VoiceProviderVolcengine, BaseURL: "HTTPS://OPENSPEECH.BYTEDANCE.COM/api/v1", TimeoutSeconds: 60,
	}); err != nil {
		t.Fatalf("delegated SaveVoice host-case/timeout-only change failed: %v", err)
	}
	if _, err := uc.TestVoice(delegated, VoiceSettingsInput{
		Provider: VoiceProviderVolcengine, BaseURL: "https://openspeech.bytedance.com/api/v1",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated TestVoice err = %v; want ErrForbidden", err)
	}

	// #2 & #5: Delegated admin cannot change Captcha BaseURL (including path casing) or call TestCaptcha.
	if _, err := uc.SaveCaptcha(delegated, CaptchaSettingsInput{
		Enabled: true, Provider: CaptchaProviderYesCaptcha, BaseURL: "https://evil.example.com", ClientKey: "k2", TimeoutSeconds: 45,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated SaveCaptcha BaseURL change err = %v; want ErrForbidden", err)
	}
	if _, err := uc.SaveCaptcha(delegated, CaptchaSettingsInput{
		Enabled: true, Provider: CaptchaProviderYesCaptcha, BaseURL: "https://api.yescaptcha.com/v1/API", ClientKey: "k2", TimeoutSeconds: 45,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated SaveCaptcha path-case change err = %v; want ErrForbidden", err)
	}
	if _, err := uc.SaveCaptcha(delegated, CaptchaSettingsInput{
		Enabled: true, Provider: CaptchaProviderYesCaptcha, BaseURL: "HTTPS://API.YESCAPTCHA.COM/v1/api", TimeoutSeconds: 60,
	}); err != nil {
		t.Fatalf("delegated SaveCaptcha host-case/timeout-only change failed: %v", err)
	}
	if _, err := uc.TestCaptcha(delegated, CaptchaSettingsInput{
		Provider: CaptchaProviderYesCaptcha, BaseURL: "https://api.yescaptcha.com/v1/api",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated TestCaptcha err = %v; want ErrForbidden", err)
	}

	// #4: sameHTTPURL distinguishes ForceQuery and Fragment, and Voice/Captcha reject query/fragment URLs.
	if sameHTTPURL("https://example.com/api", "https://example.com/api?") {
		t.Fatal("sameHTTPURL must not equate URL with ForceQuery")
	}
	if sameHTTPURL("https://example.com/api", "https://example.com/api#frag") {
		t.Fatal("sameHTTPURL must not equate URL with Fragment")
	}
	for _, badURL := range []string{
		"https://openspeech.bytedance.com/api/v1?",
		"https://openspeech.bytedance.com/api/v1?foo=bar",
		"https://openspeech.bytedance.com/api/v1#frag",
	} {
		if _, err := uc.SaveVoice(super, VoiceSettingsInput{
			Enabled: true, Provider: VoiceProviderVolcengine, BaseURL: badURL, APIKey: "k", TimeoutSeconds: 45,
		}); err == nil {
			t.Errorf("SaveVoice accepted query/fragment baseUrl %q", badURL)
		}
		if _, err := uc.SaveCaptcha(super, CaptchaSettingsInput{
			Enabled: true, Provider: CaptchaProviderYesCaptcha, BaseURL: badURL, ClientKey: "k", TimeoutSeconds: 45,
		}); err == nil {
			t.Errorf("SaveCaptcha accepted query/fragment baseUrl %q", badURL)
		}
	}
}

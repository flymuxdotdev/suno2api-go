package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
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
	uc := NewSettingUsecase(repo, nil, box, nil, capProv, nil, nil, AuthOptions{})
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
	uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, AuthOptions{})
	ctx := superCtx()

	saved, err := uc.SaveObjectStorage(ctx, ObjectStorageSettingsInput{
		Enabled:      true,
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
	if !saved.Enabled || !saved.SecretKeySet || saved.Bucket != "suno-media" {
		t.Fatalf("unexpected saved object storage: %+v", saved)
	}
	if strings.Contains(string(repo.data[settingObjectStorage]), "super-s3-secret") {
		t.Fatal("secret key stored in plaintext!")
	}

	// TestObjectStorage with empty secretKey uses stored secret.
	res, err := uc.TestObjectStorage(ctx, ObjectStorageSettingsInput{
		Endpoint:     "https://s3.us-east-1.amazonaws.com",
		Bucket:       "suno-media",
		AccessKey:    "AKIA123",
		BucketLookup: "path",
	})
	if err != nil || !res.OK || !res.BucketExists || tester.lastSecret != "super-s3-secret" {
		t.Fatalf("TestObjectStorage = %+v (lastSecret=%q), err=%v", res, tester.lastSecret, err)
	}

	// LoadObjectStorageConfig decrypts live config when enabled.
	cfg, err := LoadObjectStorageConfig(ctx, repo, box)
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
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, tester, AuthOptions{})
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

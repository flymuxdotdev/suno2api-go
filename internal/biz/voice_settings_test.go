package biz

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
)

type stubVoiceClonerFactory struct {
	aacSupported bool
	pingErr      error
	speakBytes   []byte
	lastCfg      VoiceConfig
}

type stubVoiceClonerFromFactory struct {
	f *stubVoiceClonerFactory
}

func (c *stubVoiceClonerFromFactory) Speak(_ context.Context, _ VoiceSpeechInput) ([]byte, error) {
	return c.f.speakBytes, nil
}

func (c *stubVoiceClonerFromFactory) Ping(_ context.Context) error {
	return c.f.pingErr
}

func (f *stubVoiceClonerFactory) AACSupported() bool { return f.aacSupported }

func (f *stubVoiceClonerFactory) Build(cfg VoiceConfig) (VoiceCloner, error) {
	f.lastCfg = cfg
	return &stubVoiceClonerFromFactory{f: f}, nil
}

func TestVoiceSettingsLifecycleSecurityAndDynamicCloner(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("k", 32), "settings-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	factory := &stubVoiceClonerFactory{aacSupported: true, speakBytes: []byte("RIFFwav")}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, nil, factory, nil)
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingRead, PermSettingUpdate}},
	})

	// 1. Defaults when unsaved.
	def, err := uc.Voice(ctx)
	if err != nil {
		t.Fatalf("Voice: %v", err)
	}
	if def.Enabled || def.Provider != VoiceProviderVolcengine || def.TimeoutSeconds != defaultVoiceTimeoutSecs || def.APIKeySet || !def.AACSupported {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	// 2. Enabling without an API key fails.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true}); err == nil {
		t.Fatal("expected error when enabling voice without api_key")
	}

	// 3. Enabling when AAC is not supported fails.
	factory.aacSupported = false
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, APIKey: "secret-1"}); err == nil {
		t.Fatal("expected error when enabling voice without AAC support")
	}
	factory.aacSupported = true

	// 4. Non-https baseUrl is rejected.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, APIKey: "secret-1", BaseURL: "http://evil.example.com"}); err == nil {
		t.Fatal("expected error on non-https baseUrl")
	}

	// 5. Save valid config seals API key and enables DynamicVoiceCloner immediately.
	cloner := NewDynamicVoiceCloner(repo, box, factory)
	if enabled, err := cloner.Enabled(ctx); err != nil || enabled {
		t.Fatalf("cloner.Enabled before save = (%v, %v), want (false, nil)", enabled, err)
	}
	saved, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:        true,
		Provider:       "volcengine",
		APIKey:         "volc-secret-1",
		TimeoutSeconds: 45,
	})
	if err != nil {
		t.Fatalf("SaveVoice: %v", err)
	}
	if !saved.Enabled || !saved.APIKeySet || saved.TimeoutSeconds != 45 {
		t.Fatalf("saved = %+v", saved)
	}
	if enabled, err := cloner.Enabled(ctx); err != nil || !enabled {
		t.Fatalf("cloner.Enabled after save = (%v, %v), want (true, nil)", enabled, err)
	}
	wav, err := cloner.Speak(ctx, VoiceSpeechInput{Language: "zh", Text: "hello"})
	if err != nil || string(wav) != "RIFFwav" || factory.lastCfg.APIKey != "volc-secret-1" {
		t.Fatalf("cloner.Speak = %q, %v (cfg=%+v)", string(wav), err, factory.lastCfg)
	}

	// 6. Updating without re-entering API key preserves secret when target is unchanged.
	saved2, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:        true,
		Provider:       "volcengine",
		TimeoutSeconds: 90,
	})
	if err != nil || !saved2.APIKeySet || saved2.TimeoutSeconds != 90 {
		t.Fatalf("SaveVoice keep key = %+v, %v", saved2, err)
	}

	// 7. TestVoice reuses stored key when target unchanged and reports Ping outcome.
	res, err := uc.TestVoice(ctx, VoiceSettingsInput{Provider: "volcengine", TimeoutSeconds: 30})
	if err != nil || !res.OK || factory.lastCfg.APIKey != "volc-secret-1" {
		t.Fatalf("TestVoice = %+v, %v (cfg=%+v)", res, err, factory.lastCfg)
	}

	factory.pingErr = ErrVoiceClonerRejected
	resFail, err := uc.TestVoice(ctx, VoiceSettingsInput{Provider: "volcengine"})
	if err != nil || resFail.OK || resFail.Error == "" {
		t.Fatalf("TestVoice rejected = %+v, %v", resFail, err)
	}
	factory.pingErr = nil

	// 8. Changing baseUrl without a new key clears the stored secret (prevents secret exfiltration).
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:  true,
		Provider: "volcengine",
		BaseURL:  "https://other.example.com",
	}); err == nil {
		t.Fatal("expected SaveVoice changing baseUrl with enabled=true and empty apiKey to fail")
	}
	cleared, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:  false,
		Provider: "volcengine",
		BaseURL:  "https://other.example.com",
	})
	if err != nil || cleared.APIKeySet {
		t.Fatalf("SaveVoice changing baseUrl with enabled=false = %+v, %v; want apiKeySet=false", cleared, err)
	}

	// 9. TestVoice refuses empty key if target changed.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:  true,
		Provider: "volcengine",
		BaseURL:  "https://openspeech.bytedance.com",
		APIKey:   "fresh-key",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.TestVoice(ctx, VoiceSettingsInput{
		Provider: "volcengine",
		BaseURL:  "https://evil.example.com",
	}); err == nil {
		t.Fatal("expected TestVoice with changed baseUrl and empty key to fail")
	}

	// 10. DynamicVoiceCloner returns ErrVoiceClonerDisabled when disabled.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: false, Provider: "volcengine", BaseURL: "https://openspeech.bytedance.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cloner.Speak(ctx, VoiceSpeechInput{}); !errors.Is(err, ErrVoiceClonerDisabled) {
		t.Fatalf("Speak when disabled = %v, want ErrVoiceClonerDisabled", err)
	}
}

func TestValidateAuthSettings(t *testing.T) {
	// Defaults applied for zero fields.
	got, err := ValidateAuthSettings(AuthSettings{RegistrationEnabled: true})
	if err != nil {
		t.Fatalf("ValidateAuthSettings defaults: %v", err)
	}
	if got.PublicBaseURL != DefaultPublicBaseURL ||
		got.SessionTTLSeconds != DefaultSessionTTLSeconds ||
		got.EmailVerifyTTLSeconds != DefaultEmailVerifyTTLSeconds ||
		got.PasswordResetTTLSeconds != DefaultPasswordResetTTLSeconds {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	// Trailing slash trimmed.
	got, err = ValidateAuthSettings(AuthSettings{PublicBaseURL: "https://suno.example.com/", EnableDocs: true})
	if err != nil || got.PublicBaseURL != "https://suno.example.com" || !got.EnableDocs {
		t.Fatalf("got = %+v, %v", got, err)
	}

	// Invalid public base URLs rejected.
	for _, bad := range []string{
		"ftp://suno.example.com",
		"https://suno.example.com/subpath",
		"https://user:pass@suno.example.com",
		"https://suno.example.com?a=1",
		"not-a-url",
	} {
		if _, err := ValidateAuthSettings(AuthSettings{PublicBaseURL: bad}); err == nil {
			t.Errorf("ValidateAuthSettings(%q) succeeded, want error", bad)
		}
	}

	// Out-of-bounds TTLs rejected.
	if _, err := ValidateAuthSettings(AuthSettings{SessionTTLSeconds: 60}); err == nil {
		t.Error("expected error for too-short session TTL")
	}
	if _, err := ValidateAuthSettings(AuthSettings{EmailVerifyTTLSeconds: 9999999}); err == nil {
		t.Error("expected error for too-long email verify TTL")
	}
	if _, err := ValidateAuthSettings(AuthSettings{PasswordResetTTLSeconds: 60}); err == nil {
		t.Error("expected error for too-short password reset TTL")
	}
}

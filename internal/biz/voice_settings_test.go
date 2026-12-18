package biz

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type stubVoiceClonerFactory struct {
	aacSupported      bool
	pingErr           error
	speakBytes        []byte
	lastCfg           VoiceConfig
	siliconflowModels []string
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

// The two real providers, with the models and languages they clone in;
// siliconflowModels stands in for a provider that offers several.
func (f *stubVoiceClonerFactory) Providers() []VoiceProviderInfo {
	models := f.siliconflowModels
	if len(models) == 0 {
		models = []string{"FunAudioLLM/CosyVoice2-0.5B"}
	}
	return []VoiceProviderInfo{
		{ID: VoiceProviderVolcengine, Languages: []string{"zh", "en", "ja", "es", "pt", "de", "fr", "ko"}},
		{ID: VoiceProviderSiliconFlow, Models: models, Languages: []string{"zh", "en"}},
		{ID: VoiceProviderOpenAICompatible, Languages: []string{"*"}, CustomModel: true, OptionalAPIKey: true, RequiresBaseURL: true},
	}
}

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
	ctx := superCtx()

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

// A provider is one of the listed ones, with one of its models; the
// endpoint and model default to the provider's own.
func TestValidateVoiceInputProviders(t *testing.T) {
	cases := []struct {
		name    string
		in      VoiceSettingsInput
		wantErr string
	}{
		{"no provider is Volcengine", VoiceSettingsInput{Enabled: true, APIKey: "k"}, ""},
		{"SiliconFlow with its model", VoiceSettingsInput{Enabled: true, APIKey: "k", Provider: "siliconflow", Model: "FunAudioLLM/CosyVoice2-0.5B"}, ""},
		{"SiliconFlow without a model", VoiceSettingsInput{Enabled: true, APIKey: "k", Provider: " SiliconFlow "}, ""},
		{"an unknown provider", VoiceSettingsInput{Enabled: true, APIKey: "k", Provider: "elevenlabs"}, "provider must be one of"},
		{"a model of another provider", VoiceSettingsInput{Enabled: true, APIKey: "k", Provider: "siliconflow", Model: "eleven_v3"}, "model must be one of"},
		{"a model on a provider with one", VoiceSettingsInput{Enabled: true, APIKey: "k", Provider: "volcengine", Model: "FunAudioLLM/CosyVoice2-0.5B"}, "takes no model setting"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providers := VoiceProviderInfos(&stubVoiceClonerFactory{})
			provider, _, model, _, err := validateVoiceInput(providers, tc.in, false, true)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("validateVoiceInput = (%q, %q, %v), want an error mentioning %q", provider, model, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateVoiceInput: %v", err)
			}
			// The config carries the settled model; an empty base URL is
			// the provider's own default, which only the cloner knows.
			cfg := buildVoiceConfig(provider, "", providers[provider].settleModel(model), "k", 0)
			if wantModel := providers[provider].settleModel(model); cfg.Model != wantModel {
				t.Fatalf("config model = %q; want %q", cfg.Model, wantModel)
			}
			if !providers[provider].Supports("zh") {
				t.Fatalf("%s does not support zh according to its descriptor", provider)
			}
		})
	}
}

// The stored model is kept across saves, settles to the provider's default,
// and comes back to the console as the model in effect.
func TestSaveVoiceModelRoundTrip(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("k", 32), "settings-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	factory := &stubVoiceClonerFactory{aacSupported: true, speakBytes: []byte("RIFFwav")}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, nil, factory, nil)
	ctx := superCtx()

	saved, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "siliconflow", APIKey: "sf-secret"})
	if err != nil {
		t.Fatalf("SaveVoice: %v", err)
	}
	if saved.Model != "FunAudioLLM/CosyVoice2-0.5B" {
		t.Fatalf("saved model = %q; want the provider's default", saved.Model)
	}
	cloner := NewDynamicVoiceCloner(repo, box, factory)
	if _, err := cloner.Speak(ctx, VoiceSpeechInput{Language: "zh", Text: "hello"}); err != nil {
		t.Fatalf("Speak: %v", err)
	}
	// An empty base URL means the provider's default, which the cloner
	// applies itself.
	if cfg := factory.lastCfg; cfg.Provider != "siliconflow" || cfg.Model != "FunAudioLLM/CosyVoice2-0.5B" ||
		cfg.BaseURL != "" || cfg.APIKey != "sf-secret" {
		t.Fatalf("the cloner was built from %+v", cfg)
	}

	// Switching the provider without a new key is refused while enabled,
	// so the stored key is never sent to a new target.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "volcengine"}); err == nil {
		t.Fatal("changing the provider with the stored key succeeded; want it refused")
	}
	view, err := uc.Voice(ctx)
	if err != nil || view.Provider != "siliconflow" || view.Model != "FunAudioLLM/CosyVoice2-0.5B" {
		t.Fatalf("Voice = %+v, %v", view, err)
	}
	if len(view.Providers) != 3 || view.Providers[0].ID != "openai_compatible" || view.Providers[1].ID != "siliconflow" || view.Providers[2].ID != "volcengine" ||
		len(view.Providers[2].Languages) != 8 {
		t.Fatalf("providers = %+v; want all three, in identifier order, with their languages", view.Providers)
	}
}

// A provider with several models keeps the one the settings name across
// saves, and the cloner is built with it.
func TestSaveVoiceSecondModelRoundTrip(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("k", 32), "settings-test")
	if err != nil {
		t.Fatal(err)
	}
	factory := &stubVoiceClonerFactory{
		aacSupported:      true,
		speakBytes:        []byte("RIFFwav"),
		siliconflowModels: []string{"FunAudioLLM/CosyVoice2-0.5B", "fnlp/MOSS-TTSD-v0.5"},
	}
	uc := NewSettingUsecase(newMemSettingRepo(), nil, box, nil, nil, nil, nil, factory, nil)
	ctx := superCtx()

	saved, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "siliconflow", APIKey: "sf-secret", Model: "fnlp/MOSS-TTSD-v0.5"})
	if err != nil || saved.Model != "fnlp/MOSS-TTSD-v0.5" {
		t.Fatalf("SaveVoice = %+v, %v; want the named model kept", saved, err)
	}
	// Saving another field without naming the model keeps it.
	saved2, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "siliconflow", TimeoutSeconds: 90})
	if err != nil || saved2.Model != "fnlp/MOSS-TTSD-v0.5" {
		t.Fatalf("SaveVoice kept model = %q, %v; want fnlp/MOSS-TTSD-v0.5", saved2.Model, err)
	}
	// Naming the default explicitly settles to it; a model of another
	// provider is refused.
	saved3, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "siliconflow", Model: "FunAudioLLM/CosyVoice2-0.5B"})
	if err != nil || saved3.Model != "FunAudioLLM/CosyVoice2-0.5B" {
		t.Fatalf("SaveVoice default model = %q, %v", saved3.Model, err)
	}
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{Enabled: true, Provider: "siliconflow", Model: "eleven_v3"}); err == nil || !strings.Contains(err.Error(), "model must be one of") {
		t.Fatalf("SaveVoice with a foreign model = %v, want it refused naming the choices", err)
	}
	cloner := NewDynamicVoiceCloner(uc.settings, box, factory)
	if _, err := cloner.Speak(ctx, VoiceSpeechInput{Language: "zh", Text: "hello"}); err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if factory.lastCfg.Model != "FunAudioLLM/CosyVoice2-0.5B" {
		t.Fatalf("the cloner was built with model %q", factory.lastCfg.Model)
	}
}

func TestOpenAICompatibleVoiceSettings(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("k", 32), "settings-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	factory := &stubVoiceClonerFactory{aacSupported: true, speakBytes: []byte("RIFFwav")}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, nil, factory, nil)
	ctx := superCtx()

	// Requires baseUrl when enabled.
	if _, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:  true,
		Provider: VoiceProviderOpenAICompatible,
	}); err == nil || !strings.Contains(err.Error(), "baseUrl is required") {
		t.Fatalf("SaveVoice without baseUrl = %v; want baseUrl required error", err)
	}

	// Allows HTTP localhost / private IP, arbitrary custom model, and empty API key.
	saved, err := uc.SaveVoice(ctx, VoiceSettingsInput{
		Enabled:        true,
		Provider:       VoiceProviderOpenAICompatible,
		BaseURL:        "http://127.0.0.1:8080/v1/",
		Model:          "IndexTeam/IndexTTS-2",
		TimeoutSeconds: 45,
	})
	if err != nil {
		t.Fatalf("SaveVoice(openai_compatible): %v", err)
	}
	if !saved.Enabled || saved.APIKeySet || saved.BaseURL != "http://127.0.0.1:8080/v1" || saved.Model != "IndexTeam/IndexTTS-2" {
		t.Fatalf("saved = %+v", saved)
	}

	cloner := NewDynamicVoiceCloner(repo, box, factory)
	if enabled, err := cloner.Enabled(ctx); err != nil || !enabled {
		t.Fatalf("cloner.Enabled = (%v, %v); want (true, nil)", enabled, err)
	}
	if ok, err := cloner.Supports(ctx, "ja"); err != nil || !ok {
		t.Fatalf("cloner.Supports(ja) = (%v, %v); want (true, nil)", ok, err)
	}
	if wav, err := cloner.Speak(ctx, VoiceSpeechInput{Language: "ja", Text: "hi"}); err != nil || string(wav) != "RIFFwav" {
		t.Fatalf("cloner.Speak = (%q, %v)", string(wav), err)
	}
	if factory.lastCfg.BaseURL != "http://127.0.0.1:8080/v1" || factory.lastCfg.Model != "IndexTeam/IndexTTS-2" || factory.lastCfg.APIKey != "" {
		t.Fatalf("factory.lastCfg = %+v", factory.lastCfg)
	}

	// TestVoice works against another local HTTP URL without API key.
	res, err := uc.TestVoice(ctx, VoiceSettingsInput{
		Provider: VoiceProviderOpenAICompatible,
		BaseURL:  "http://192.168.1.50:9880/v1/audio/speech",
		Model:    "my-model",
	})
	if err != nil || !res.OK {
		t.Fatalf("TestVoice = %+v, %v; want OK", res, err)
	}
}

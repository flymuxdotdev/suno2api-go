package biz

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingVoice                  = "voice"
	VoiceProviderVolcengine       = "volcengine"
	VoiceProviderSiliconFlow      = "siliconflow"
	VoiceProviderOpenAICompatible = "openai_compatible"

	defaultVoiceTimeoutSecs = 60
	minVoiceTimeoutSecs     = 5
	maxVoiceTimeoutSecs     = 300
)

// VoiceProviderInfo describes a cloning provider the server can build:
// its identifier as stored in the settings, the models it clones with,
// and the languages (zh, en, ...) it clones in. A provider with a single
// model lists that one, and a settings value naming none settles to it.
type VoiceProviderInfo struct {
	ID              string
	Models          []string
	Languages       []string
	CustomModel     bool
	OptionalAPIKey  bool
	RequiresBaseURL bool
}

// Supports reports whether the provider clones voices in language.
func (p VoiceProviderInfo) Supports(language string) bool {
	if slices.Contains(p.Languages, "*") {
		return true
	}
	return slices.Contains(p.Languages, strings.ToLower(strings.TrimSpace(language)))
}

// VoiceProviderInfos is the providers the configured factory can build,
// by identifier.
func VoiceProviderInfos(f VoiceClonerFactory) map[string]VoiceProviderInfo {
	out := map[string]VoiceProviderInfo{}
	if f != nil {
		for _, p := range f.Providers() {
			out[strings.ToLower(strings.TrimSpace(p.ID))] = p
		}
	}
	return out
}

// defaultModel is the model a provider clones with when the settings name
// none: its first.
func (p VoiceProviderInfo) defaultModel() string {
	if len(p.Models) > 0 {
		return p.Models[0]
	}
	return ""
}

// settleModel is the model a provider clones with given the settings'
// choice: that one when it is among the provider's, else its default.
// Providers with CustomModel keep any operator-supplied model name.
func (p VoiceProviderInfo) settleModel(model string) string {
	model = strings.TrimSpace(model)
	if p.CustomModel {
		return model
	}
	if slices.Contains(p.Models, model) {
		return model
	}
	return p.defaultModel()
}

var (
	// ErrVoiceProviderUnauthorized reports that the configured voice provider
	// rejected the API key during a connectivity test.
	ErrVoiceProviderUnauthorized = errors.New("voice provider unauthorized")
	// ErrVoiceProviderResourceNotGranted reports that the API key is valid but
	// lacks the required voice cloning resource grant in the provider console.
	ErrVoiceProviderResourceNotGranted = errors.New("voice provider resource not granted")
	// ErrVoiceProviderAccountUnavailable reports that the provider knows the
	// key but will not serve the account (suspended, banned, in arrears).
	ErrVoiceProviderAccountUnavailable = errors.New("voice provider account unavailable")
)

// VoiceConfig is the decrypted runtime configuration passed to VoiceClonerFactory.
type VoiceConfig struct {
	Provider string
	BaseURL  string
	APIKey   string
	// Model is the provider's cloning model; empty for a provider with one.
	Model   string
	Timeout time.Duration
}

// VoiceSettings is the non-secret view returned to the admin console.
type VoiceSettings struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	APIKeySet      bool
	Model          string
	TimeoutSeconds int32
	AACSupported   bool
	// Providers the server can build, with their models and languages.
	Providers []VoiceProviderInfo
}

// VoiceSettingsInput is the operator update/test payload.
type VoiceSettingsInput struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	APIKey         string
	Model          string
	TimeoutSeconds int32
}

// VoiceTestResult reports the outcome of testing a voice cloning provider.
type VoiceTestResult struct {
	OK        bool
	Provider  string
	LatencyMs int64
	Error     string
}

type storedVoiceSettings struct {
	Enabled        bool   `json:"enabled"`
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url,omitempty"`
	APIKeyBox      string `json:"api_key_box,omitempty"`
	Model          string `json:"model,omitempty"`
	TimeoutSeconds int32  `json:"timeout_seconds"`
}

// VoiceClonerFactory builds a VoiceCloner for a given runtime VoiceConfig and
// reports whether the binary was built with AAC decoding (-tags aacfdk).
type VoiceClonerFactory interface {
	Build(cfg VoiceConfig) (VoiceCloner, error)
	AACSupported() bool
	// Providers are the providers Build can make, with their models.
	Providers() []VoiceProviderInfo
}

// DynamicVoiceCloner reads live VoiceSettings from SettingRepo on every call so
// changes made in the admin console take effect across all replicas without
// restarting.
type DynamicVoiceCloner struct {
	settings SettingRepo
	box      *secure.Box
	factory  VoiceClonerFactory
}

// NewDynamicVoiceCloner constructs a live-reloading VoiceCloner backed by SettingRepo.
func NewDynamicVoiceCloner(settings SettingRepo, box *secure.Box, factory VoiceClonerFactory) *DynamicVoiceCloner {
	return &DynamicVoiceCloner{settings: settings, box: box, factory: factory}
}

func voiceProviderConfigured(info VoiceProviderInfo, stored storedVoiceSettings) bool {
	if !stored.Enabled {
		return false
	}
	if !info.OptionalAPIKey && stored.APIKeyBox == "" {
		return false
	}
	if info.RequiresBaseURL && strings.TrimSpace(stored.BaseURL) == "" {
		return false
	}
	return true
}

// Enabled reports whether voice rebuilding is currently enabled, configured
// with the required endpoint/key, and supported by this binary's audio decoders.
func (c *DynamicVoiceCloner) Enabled(ctx context.Context) (bool, error) {
	if c == nil || c.settings == nil || c.factory == nil || !c.factory.AACSupported() {
		return false, nil
	}
	stored, err := loadStoredVoice(ctx, c.settings)
	if err != nil {
		return false, err
	}
	info := VoiceProviderInfos(c.factory)[strings.ToLower(strings.TrimSpace(stored.Provider))]
	return voiceProviderConfigured(info, stored), nil
}

func (c *DynamicVoiceCloner) resolve(ctx context.Context) (VoiceCloner, error) {
	if c == nil || c.settings == nil || c.factory == nil || !c.factory.AACSupported() {
		return nil, ErrVoiceClonerDisabled
	}
	stored, err := loadStoredVoice(ctx, c.settings)
	if err != nil {
		return nil, err
	}
	info := VoiceProviderInfos(c.factory)[strings.ToLower(strings.TrimSpace(stored.Provider))]
	if !voiceProviderConfigured(info, stored) {
		return nil, ErrVoiceClonerDisabled
	}
	var key string
	if stored.APIKeyBox != "" {
		if c.box == nil {
			return nil, errors.New("voice: secret box is not configured")
		}
		key, err = c.box.Open(stored.APIKeyBox)
		if err != nil {
			return nil, fmt.Errorf("voice: unseal api key: %w", err)
		}
	}
	cfg := buildVoiceConfig(stored.Provider, stored.BaseURL, info.settleModel(stored.Model), key, stored.TimeoutSeconds)
	return c.factory.Build(cfg)
}

func (c *DynamicVoiceCloner) Speak(ctx context.Context, in VoiceSpeechInput) ([]byte, error) {
	cloner, err := c.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return cloner.Speak(ctx, in)
}

func (c *DynamicVoiceCloner) Ping(ctx context.Context) error {
	cloner, err := c.resolve(ctx)
	if err != nil {
		return err
	}
	return cloner.Ping(ctx)
}

// Supports is what the configured provider takes. With none configured,
// nothing does: there is no cloner to rebuild with.
// Supports reports whether the configured provider clones voices in
// language. It reads the settings only, so no key is unsealed. A settings
// store that cannot be read is an error, not a "no": a rebuild that took
// it for one would give up on a voice the provider can in fact take.
func (c *DynamicVoiceCloner) Supports(ctx context.Context, language string) (bool, error) {
	if c == nil || c.factory == nil {
		return false, ErrVoiceClonerDisabled
	}
	stored, err := loadStoredVoice(ctx, c.settings)
	if err != nil {
		return false, err
	}
	if !stored.Enabled {
		return false, ErrVoiceClonerDisabled
	}
	info, ok := VoiceProviderInfos(c.factory)[strings.ToLower(strings.TrimSpace(stored.Provider))]
	if !ok {
		return false, fmt.Errorf("voice provider %q is not supported", stored.Provider)
	}
	if !voiceProviderConfigured(info, stored) {
		return false, ErrVoiceClonerDisabled
	}
	return info.Supports(language), nil
}

func loadStoredVoice(ctx context.Context, repo SettingRepo) (storedVoiceSettings, error) {
	if repo == nil {
		return storedVoiceSettings{
			Provider:       VoiceProviderVolcengine,
			TimeoutSeconds: defaultVoiceTimeoutSecs,
		}, nil
	}
	var s storedVoiceSettings
	ok, err := repo.Load(ctx, settingVoice, &s)
	if err != nil {
		return storedVoiceSettings{}, err
	}
	if !ok {
		return storedVoiceSettings{
			Provider:       VoiceProviderVolcengine,
			TimeoutSeconds: defaultVoiceTimeoutSecs,
		}, nil
	}
	if s.Provider == "" {
		s.Provider = VoiceProviderVolcengine
	}
	if s.TimeoutSeconds <= 0 {
		s.TimeoutSeconds = defaultVoiceTimeoutSecs
	}
	return s, nil
}

// buildVoiceConfig is the runtime configuration of a provider. An empty
// base URL or model is left for the cloner to default.
func buildVoiceConfig(provider, baseURL, model, apiKey string, timeoutSecs int32) VoiceConfig {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = VoiceProviderVolcengine
	}
	if timeoutSecs <= 0 {
		timeoutSecs = defaultVoiceTimeoutSecs
	}
	return VoiceConfig{
		Provider: p,
		BaseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:   strings.TrimSpace(apiKey),
		Model:    strings.TrimSpace(model),
		Timeout:  time.Duration(timeoutSecs) * time.Second,
	}
}

func validateVoiceInput(providers map[string]VoiceProviderInfo, in VoiceSettingsInput, hasStoredKey, aacSupported bool) (provider, baseURL, model string, timeout int32, err error) {
	provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if provider == "" {
		provider = VoiceProviderVolcengine
	}
	info, ok := providers[provider]
	if !ok {
		return "", "", "", 0, Invalid("provider must be one of " + strings.Join(slices.Sorted(maps.Keys(providers)), ", "))
	}
	baseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if baseURL != "" {
		u, uerr := url.Parse(baseURL)
		schemeOK := u != nil && strings.EqualFold(u.Scheme, "https")
		if provider == VoiceProviderOpenAICompatible && u != nil && strings.EqualFold(u.Scheme, "http") {
			schemeOK = true
		}
		if uerr != nil || u.Host == "" || !schemeOK || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(baseURL, "?#") {
			if provider == VoiceProviderOpenAICompatible {
				return "", "", "", 0, Invalid("baseUrl must be a valid http or https URL without query or fragment")
			}
			return "", "", "", 0, Invalid("baseUrl must be a valid https URL without query or fragment")
		}
	}
	model = strings.TrimSpace(in.Model)
	if !info.CustomModel && model != "" && !slices.Contains(info.Models, model) {
		if len(info.Models) == 0 {
			return "", "", "", 0, Invalid("model: " + provider + " takes no model setting")
		}
		return "", "", "", 0, Invalid("model must be one of " + strings.Join(info.Models, ", "))
	}
	timeout = in.TimeoutSeconds
	if timeout == 0 {
		timeout = defaultVoiceTimeoutSecs
	}
	if timeout < minVoiceTimeoutSecs || timeout > maxVoiceTimeoutSecs {
		return "", "", "", 0, Invalid(fmt.Sprintf("timeoutSeconds must be between %d and %d", minVoiceTimeoutSecs, maxVoiceTimeoutSecs))
	}
	if in.Enabled {
		if !aacSupported {
			return "", "", "", 0, Invalid("voice cloning requires a server built with AAC decoding (-tags aacfdk)")
		}
		if info.RequiresBaseURL && baseURL == "" {
			return "", "", "", 0, Invalid("baseUrl is required for " + provider)
		}
		if !info.OptionalAPIKey && strings.TrimSpace(in.APIKey) == "" && !hasStoredKey {
			return "", "", "", 0, Invalid("apiKey is required when voice cloning is enabled")
		}
	}
	return provider, baseURL, model, timeout, nil
}

// voiceProviders is what the configured factory can build.
func (uc *SettingUsecase) voiceProviders() map[string]VoiceProviderInfo {
	return VoiceProviderInfos(uc.voiceFactory)
}

func (uc *SettingUsecase) aacSupported() bool {
	return uc.voiceFactory != nil && uc.voiceFactory.AACSupported()
}

// Voice returns the non-secret voice cloning settings.
func (uc *SettingUsecase) Voice(ctx context.Context) (VoiceSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return VoiceSettings{}, err
	}
	s, err := loadStoredVoice(ctx, uc.settings)
	if err != nil {
		return VoiceSettings{}, err
	}
	providers := uc.voiceProviders()
	return VoiceSettings{
		Enabled:        s.Enabled,
		Provider:       s.Provider,
		BaseURL:        s.BaseURL,
		APIKeySet:      s.APIKeyBox != "",
		Model:          providers[strings.ToLower(strings.TrimSpace(s.Provider))].settleModel(s.Model),
		TimeoutSeconds: s.TimeoutSeconds,
		AACSupported:   uc.aacSupported(),
		Providers:      providerList(providers),
	}, nil
}

// SaveVoice validates and stores the voice cloning settings, keeping the stored
// encrypted API key when APIKey is empty and provider/baseURL did not change.
func (uc *SettingUsecase) SaveVoice(ctx context.Context, in VoiceSettingsInput) (VoiceSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return VoiceSettings{}, err
	}
	existing, err := loadStoredVoice(ctx, uc.settings)
	if err != nil {
		return VoiceSettings{}, err
	}
	inProvider := strings.ToLower(strings.TrimSpace(in.Provider))
	if inProvider == "" {
		inProvider = VoiceProviderVolcengine
	}
	inBaseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	routeChanged := inProvider != strings.ToLower(strings.TrimSpace(existing.Provider)) ||
		!sameHTTPURL(inBaseURL, existing.BaseURL)
	targetChanged := existing.APIKeyBox != "" && routeChanged
	canReuseKey := existing.APIKeyBox != "" && !targetChanged
	providers := uc.voiceProviders()
	provider, baseURL, model, timeout, err := validateVoiceInput(providers, in, canReuseKey, uc.aacSupported())
	if err != nil {
		return VoiceSettings{}, err
	}
	// A save that names no model keeps the stored one for fixed-list providers,
	// unless the provider changed: then the provider's default. Providers with
	// free-form custom models honour whatever value the operator submitted.
	if !providers[provider].CustomModel && model == "" && provider == strings.ToLower(strings.TrimSpace(existing.Provider)) {
		model = existing.Model
	}
	model = providers[provider].settleModel(model)
	if (provider != strings.ToLower(strings.TrimSpace(existing.Provider)) ||
		!sameHTTPURL(baseURL, existing.BaseURL)) && !p.Access.IsSuper {
		return VoiceSettings{}, ErrForbidden
	}
	keyBox := existing.APIKeyBox
	if targetChanged {
		keyBox = ""
	}
	if k := strings.TrimSpace(in.APIKey); k != "" {
		keyBox = uc.box.Seal(k)
	}
	next := storedVoiceSettings{
		Enabled:        in.Enabled,
		Provider:       provider,
		BaseURL:        baseURL,
		APIKeyBox:      keyBox,
		Model:          model,
		TimeoutSeconds: timeout,
	}
	if err := uc.settings.Save(ctx, settingVoice, next); err != nil {
		return VoiceSettings{}, err
	}
	return VoiceSettings{
		Enabled:        next.Enabled,
		Provider:       next.Provider,
		BaseURL:        next.BaseURL,
		APIKeySet:      next.APIKeyBox != "",
		Model:          next.Model,
		TimeoutSeconds: next.TimeoutSeconds,
		AACSupported:   uc.aacSupported(),
		Providers:      providerList(providers),
	}, nil
}

// providerList is the providers in identifier order, models kept as the
// factory lists them.
func providerList(providers map[string]VoiceProviderInfo) []VoiceProviderInfo {
	out := make([]VoiceProviderInfo, 0, len(providers))
	for _, id := range slices.Sorted(maps.Keys(providers)) {
		out = append(out, providers[id])
	}
	return out
}

// TestVoice checks connectivity and credentials against the configured voice
// cloning provider. When APIKey is empty, the previously stored key is unsealed
// and tested (unless provider or base URL changed).
func (uc *SettingUsecase) TestVoice(ctx context.Context, in VoiceSettingsInput) (VoiceTestResult, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return VoiceTestResult{}, err
	}
	if !p.Access.IsSuper {
		return VoiceTestResult{}, ErrForbidden
	}
	existing, err := loadStoredVoice(ctx, uc.settings)
	if err != nil {
		return VoiceTestResult{}, err
	}
	inProvider := strings.ToLower(strings.TrimSpace(in.Provider))
	if inProvider == "" {
		inProvider = VoiceProviderVolcengine
	}
	// Judged as SaveVoice does, so a test sends the stored key exactly when
	// a save would keep it.
	targetChanged := existing.APIKeyBox != "" && (inProvider != strings.ToLower(strings.TrimSpace(existing.Provider)) ||
		!sameHTTPURL(strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"), existing.BaseURL))
	inForCheck := in
	inForCheck.Enabled = true
	// Connectivity tests check provider credentials even if AAC decoding is checked on save.
	providers := uc.voiceProviders()
	provider, baseURL, model, timeout, err := validateVoiceInput(providers, inForCheck, existing.APIKeyBox != "" && !targetChanged, true)
	if err != nil {
		return VoiceTestResult{}, err
	}
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		if targetChanged {
			if !providers[provider].OptionalAPIKey {
				return VoiceTestResult{}, Invalid("apiKey: must be re-entered when changing provider or base URL")
			}
		} else if existing.APIKeyBox != "" {
			apiKey, err = uc.box.Open(existing.APIKeyBox)
			if err != nil {
				return VoiceTestResult{}, Invalid("stored apiKey could not be decrypted; please re-enter it")
			}
		}
	}
	if uc.voiceFactory == nil {
		return VoiceTestResult{OK: false, Provider: provider, Error: "voice provider not wired"}, nil
	}
	cfg := buildVoiceConfig(provider, baseURL, providers[provider].settleModel(model), apiKey, timeout)
	cloner, err := uc.voiceFactory.Build(cfg)
	if err != nil {
		return VoiceTestResult{OK: false, Provider: provider, Error: sanitizeVoiceTestError(err)}, nil
	}
	start := time.Now()
	perr := cloner.Ping(ctx)
	latency := time.Since(start).Milliseconds()
	if perr != nil {
		log.Warn("voice provider test failed", "provider", provider, "err", perr)
		return VoiceTestResult{
			OK:        false,
			Provider:  provider,
			LatencyMs: latency,
			Error:     sanitizeVoiceTestError(perr),
		}, nil
	}
	return VoiceTestResult{
		OK:        true,
		Provider:  provider,
		LatencyMs: latency,
	}, nil
}

func sanitizeVoiceTestError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrVoiceProviderUnauthorized) {
		return "voice provider rejected API key"
	}
	if errors.Is(err, ErrVoiceProviderResourceNotGranted) {
		return "voice cloning resource is not enabled for this API key"
	}
	if errors.Is(err, ErrVoiceProviderAccountUnavailable) {
		return "voice provider account is suspended or otherwise not served"
	}
	if errors.Is(err, ErrVoiceClonerRejected) {
		return "voice provider rejected credentials or request"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "voice provider request timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "voice provider request canceled"
	}
	return "failed to reach voice provider"
}

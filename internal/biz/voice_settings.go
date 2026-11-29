package biz

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingVoice             = "voice"
	VoiceProviderVolcengine  = "volcengine"
	defaultVoiceTimeoutSecs  = 60
	minVoiceTimeoutSecs      = 5
	maxVoiceTimeoutSecs      = 300
	volcengineDefaultBaseURL = "https://openspeech.bytedance.com"
)

var (
	// ErrVoiceProviderUnauthorized reports that the configured voice provider
	// rejected the API key during a connectivity test.
	ErrVoiceProviderUnauthorized = errors.New("voice provider unauthorized")
	// ErrVoiceProviderResourceNotGranted reports that the API key is valid but
	// lacks the required voice cloning resource grant in the provider console.
	ErrVoiceProviderResourceNotGranted = errors.New("voice provider resource not granted")
)

// VoiceConfig is the decrypted runtime configuration passed to VoiceClonerFactory.
type VoiceConfig struct {
	Provider string
	BaseURL  string
	APIKey   string
	Timeout  time.Duration
}

// VoiceSettings is the non-secret view returned to the admin console.
type VoiceSettings struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	APIKeySet      bool
	TimeoutSeconds int32
	AACSupported   bool
}

// VoiceSettingsInput is the operator update/test payload.
type VoiceSettingsInput struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	APIKey         string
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
	TimeoutSeconds int32  `json:"timeout_seconds"`
}

// VoiceClonerFactory builds a VoiceCloner for a given runtime VoiceConfig and
// reports whether the binary was built with AAC decoding (-tags aacfdk).
type VoiceClonerFactory interface {
	Build(cfg VoiceConfig) (VoiceCloner, error)
	AACSupported() bool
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

// Enabled reports whether voice cloning is currently enabled, configured with an
// API key, and supported by this binary's audio decoders.
func (c *DynamicVoiceCloner) Enabled(ctx context.Context) (bool, error) {
	if c == nil || c.settings == nil || c.factory == nil || !c.factory.AACSupported() {
		return false, nil
	}
	stored, err := loadStoredVoice(ctx, c.settings)
	if err != nil {
		return false, err
	}
	return stored.Enabled && stored.APIKeyBox != "", nil
}

func (c *DynamicVoiceCloner) resolve(ctx context.Context) (VoiceCloner, error) {
	if c == nil || c.settings == nil || c.factory == nil || !c.factory.AACSupported() {
		return nil, ErrVoiceClonerDisabled
	}
	stored, err := loadStoredVoice(ctx, c.settings)
	if err != nil {
		return nil, err
	}
	if !stored.Enabled || stored.APIKeyBox == "" {
		return nil, ErrVoiceClonerDisabled
	}
	if c.box == nil {
		return nil, errors.New("voice: secret box is not configured")
	}
	key, err := c.box.Open(stored.APIKeyBox)
	if err != nil {
		return nil, fmt.Errorf("voice: unseal api key: %w", err)
	}
	cfg := buildVoiceConfig(stored.Provider, stored.BaseURL, key, stored.TimeoutSeconds)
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

func buildVoiceConfig(provider, baseURL, apiKey string, timeoutSecs int32) VoiceConfig {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = VoiceProviderVolcengine
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" && p == VoiceProviderVolcengine {
		base = volcengineDefaultBaseURL
	}
	if timeoutSecs <= 0 {
		timeoutSecs = defaultVoiceTimeoutSecs
	}
	return VoiceConfig{
		Provider: p,
		BaseURL:  base,
		APIKey:   strings.TrimSpace(apiKey),
		Timeout:  time.Duration(timeoutSecs) * time.Second,
	}
}

func validateVoiceInput(in VoiceSettingsInput, hasStoredKey, aacSupported bool) (provider, baseURL string, timeout int32, err error) {
	provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if provider == "" {
		provider = VoiceProviderVolcengine
	}
	if provider != VoiceProviderVolcengine {
		return "", "", 0, Invalid("provider must be volcengine")
	}
	baseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if baseURL != "" {
		u, uerr := url.Parse(baseURL)
		if uerr != nil || u.Host == "" || !strings.EqualFold(u.Scheme, "https") || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(baseURL, "?#") {
			return "", "", 0, Invalid("baseUrl must be a valid https URL without query or fragment")
		}
	}
	timeout = in.TimeoutSeconds
	if timeout == 0 {
		timeout = defaultVoiceTimeoutSecs
	}
	if timeout < minVoiceTimeoutSecs || timeout > maxVoiceTimeoutSecs {
		return "", "", 0, Invalid(fmt.Sprintf("timeoutSeconds must be between %d and %d", minVoiceTimeoutSecs, maxVoiceTimeoutSecs))
	}
	if in.Enabled {
		if !aacSupported {
			return "", "", 0, Invalid("voice cloning requires a server built with AAC decoding (-tags aacfdk)")
		}
		if strings.TrimSpace(in.APIKey) == "" && !hasStoredKey {
			return "", "", 0, Invalid("apiKey is required when voice cloning is enabled")
		}
	}
	return provider, baseURL, timeout, nil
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
	return VoiceSettings{
		Enabled:        s.Enabled,
		Provider:       s.Provider,
		BaseURL:        s.BaseURL,
		APIKeySet:      s.APIKeyBox != "",
		TimeoutSeconds: s.TimeoutSeconds,
		AACSupported:   uc.aacSupported(),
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
	provider, baseURL, timeout, err := validateVoiceInput(in, canReuseKey, uc.aacSupported())
	if err != nil {
		return VoiceSettings{}, err
	}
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
		TimeoutSeconds: next.TimeoutSeconds,
		AACSupported:   uc.aacSupported(),
	}, nil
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
	inBaseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	targetChanged := existing.APIKeyBox != "" && (inProvider != existing.Provider || !strings.EqualFold(inBaseURL, existing.BaseURL))
	inForCheck := in
	inForCheck.Enabled = true
	// Connectivity tests check provider credentials even if AAC decoding is checked on save.
	provider, baseURL, timeout, err := validateVoiceInput(inForCheck, existing.APIKeyBox != "" && !targetChanged, true)
	if err != nil {
		return VoiceTestResult{}, err
	}
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		if targetChanged {
			return VoiceTestResult{}, Invalid("apiKey: must be re-entered when changing provider or base URL")
		}
		apiKey, err = uc.box.Open(existing.APIKeyBox)
		if err != nil {
			return VoiceTestResult{}, Invalid("stored apiKey could not be decrypted; please re-enter it")
		}
	}
	if uc.voiceFactory == nil {
		return VoiceTestResult{OK: false, Provider: provider, Error: "voice provider not wired"}, nil
	}
	cfg := buildVoiceConfig(provider, baseURL, apiKey, timeout)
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

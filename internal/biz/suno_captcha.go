package biz

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingCaptcha            = "captcha"
	CaptchaProviderYesCaptcha = "yescaptcha"
	defaultCaptchaTimeoutSecs = 120
	minCaptchaTimeoutSecs     = 10
	maxCaptchaTimeoutSecs     = 600
	yesCaptchaDefaultBaseURL  = "https://api.yescaptcha.com"
)

// CaptchaKind identifies the captcha challenge type.
type CaptchaKind string

const (
	CaptchaKindHCaptcha  CaptchaKind = "hcaptcha"
	CaptchaKindTurnstile CaptchaKind = "turnstile"
)

// ErrCaptchaDisabled is returned when a solve is attempted while captcha is off.
var ErrCaptchaDisabled = errors.New("captcha solver is disabled")

// CaptchaProviderError represents a structured error returned by a captcha
// provider API so callers can distinguish API rejections from internal network
// failures without leaking internal host/transport details to clients.
type CaptchaProviderError struct {
	Op         string
	HTTPStatus int
	Code       string
	Message    string
}

func (e *CaptchaProviderError) Error() string {
	switch {
	case e.Code != "" && e.Message != "":
		return fmt.Sprintf("yescaptcha %s (%s): %s", e.Op, e.Code, e.Message)
	case e.Code != "":
		return fmt.Sprintf("yescaptcha %s (%s)", e.Op, e.Code)
	case e.Message != "":
		return fmt.Sprintf("yescaptcha %s: %s", e.Op, e.Message)
	default:
		return fmt.Sprintf("yescaptcha %s failed (http %d)", e.Op, e.HTTPStatus)
	}
}

// CaptchaChallenge describes an upstream captcha challenge to solve.
type CaptchaChallenge struct {
	Kind        CaptchaKind
	WebsiteURL  string
	WebsiteKey  string
	IsInvisible bool
	UserAgent   string
	Rqdata      string
	// ProxyURL is only forwarded to the captcha provider when SendProxy is
	// explicitly true. By default tasks run proxyless so outbound proxy
	// credentials are never disclosed to third-party solvers.
	ProxyURL  string
	SendProxy bool
}

// CaptchaSolution holds a solved captcha token. Token must never be logged.
type CaptchaSolution struct {
	Token     string
	UserAgent string
	Elapsed   time.Duration
}

// CaptchaConfig is the decrypted runtime configuration passed to a CaptchaProvider.
type CaptchaConfig struct {
	Provider  string
	BaseURL   string
	ClientKey string
	Timeout   time.Duration
}

// CaptchaSettings is the non-secret view returned to the admin console.
type CaptchaSettings struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	ClientKeySet   bool
	TimeoutSeconds int32
}

// CaptchaSettingsInput is the operator update/test payload.
type CaptchaSettingsInput struct {
	Enabled        bool
	Provider       string
	BaseURL        string
	ClientKey      string
	TimeoutSeconds int32
}

// CaptchaTestResult reports the outcome of a provider balance/connectivity check.
type CaptchaTestResult struct {
	OK        bool
	Provider  string
	Balance   float64
	LatencyMs int64
	Error     string
}

type storedCaptchaSettings struct {
	Enabled        bool   `json:"enabled"`
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url,omitempty"`
	ClientKeyBox   string `json:"client_key_box,omitempty"`
	TimeoutSeconds int32  `json:"timeout_seconds"`
}

// CaptchaProvider is implemented in data for third-party solving platforms.
type CaptchaProvider interface {
	Solve(ctx context.Context, cfg CaptchaConfig, ch CaptchaChallenge) (CaptchaSolution, error)
	Balance(ctx context.Context, cfg CaptchaConfig) (float64, error)
}

// CaptchaSolver reads live CaptchaSettings from SettingRepo and delegates
// challenge solving to CaptchaProvider (multi-replica hot-reload).
type CaptchaSolver struct {
	settings SettingRepo
	box      *secure.Box
	provider CaptchaProvider
}

// NewCaptchaSolver constructs a live-reloading CaptchaSolver.
func NewCaptchaSolver(settings SettingRepo, box *secure.Box, provider CaptchaProvider) *CaptchaSolver {
	return &CaptchaSolver{settings: settings, box: box, provider: provider}
}

// Enabled reports whether captcha solving is currently enabled and configured.
func (s *CaptchaSolver) Enabled(ctx context.Context) (bool, error) {
	stored, err := loadStoredCaptcha(ctx, s.settings)
	if err != nil {
		return false, err
	}
	return stored.Enabled && stored.ClientKeyBox != "", nil
}

// Solve solves ch using the currently stored captcha provider configuration.
func (s *CaptchaSolver) Solve(ctx context.Context, ch CaptchaChallenge) (CaptchaSolution, error) {
	if s == nil || s.provider == nil {
		return CaptchaSolution{}, ErrCaptchaDisabled
	}
	stored, err := loadStoredCaptcha(ctx, s.settings)
	if err != nil {
		return CaptchaSolution{}, err
	}
	if !stored.Enabled || stored.ClientKeyBox == "" {
		return CaptchaSolution{}, ErrCaptchaDisabled
	}
	key, err := s.box.Open(stored.ClientKeyBox)
	if err != nil {
		return CaptchaSolution{}, fmt.Errorf("captcha: unseal client key: %w", err)
	}
	cfg := buildCaptchaConfig(stored.Provider, stored.BaseURL, key, stored.TimeoutSeconds)
	return s.provider.Solve(ctx, cfg, ch)
}

func loadStoredCaptcha(ctx context.Context, repo SettingRepo) (storedCaptchaSettings, error) {
	var s storedCaptchaSettings
	ok, err := repo.Load(ctx, settingCaptcha, &s)
	if err != nil {
		return storedCaptchaSettings{}, err
	}
	if !ok {
		return storedCaptchaSettings{
			Provider:       CaptchaProviderYesCaptcha,
			TimeoutSeconds: defaultCaptchaTimeoutSecs,
		}, nil
	}
	if s.Provider == "" {
		s.Provider = CaptchaProviderYesCaptcha
	}
	if s.TimeoutSeconds <= 0 {
		s.TimeoutSeconds = defaultCaptchaTimeoutSecs
	}
	return s, nil
}

func buildCaptchaConfig(provider, baseURL, clientKey string, timeoutSecs int32) CaptchaConfig {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = CaptchaProviderYesCaptcha
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" && p == CaptchaProviderYesCaptcha {
		base = yesCaptchaDefaultBaseURL
	}
	if timeoutSecs <= 0 {
		timeoutSecs = defaultCaptchaTimeoutSecs
	}
	return CaptchaConfig{
		Provider:  p,
		BaseURL:   base,
		ClientKey: strings.TrimSpace(clientKey),
		Timeout:   time.Duration(timeoutSecs) * time.Second,
	}
}

func validateCaptchaInput(in CaptchaSettingsInput, hasStoredKey bool) (provider, baseURL string, timeout int32, err error) {
	provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if provider == "" {
		provider = CaptchaProviderYesCaptcha
	}
	if provider != CaptchaProviderYesCaptcha {
		return "", "", 0, Invalid("provider must be yescaptcha")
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
		timeout = defaultCaptchaTimeoutSecs
	}
	if timeout < minCaptchaTimeoutSecs || timeout > maxCaptchaTimeoutSecs {
		return "", "", 0, Invalid(fmt.Sprintf("timeoutSeconds must be between %d and %d", minCaptchaTimeoutSecs, maxCaptchaTimeoutSecs))
	}
	if in.Enabled && strings.TrimSpace(in.ClientKey) == "" && !hasStoredKey {
		return "", "", 0, Invalid("clientKey is required when captcha is enabled")
	}
	return provider, baseURL, timeout, nil
}

// Captcha returns the non-secret captcha settings.
func (uc *SettingUsecase) Captcha(ctx context.Context) (CaptchaSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return CaptchaSettings{}, err
	}
	s, err := loadStoredCaptcha(ctx, uc.settings)
	if err != nil {
		return CaptchaSettings{}, err
	}
	return CaptchaSettings{
		Enabled:        s.Enabled,
		Provider:       s.Provider,
		BaseURL:        s.BaseURL,
		ClientKeySet:   s.ClientKeyBox != "",
		TimeoutSeconds: s.TimeoutSeconds,
	}, nil
}

// SaveCaptcha validates and stores the captcha settings, keeping the stored
// encrypted client key when ClientKey is empty.
func (uc *SettingUsecase) SaveCaptcha(ctx context.Context, in CaptchaSettingsInput) (CaptchaSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return CaptchaSettings{}, err
	}
	existing, err := loadStoredCaptcha(ctx, uc.settings)
	if err != nil {
		return CaptchaSettings{}, err
	}
	inProvider := strings.ToLower(strings.TrimSpace(in.Provider))
	if inProvider == "" {
		inProvider = CaptchaProviderYesCaptcha
	}
	inBaseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	routeChanged := inProvider != strings.ToLower(strings.TrimSpace(existing.Provider)) ||
		!sameHTTPURL(inBaseURL, existing.BaseURL)
	targetChanged := existing.ClientKeyBox != "" && routeChanged
	canReuseKey := existing.ClientKeyBox != "" && !targetChanged
	provider, baseURL, timeout, err := validateCaptchaInput(in, canReuseKey)
	if err != nil {
		return CaptchaSettings{}, err
	}
	if (provider != strings.ToLower(strings.TrimSpace(existing.Provider)) ||
		!sameHTTPURL(baseURL, existing.BaseURL)) && !p.Access.IsSuper {
		return CaptchaSettings{}, ErrForbidden
	}
	keyBox := existing.ClientKeyBox
	if targetChanged {
		keyBox = ""
	}
	if k := strings.TrimSpace(in.ClientKey); k != "" {
		keyBox = uc.box.Seal(k)
	}
	next := storedCaptchaSettings{
		Enabled:        in.Enabled,
		Provider:       provider,
		BaseURL:        baseURL,
		ClientKeyBox:   keyBox,
		TimeoutSeconds: timeout,
	}
	if err := uc.settings.Save(ctx, settingCaptcha, next); err != nil {
		return CaptchaSettings{}, err
	}
	return CaptchaSettings{
		Enabled:        next.Enabled,
		Provider:       next.Provider,
		BaseURL:        next.BaseURL,
		ClientKeySet:   next.ClientKeyBox != "",
		TimeoutSeconds: next.TimeoutSeconds,
	}, nil
}

// TestCaptcha checks connectivity and balance against the captcha provider.
// When ClientKey is empty, the previously stored key is unsealed and tested.
func (uc *SettingUsecase) TestCaptcha(ctx context.Context, in CaptchaSettingsInput) (CaptchaTestResult, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return CaptchaTestResult{}, err
	}
	if !p.Access.IsSuper {
		return CaptchaTestResult{}, ErrForbidden
	}
	existing, err := loadStoredCaptcha(ctx, uc.settings)
	if err != nil {
		return CaptchaTestResult{}, err
	}
	// Validate provider, baseURL, and timeout (treat enabled=true for key requirement).
	inForCheck := in
	inForCheck.Enabled = true
	inProvider := strings.ToLower(strings.TrimSpace(in.Provider))
	if inProvider == "" {
		inProvider = CaptchaProviderYesCaptcha
	}
	inBaseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	targetChanged := existing.ClientKeyBox != "" && (inProvider != existing.Provider || !strings.EqualFold(inBaseURL, existing.BaseURL))
	provider, baseURL, timeout, err := validateCaptchaInput(inForCheck, existing.ClientKeyBox != "" && !targetChanged)
	if err != nil {
		return CaptchaTestResult{}, err
	}
	clientKey := strings.TrimSpace(in.ClientKey)
	if clientKey == "" {
		if targetChanged {
			return CaptchaTestResult{}, Invalid("clientKey: must be re-entered when changing provider or base URL")
		}
		clientKey, err = uc.box.Open(existing.ClientKeyBox)
		if err != nil {
			return CaptchaTestResult{}, Invalid("stored clientKey could not be decrypted; please re-enter it")
		}
	}
	if uc.captcha == nil {
		return CaptchaTestResult{OK: false, Provider: provider, Error: "captcha provider not wired"}, nil
	}
	cfg := buildCaptchaConfig(provider, baseURL, clientKey, timeout)
	start := time.Now()
	bal, berr := uc.captcha.Balance(ctx, cfg)
	latency := time.Since(start).Milliseconds()
	if berr != nil {
		log.Warn("captcha provider test failed", "provider", provider, "err", berr)
		return CaptchaTestResult{
			OK:        false,
			Provider:  provider,
			LatencyMs: latency,
			Error:     sanitizeCaptchaTestError(berr),
		}, nil
	}
	return CaptchaTestResult{
		OK:        true,
		Provider:  provider,
		Balance:   bal,
		LatencyMs: latency,
	}, nil
}

// sanitizeCaptchaTestError converts a raw provider/transport error into a safe
// operator-facing summary without echoing internal network addresses, DNS
// resolvers, or raw upstream response payloads.
func sanitizeCaptchaTestError(err error) string {
	if err == nil {
		return ""
	}
	var perr *CaptchaProviderError
	if errors.As(err, &perr) {
		switch {
		case perr.Code != "":
			return fmt.Sprintf("captcha provider rejected request (%s)", perr.Code)
		case perr.HTTPStatus > 0:
			return fmt.Sprintf("captcha provider returned HTTP %d", perr.HTTPStatus)
		default:
			return "captcha provider request failed"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "captcha provider request timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "captcha provider request canceled"
	}
	return "failed to reach captcha provider"
}

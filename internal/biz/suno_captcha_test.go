package biz

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

type failingCaptchaProvider struct {
	err error
}

func (f *failingCaptchaProvider) Balance(_ context.Context, _ CaptchaConfig) (float64, error) {
	return 0, f.err
}

func (f *failingCaptchaProvider) Solve(_ context.Context, _ CaptchaConfig, _ CaptchaChallenge) (CaptchaSolution, error) {
	return CaptchaSolution{}, f.err
}

func TestCaptchaRequiresHTTPSAndSanitizesTestErrors(t *testing.T) {
	repo := newMemSettingRepo()
	box, err := secure.NewBox(strings.Repeat("x", 32), "test-captcha")
	if err != nil {
		t.Fatal(err)
	}
	prov := &failingCaptchaProvider{}
	uc := NewSettingUsecase(repo, nil, box, nil, prov, nil, nil, nil, nil)
	ctx := superCtx()

	// Non-HTTPS baseUrl and baseUrl with userinfo must be rejected.
	for _, badURL := range []string{
		"http://api.yescaptcha.com",
		"http://127.0.0.1:8080",
		"https://user:pass@api.yescaptcha.com",
	} {
		if _, err := uc.SaveCaptcha(ctx, CaptchaSettingsInput{
			Enabled:   true,
			Provider:  CaptchaProviderYesCaptcha,
			BaseURL:   badURL,
			ClientKey: "k",
		}); err == nil {
			t.Errorf("expected SaveCaptcha to reject baseUrl %q", badURL)
		}
	}

	// Valid HTTPS baseUrl succeeds.
	if _, err := uc.SaveCaptcha(ctx, CaptchaSettingsInput{
		Enabled:   true,
		Provider:  CaptchaProviderYesCaptcha,
		BaseURL:   "https://api.yescaptcha.com",
		ClientKey: "secret-yc-key",
	}); err != nil {
		t.Fatalf("SaveCaptcha https: %v", err)
	}

	// TestCaptcha sanitizes raw network errors (never echoing internal IPs or dial details).
	prov.err = errors.New(`Post "https://internal:8443/getBalance": dial tcp 10.0.0.5:8443: connection refused`)
	res, err := uc.TestCaptcha(ctx, CaptchaSettingsInput{Provider: CaptchaProviderYesCaptcha, BaseURL: "https://api.yescaptcha.com"})
	if err != nil || res.OK {
		t.Fatalf("TestCaptcha network fail = %+v, %v", res, err)
	}
	if strings.Contains(res.Error, "10.0.0.5") || strings.Contains(res.Error, "dial tcp") {
		t.Fatalf("TestCaptcha leaked raw internal error: %q", res.Error)
	}

	// Structured CaptchaProviderError surfaces only safe error code, never raw message body.
	prov.err = &CaptchaProviderError{
		Op:         "getBalance",
		HTTPStatus: 200,
		Code:       "ERROR_KEY_DOES_NOT_EXIST",
		Message:    "internal raw upstream description",
	}
	res, err = uc.TestCaptcha(ctx, CaptchaSettingsInput{Provider: CaptchaProviderYesCaptcha, BaseURL: "https://api.yescaptcha.com"})
	if err != nil || res.OK || !strings.Contains(res.Error, "ERROR_KEY_DOES_NOT_EXIST") || strings.Contains(res.Error, "internal raw upstream description") {
		t.Fatalf("TestCaptcha provider error = %+v, %v", res, err)
	}
}

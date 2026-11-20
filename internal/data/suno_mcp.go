package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
)

const (
	defaultSunoOAuthBaseURL = "https://studio-api-prod.suno.com/api/v2/external/oauth"
	defaultSunoAPIBaseURL   = "https://api.suno.com"
	defaultSunoMCPTimeout   = 20 * time.Second
)

type sunoMCPClient struct {
	oauthBaseURL string
	apiBaseURL   string
	timeout      time.Duration
	doerFactory  func(proxyURL *url.URL) (sunoDoer, error)

	directOnce sync.Once
	directDoer sunoDoer
	directErr  error
}

// NewSunoMCPClient creates a biz.SunoMCPClient targeting Suno's production OAuth
// and v0 REST endpoints with a Chrome 146 TLS fingerprint.
func NewSunoMCPClient() biz.SunoMCPClient {
	return newSunoMCPClient(defaultSunoOAuthBaseURL, defaultSunoAPIBaseURL, nil)
}

func newSunoMCPClient(oauthBaseURL, apiBaseURL string, factory func(proxyURL *url.URL) (sunoDoer, error)) *sunoMCPClient {
	return &sunoMCPClient{
		oauthBaseURL: strings.TrimRight(oauthBaseURL, "/"),
		apiBaseURL:   strings.TrimRight(apiBaseURL, "/"),
		timeout:      defaultSunoMCPTimeout,
		doerFactory:  factory,
	}
}

func (c *sunoMCPClient) doerFor(proxyURL *url.URL) (sunoDoer, error) {
	if c.doerFactory != nil {
		return c.doerFactory(proxyURL)
	}
	if proxyURL == nil {
		c.directOnce.Do(func() {
			c.directDoer, c.directErr = newSunoTLSClient(nil, c.timeout)
		})
		return c.directDoer, c.directErr
	}
	return newSunoTLSClient(proxyURL, c.timeout)
}

func (c *sunoMCPClient) RegisterClient(ctx context.Context, proxyURL *url.URL, clientName, redirectURI string) (string, error) {
	payload := map[string]any{
		"client_name":                clientName,
		"redirect_uris":              []string{redirectURI},
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodPost, c.oauthBaseURL+"/register/", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	applyChromeHeaders(req, "application/json", "")

	body, status, err := c.do(proxyURL, req)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return "", parseSunoError(status, body)
	}
	var resp struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("suno register decode: %w", err)
	}
	if resp.ClientID == "" {
		return "", fmt.Errorf("suno register: missing client_id")
	}
	return resp.ClientID, nil
}

func (c *sunoMCPClient) ExchangeCode(ctx context.Context, proxyURL *url.URL, clientID, code, redirectURI, verifier string) (*biz.SunoMCPTokenSet, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	return c.postToken(ctx, proxyURL, form)
}

func (c *sunoMCPClient) RefreshToken(ctx context.Context, proxyURL *url.URL, clientID, refreshToken string) (*biz.SunoMCPTokenSet, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	}
	return c.postToken(ctx, proxyURL, form)
}

func (c *sunoMCPClient) postToken(ctx context.Context, proxyURL *url.URL, form url.Values) (*biz.SunoMCPTokenSet, error) {
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodPost, c.oauthBaseURL+"/token/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	applyChromeHeaders(req, "application/x-www-form-urlencoded", "")

	body, status, err := c.do(proxyURL, req)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, parseSunoError(status, body)
	}
	var resp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("suno token decode: %w", err)
	}
	if resp.AccessToken == "" {
		return nil, fmt.Errorf("suno token: missing access_token")
	}
	return &biz.SunoMCPTokenSet{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		ExpiresIn:    resp.ExpiresIn,
		Scope:        resp.Scope,
	}, nil
}

func (c *sunoMCPClient) GetMe(ctx context.Context, proxyURL *url.URL, accessToken string) (*biz.SunoProfile, error) {
	body, status, err := c.doGetWithRetry(ctx, proxyURL, c.apiBaseURL+"/v0/me", accessToken)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, parseSunoError(status, body)
	}
	var resp struct {
		Handle      string `json:"handle"`
		DisplayName string `json:"display_name"`
		AvatarURL   string `json:"avatar_url"`
		ProfileURL  string `json:"profile_url"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("suno /v0/me decode: %w", err)
	}
	return &biz.SunoProfile{
		Handle:      resp.Handle,
		DisplayName: resp.DisplayName,
		AvatarURL:   resp.AvatarURL,
		ProfileURL:  resp.ProfileURL,
	}, nil
}

func (c *sunoMCPClient) GetUsage(ctx context.Context, proxyURL *url.URL, accessToken string) (*biz.SunoUsage, error) {
	body, status, err := c.doGetWithRetry(ctx, proxyURL, c.apiBaseURL+"/v0/account/usage", accessToken)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, parseSunoError(status, body)
	}
	var resp struct {
		AllowedModels []string `json:"allowed_models"`
		Features      []string `json:"features"`
		SunoAccount   struct {
			CancelOn                 *string `json:"cancel_on"`
			CreditsRemaining         int32   `json:"credits_remaining"`
			DownloadCreditsRemaining int32   `json:"download_credits_remaining"`
			MonthlyLimit             int32   `json:"monthly_limit"`
			MonthlyUsage             int32   `json:"monthly_usage"`
			Plan                     struct {
				Name   string `json:"name"`
				Period string `json:"period"`
			} `json:"plan"`
			RenewsOn string `json:"renews_on"`
		} `json:"suno_account"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("suno /v0/account/usage decode: %w", err)
	}

	now := time.Now().UTC()
	billing := biz.SunoAccountBilling{
		Credits:            resp.SunoAccount.CreditsRemaining,
		MonthlyUsage:       resp.SunoAccount.MonthlyUsage,
		MonthlyLimit:       resp.SunoAccount.MonthlyLimit,
		DownloadsRemaining: resp.SunoAccount.DownloadCreditsRemaining,
		BillingPeriod:      normalizeBillingPeriod(resp.SunoAccount.Plan.Period),
		NextBillingAt:      parseSunoTime(resp.SunoAccount.RenewsOn),
		FetchedAt:          now,
	}
	return &biz.SunoUsage{
		Tier:          resp.SunoAccount.Plan.Name,
		AllowedModels: resp.AllowedModels,
		Features:      resp.Features,
		Billing:       billing,
	}, nil
}

func (c *sunoMCPClient) doGetWithRetry(ctx context.Context, proxyURL *url.URL, targetURL, accessToken string) ([]byte, int, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, err
		}
		applyChromeHeaders(req, "", accessToken)
		body, status, err := c.do(proxyURL, req)
		if err == nil {
			return body, status, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, 0, err
		}
	}
	return nil, 0, lastErr
}

func (c *sunoMCPClient) do(proxyURL *url.URL, req *fhttp.Request) ([]byte, int, error) {
	doer, err := c.doerFor(proxyURL)
	if err != nil {
		return nil, 0, err
	}
	resp, err := doer.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func parseSunoError(status int, body []byte) error {
	var parsed struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Code             string `json:"code"`
		Message          string `json:"message"`
	}
	_ = json.Unmarshal(body, &parsed)

	code := parsed.Code
	msg := parsed.Message
	if code == "" && parsed.Error != "" && parsed.ErrorDescription != "" {
		// Standard OAuth 2.0 error format: {"error": "invalid_grant", "error_description": "..."}
		code = parsed.Error
		msg = parsed.ErrorDescription
	} else if msg == "" && parsed.Error != "" {
		// Suno v0 format: {"error": "<human message>", "code": "<stable_code>"}
		msg = parsed.Error
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
		if len(msg) > 256 {
			msg = msg[:256]
		}
	}

	lowerCode := strings.ToLower(code)
	revoked := lowerCode == "invalid_grant" || lowerCode == "invalid_client" ||
		(status == http.StatusUnauthorized && strings.Contains(strings.ToLower(msg), "revoked"))

	return &biz.SunoUpstreamError{
		StatusCode: status,
		Code:       code,
		Message:    msg,
		Revoked:    revoked,
	}
}

func normalizeBillingPeriod(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(s, "year"), s == "annual":
		return "year"
	case strings.HasPrefix(s, "month"):
		return "month"
	default:
		return ""
	}
}

func parseSunoTime(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

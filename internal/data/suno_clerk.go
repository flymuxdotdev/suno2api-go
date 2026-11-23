package data

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
)

const (
	defaultClerkBaseURL  = "https://auth.suno.com"
	defaultStudioBaseURL = "https://studio-api-prod.suno.com"
	defaultClerkVersion  = "5.117.0"
	clerkAPIVersion      = "2025-11-10"
	defaultClerkTimeout  = 25 * time.Second
	maxClerkResponseSize = 2 << 20 // 2 MiB
	remasterModelKey     = "chirp-v3-5-remaster"
)

type sunoOAuthClient struct {
	clerkBaseURL  string
	studioBaseURL string
	timeout       time.Duration
	doerFactory   func(proxyURL *url.URL) (sunoDoer, error)

	directOnce sync.Once
	directDoer sunoDoer
	directErr  error
}

// NewSunoOAuthClient creates a Chrome-146 fingerprinted Clerk + Studio client.
func NewSunoOAuthClient() biz.SunoOAuthClient {
	return newSunoOAuthClient(defaultClerkBaseURL, defaultStudioBaseURL, nil)
}

func newSunoOAuthClient(clerkBaseURL, studioBaseURL string, factory func(proxyURL *url.URL) (sunoDoer, error)) *sunoOAuthClient {
	return &sunoOAuthClient{
		clerkBaseURL:  strings.TrimRight(clerkBaseURL, "/"),
		studioBaseURL: strings.TrimRight(studioBaseURL, "/"),
		timeout:       defaultClerkTimeout,
		doerFactory:   factory,
	}
}

func (c *sunoOAuthClient) doerFor(proxyURL *url.URL) (sunoDoer, error) {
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

type clerkClientResponse struct {
	Response struct {
		LastActiveSessionID string `json:"last_active_session_id"`
		Sessions            []struct {
			ID   string `json:"id"`
			User *struct {
				Username       string `json:"username"`
				EmailAddresses []struct {
					EmailAddress string `json:"email_address"`
				} `json:"email_addresses"`
			} `json:"user"`
		} `json:"sessions"`
	} `json:"response"`
}

type clerkTokenResponse struct {
	JWT string `json:"jwt"`
}

func (c *sunoOAuthClient) RefreshSession(ctx context.Context, proxyURL *url.URL, refreshToken, sessionID, clerkVersion string) (*biz.SunoOAuthTokenSet, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	sessionID = strings.TrimSpace(sessionID)
	clerkVersion = strings.TrimSpace(clerkVersion)
	if refreshToken == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: 400, Code: "missing_refresh_token", Message: "refresh token is required", Revoked: true}
	}
	if clerkVersion == "" {
		clerkVersion = defaultClerkVersion
	}

	cookie := "__client=" + refreshToken
	var email, username string

	// Step 1: discover active session_id (and optional user identity) when not persisted.
	if sessionID == "" {
		clientURL := fmt.Sprintf("%s/v1/client?__clerk_api_version=%s&_clerk_js_version=%s",
			c.clerkBaseURL, url.QueryEscape(clerkAPIVersion), url.QueryEscape(clerkVersion))
		var resp clerkClientResponse
		if err := c.doClerkJSON(ctx, proxyURL, fhttp.MethodGet, clientURL, cookie, &resp); err != nil {
			return nil, err
		}
		sessionID, email, username = extractClerkSession(&resp)
		if sessionID == "" {
			return nil, &biz.SunoUpstreamError{
				StatusCode: 200,
				Code:       "no_active_session",
				Message:    "no active Clerk session found; refresh token may be invalid",
				Revoked:    true,
			}
		}
	}

	// Step 2: mint a fresh short-lived access JWT.
	tokenURL := fmt.Sprintf("%s/v1/client/sessions/%s/tokens?__clerk_api_version=%s&_clerk_js_version=%s",
		c.clerkBaseURL, url.PathEscape(sessionID), url.QueryEscape(clerkAPIVersion), url.QueryEscape(clerkVersion))
	var tokenResp clerkTokenResponse
	if err := c.doClerkJSON(ctx, proxyURL, fhttp.MethodPost, tokenURL, cookie, &tokenResp); err != nil {
		return nil, err
	}
	if strings.TrimSpace(tokenResp.JWT) == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: 502, Code: "empty_jwt", Message: "Clerk returned empty JWT"}
	}

	exp, err := parseJWTExpiry(tokenResp.JWT)
	if err != nil {
		return nil, fmt.Errorf("suno clerk jwt expiry: %w", err)
	}

	return &biz.SunoOAuthTokenSet{
		AccessToken:  strings.TrimSpace(tokenResp.JWT),
		SessionID:    sessionID,
		ExpiresAt:    exp.UTC(),
		Email:        email,
		Username:     username,
		ClerkVersion: clerkVersion,
	}, nil
}

func extractClerkSession(resp *clerkClientResponse) (sessionID, email, username string) {
	if resp == nil {
		return "", "", ""
	}
	sessionID = strings.TrimSpace(resp.Response.LastActiveSessionID)
	for _, s := range resp.Response.Sessions {
		sid := strings.TrimSpace(s.ID)
		if sessionID == "" && sid != "" {
			sessionID = sid
		}
		if sid == sessionID || (sessionID != "" && email == "" && username == "") {
			if s.User != nil {
				if u := strings.TrimSpace(s.User.Username); u != "" && username == "" {
					username = u
				}
				for _, ea := range s.User.EmailAddresses {
					if e := strings.TrimSpace(ea.EmailAddress); e != "" && email == "" {
						email = e
						break
					}
				}
			}
		}
	}
	return sessionID, email, username
}

// parseJWTExpiry decodes the JWT payload without verifying its signature and
// strictly extracts a positive numeric `exp` claim.
func parseJWTExpiry(jwt string) (time.Time, error) {
	jwt = strings.TrimSpace(jwt)
	if jwt == "" {
		return time.Time{}, fmt.Errorf("empty JWT")
	}
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return time.Time{}, fmt.Errorf("malformed JWT: expected 3 segments, got %d", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		raw2, err2 := base64.URLEncoding.DecodeString(parts[1])
		if err2 != nil {
			return time.Time{}, fmt.Errorf("malformed JWT payload: %w", err)
		}
		raw = raw2
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return time.Time{}, fmt.Errorf("malformed JWT payload JSON: %w", err)
	}
	rawExp, ok := payload["exp"]
	if !ok {
		return time.Time{}, fmt.Errorf("JWT missing exp claim")
	}
	var expSec int64
	switch v := rawExp.(type) {
	case float64:
		expSec = int64(v)
	case int64:
		expSec = v
	case int:
		expSec = int64(v)
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid JWT exp claim: %w", err)
		}
		expSec = n
	default:
		return time.Time{}, fmt.Errorf("JWT exp claim has unsupported type %T", rawExp)
	}
	if expSec <= 0 {
		return time.Time{}, fmt.Errorf("JWT exp claim must be positive (%d)", expSec)
	}
	return time.Unix(expSec, 0), nil
}

type studioBillingResponse struct {
	IsActive          bool            `json:"is_active"`
	IsPastDue         bool            `json:"is_past_due"`
	Credits           int64           `json:"credits"`
	SubscriptionType  json.RawMessage `json:"subscription_type"`
	Period            string          `json:"period"`
	RenewsOn          string          `json:"renews_on"`
	PeriodEnd         string          `json:"period_end"`
	MonthlyUsage      int64           `json:"monthly_usage"`
	MonthlyLimit      int64           `json:"monthly_limit"`
	TotalCreditsLeft  int64           `json:"total_credits_left"`
	VisualsCreditsLeft int64          `json:"visuals_credits_left"`
	DownloadUsage     *struct {
		CurrentPeriodDownloadsUsed  int64 `json:"current_period_downloads_used"`
		CurrentPeriodDownloadsLimit int64 `json:"current_period_downloads_limit"`
		AdditionalDownloadRemaining int64 `json:"additional_download_remaining"`
	} `json:"download_usage"`
	CreditRateLimit *struct {
		AvailableCredits      int64 `json:"available_credits"`
		ReplenishCredits      int64 `json:"replenish_credits"`
		ReplenishIntervalSecs int64 `json:"replenish_interval_secs"`
	} `json:"credit_rate_limit"`
	Plan *struct {
		Name    string `json:"name"`
		PlanKey string `json:"plan_key"`
	} `json:"plan"`
	Models []studioBillingModel `json:"models"`
}

type studioBillingModel struct {
	Name           string   `json:"name"`
	ExternalKey    string   `json:"external_key"`
	CanUse         bool     `json:"can_use"`
	IsDefaultModel bool     `json:"is_default_model"`
	Capabilities   []string `json:"capabilities"`
}

func (c *sunoOAuthClient) GetBilling(ctx context.Context, proxyURL *url.URL, accessToken string) (*biz.SunoOAuthBilling, error) {
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, c.studioBaseURL+"/api/billing/info/", nil)
	if err != nil {
		return nil, err
	}
	applyStudioHeaders(req, "", accessToken)

	raw, err := c.execute(proxyURL, req)
	if err != nil {
		return nil, err
	}
	return parseStudioBilling(raw)
}

func parseStudioBilling(raw []byte) (*biz.SunoOAuthBilling, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("suno studio billing: empty body")
	}
	var parsed studioBillingResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("suno studio billing decode: %w", err)
	}

	subType := normalizeSubscriptionType(parsed.SubscriptionType)
	if subType == "" || subType == "active" {
		if parsed.Plan != nil {
			if key := strings.TrimSpace(parsed.Plan.PlanKey); key != "" {
				subType = key
			} else if name := strings.TrimSpace(parsed.Plan.Name); name != "" {
				subType = name
			}
		}
	}

	credits := parsed.TotalCreditsLeft
	if credits <= 0 && parsed.Credits > 0 {
		credits = parsed.Credits
	}
	var downloads int64
	if parsed.DownloadUsage != nil {
		periodRem := max(parsed.DownloadUsage.CurrentPeriodDownloadsLimit-parsed.DownloadUsage.CurrentPeriodDownloadsUsed, 0)
		downloads = periodRem + max(parsed.DownloadUsage.AdditionalDownloadRemaining, 0)
	}
	nextBillingAt := parseSunoTime(parsed.RenewsOn)
	if nextBillingAt == nil {
		nextBillingAt = parseSunoTime(parsed.PeriodEnd)
	}
	billing := biz.SunoAccountBilling{
		Credits:            int32(credits),
		MonthlyUsage:       int32(parsed.MonthlyUsage),
		MonthlyLimit:       int32(parsed.MonthlyLimit),
		VisualCredits:      int32(parsed.VisualsCreditsLeft),
		DownloadsRemaining: int32(downloads),
		BillingPeriod:      normalizeBillingPeriod(parsed.Period),
		NextBillingAt:      nextBillingAt,
		IsPastDue:          parsed.IsPastDue,
		FetchedAt:          time.Now().UTC(),
	}
	if parsed.CreditRateLimit != nil {
		billing.Replenish = &biz.SunoAccountBillingReplenish{
			Credits:      int32(parsed.CreditRateLimit.ReplenishCredits),
			IntervalSecs: int32(parsed.CreditRateLimit.ReplenishIntervalSecs),
		}
	}

	var models []biz.SunoAccountModel
	for _, m := range parsed.Models {
		mv := strings.TrimSpace(m.ExternalKey)
		if mv == "" || !m.CanUse || mv == remasterModelKey || !studioModelCanGenerate(m.Capabilities) {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = mv
		}
		models = append(models, biz.SunoAccountModel{
			Name:      name,
			MV:        mv,
			Label:     name,
			IsDefault: m.IsDefaultModel,
		})
	}

	return &biz.SunoOAuthBilling{
		Tier:    subType,
		Billing: billing,
		Models:  models,
	}, nil
}

func studioModelCanGenerate(caps []string) bool {
	if len(caps) == 0 {
		return true
	}
	for _, c := range caps {
		if c == "generate" || c == "all" {
			return true
		}
	}
	return false
}

func normalizeSubscriptionType(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		if b {
			return "active"
		}
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

func (c *sunoOAuthClient) doClerkJSON(ctx context.Context, proxyURL *url.URL, method, rawURL, cookie string, out any) error {
	req, err := fhttp.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return err
	}
	applyClerkHeaders(req, cookie, false)

	raw, err := c.execute(proxyURL, req)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode clerk response: %w", err)
	}
	return nil
}

func (c *sunoOAuthClient) execute(proxyURL *url.URL, req *fhttp.Request) ([]byte, error) {
	doer, err := c.doerFor(proxyURL)
	if err != nil {
		return nil, err
	}
	resp, err := doer.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxClerkResponseSize))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}

	bodyText := strings.TrimSpace(string(body))
	lower := strings.ToLower(bodyText)
	revoked := resp.StatusCode == fhttp.StatusUnauthorized ||
		(resp.StatusCode == fhttp.StatusBadRequest && strings.Contains(lower, "invalid"))
	if len(bodyText) > 200 {
		bodyText = bodyText[:200]
	}
	return nil, &biz.SunoUpstreamError{
		StatusCode: resp.StatusCode,
		Message:    bodyText,
		Revoked:    revoked,
	}
}

func applyClerkHeaders(req *fhttp.Request, cookie string, hasBody bool) {
	order := []string{"accept", "accept-language"}
	if hasBody {
		order = append(order, "content-type")
	}
	order = append(order,
		"cookie",
		"origin",
		"referer",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"sec-fetch-dest",
		"sec-fetch-mode",
		"sec-fetch-site",
		"user-agent",
	)

	h := fhttp.Header{
		"accept":             {"*/*"},
		"accept-language":    {"en-US,en;q=0.9"},
		"cookie":             {cookie},
		"origin":             {"https://suno.com"},
		"referer":            {"https://suno.com/"},
		"sec-ch-ua":          {sunoSecChUA},
		"sec-ch-ua-mobile":   {"?0"},
		"sec-ch-ua-platform": {`"macOS"`},
		"sec-fetch-dest":     {"empty"},
		"sec-fetch-mode":     {"cors"},
		"sec-fetch-site":     {"same-site"},
		"user-agent":         {sunoChromeUA},

		fhttp.HeaderOrderKey:  order,
		fhttp.PHeaderOrderKey: {":method", ":authority", ":scheme", ":path"},
	}
	if hasBody {
		h["content-type"] = []string{"application/json"}
	}
	req.Header = h
}

func applyStudioHeaders(req *fhttp.Request, contentType, bearer string) {
	order := []string{"accept", "accept-language"}
	if bearer != "" {
		order = append(order, "authorization")
	}
	if contentType != "" {
		order = append(order, "content-type")
	}
	order = append(order,
		"origin",
		"referer",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"sec-fetch-dest",
		"sec-fetch-mode",
		"sec-fetch-site",
		"user-agent",
	)

	h := fhttp.Header{
		"accept":             {"application/json, text/plain, */*"},
		"accept-language":    {"en-US,en;q=0.9"},
		"origin":             {"https://suno.com"},
		"referer":            {"https://suno.com/"},
		"sec-ch-ua":          {sunoSecChUA},
		"sec-ch-ua-mobile":   {"?0"},
		"sec-ch-ua-platform": {`"macOS"`},
		"sec-fetch-dest":     {"empty"},
		"sec-fetch-mode":     {"cors"},
		"sec-fetch-site":     {"same-site"},
		"user-agent":         {sunoChromeUA},

		fhttp.HeaderOrderKey:  order,
		fhttp.PHeaderOrderKey: {":method", ":authority", ":scheme", ":path"},
	}
	if bearer != "" {
		h["authorization"] = []string{"Bearer " + bearer}
	}
	if contentType != "" {
		h["content-type"] = []string{contentType}
	}
	req.Header = h
}

func parseSunoTime(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

func normalizeBillingPeriod(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "month", "monthly":
		return "month"
	case "year", "yearly", "annual", "annually":
		return "year"
	default:
		return ""
	}
}

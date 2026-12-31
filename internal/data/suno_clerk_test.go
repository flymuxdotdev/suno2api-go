package data

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

func makeTestJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	return hdr + "." + body + ".sig"
}

func newTestClerkDoer() func(biz.ProxyChain) (sunoDoer, error) {
	return func(_ biz.ProxyChain) (sunoDoer, error) {
		return &fhttp.Client{}, nil
	}
}

func TestSunoOAuthClientRefreshSessionTwoStep(t *testing.T) {
	exp := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	jwt := makeTestJWT(t, map[string]any{"exp": exp.Unix(), "sub": "user_1"})

	var gotClientCookie, gotTokenCookie string
	var gotClientPath, gotTokenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/client":
			gotClientPath = r.URL.RawQuery
			gotClientCookie = r.Header.Get("Cookie")
			_, _ = w.Write([]byte(`{
				"response": {
					"last_active_session_id": "sess_abc123",
					"sessions": [{
						"id": "sess_abc123",
						"user": {
							"username": "melodymaker",
							"email_addresses": [{"email_address": "user@example.com"}]
						}
					}]
				}
			}`))
		case "/v1/client/sessions/sess_abc123/tokens":
			gotTokenPath = r.URL.RawQuery
			gotTokenCookie = r.Header.Get("Cookie")
			if r.Method != http.MethodPost {
				t.Errorf("expected POST for tokens, got %s", r.Method)
			}
			_, _ = fmt.Fprintf(w, `{"jwt": %q}`, jwt)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newSunoOAuthClient(srv.URL, srv.URL, newTestClerkDoer())
	tok, err := c.RefreshSession(context.Background(), nil, "clerk_cookie_val", "", "")
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	if tok.AccessToken != jwt {
		t.Fatalf("AccessToken = %q, want %q", tok.AccessToken, jwt)
	}
	if tok.SessionID != "sess_abc123" || tok.Email != "user@example.com" || tok.Username != "melodymaker" {
		t.Fatalf("unexpected session info: %+v", tok)
	}
	if !tok.ExpiresAt.Equal(exp.UTC()) {
		t.Fatalf("ExpiresAt = %v, want %v", tok.ExpiresAt, exp.UTC())
	}
	if gotClientCookie != "__client=clerk_cookie_val" || gotTokenCookie != "__client=clerk_cookie_val" {
		t.Fatalf("unexpected cookies: client=%q token=%q", gotClientCookie, gotTokenCookie)
	}
	if !strings.Contains(gotClientPath, "__clerk_api_version=") || !strings.Contains(gotTokenPath, "_clerk_js_version=") {
		t.Fatalf("missing clerk query params: %q / %q", gotClientPath, gotTokenPath)
	}
}

func TestSunoOAuthClientRefreshSessionRevokedClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/client":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"response":{"last_active_session_id":"","sessions":[]}}`))
		case "/v1/client/sessions/sess_dead/tokens":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errors":[{"message":"session revoked"}]}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":[{"message":"invalid token"}]}`))
		}
	}))
	defer srv.Close()

	c := newSunoOAuthClient(srv.URL, srv.URL, newTestClerkDoer())

	// Empty sessions -> Revoked.
	_, err := c.RefreshSession(context.Background(), nil, "tok", "", "")
	var uerr *biz.SunoUpstreamError
	if !errors.As(err, &uerr) || !uerr.Revoked {
		t.Fatalf("expected revoked error on empty sessions, got %v", err)
	}

	// 401 on tokens -> Revoked.
	_, err = c.RefreshSession(context.Background(), nil, "tok", "sess_dead", "")
	uerr = nil
	if !errors.As(err, &uerr) || !uerr.Revoked || uerr.StatusCode != fhttp.StatusUnauthorized {
		t.Fatalf("expected 401 revoked error, got %v", err)
	}
}

func TestParseJWTExpiryValidation(t *testing.T) {
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	valid := makeTestJWT(t, map[string]any{"exp": exp.Unix()})
	got, err := parseJWTExpiry(valid)
	if err != nil || !got.Equal(exp) {
		t.Fatalf("parseJWTExpiry(valid) = %v, %v; want %v", got, err, exp)
	}

	missingExp := makeTestJWT(t, map[string]any{"sub": "u1"})
	if _, err := parseJWTExpiry(missingExp); err == nil {
		t.Fatal("expected error for JWT missing exp")
	}
	if _, err := parseJWTExpiry("not-a-jwt"); err == nil {
		t.Fatal("expected error for malformed JWT")
	}
}

func TestSunoOAuthClientGetBilling(t *testing.T) {
	accID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	var gotAnonID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/billing/info/" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-jwt" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		gotAnonID = r.Header.Get("Anonymous-Id")
		if r.Header.Get("User-Agent") != sunoAndroidUA {
			t.Errorf("expected User-Agent %q, got %q", sunoAndroidUA, r.Header.Get("User-Agent"))
		}
		if r.Header.Get("Origin") != "" {
			t.Errorf("expected no Origin header on Android request, got %q", r.Header.Get("Origin"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"is_active": true,
			"is_past_due": false,
			"credits": 9500,
			"total_credits_left": 9800,
			"subscription_type": true,
			"period": "month",
			"renews_on": "2026-12-15T17:15:32Z",
			"period_end": "2026-12-15T17:15:32Z",
			"visuals_credits_left": 375,
			"download_usage": {
				"current_period_downloads_used": 0,
				"current_period_downloads_limit": 60,
				"additional_download_remaining": 7
			},
			"monthly_usage": 200,
			"monthly_limit": 10000,
			"plan": {"id": "plan-id-premier", "name": "Premier Plan", "plan_key": "premier"},
			"credit_rate_limit": {
				"available_credits": 50,
				"replenish_credits": 50,
				"replenish_interval_secs": 86400
			},
			"models": [
				{"name": "v6", "external_key": "chirp-crow", "can_use": true, "is_default_model": true, "capabilities": ["generate"]},
				{"name": "Remaster", "external_key": "chirp-v3-5-remaster", "can_use": true, "is_default_model": false, "capabilities": ["generate"]},
				{"name": "Locked", "external_key": "chirp-locked", "can_use": false, "is_default_model": false, "capabilities": ["generate"]}
			]
		}`))
	}))
	defer srv.Close()

	c := newSunoOAuthClient(srv.URL, srv.URL, newTestClerkDoer())
	b, err := c.GetBilling(context.Background(), nil, "test-jwt", accID)
	if err != nil {
		t.Fatalf("GetBilling: %v", err)
	}
	if wantAnon := sunoAndroidAnonID(accID); gotAnonID != wantAnon {
		t.Fatalf("Anonymous-Id = %q, want deterministic %q", gotAnonID, wantAnon)
	}
	if b.Tier != "premier" || b.Billing.PlanID != "plan-id-premier" || b.Billing.Credits != 9800 || b.Billing.MonthlyUsage != 200 || b.Billing.MonthlyLimit != 10000 {
		t.Fatalf("unexpected billing: %+v", b)
	}
	if b.Billing.BillingPeriod != "month" || b.Billing.DownloadsRemaining != 67 || b.Billing.VisualCredits != 375 {
		t.Fatalf("unexpected billing extras: %+v", b.Billing)
	}
	if b.Billing.NextBillingAt == nil || b.Billing.NextBillingAt.Format(time.RFC3339) != "2026-12-15T17:15:32Z" {
		t.Fatalf("unexpected next billing at: %+v", b.Billing.NextBillingAt)
	}
	// Fallback to period_end when renews_on is absent (e.g. cancelled subscription).
	fb, err := parseStudioBilling([]byte(`{"is_active":true,"period":"annual","period_end":"2027-01-01T00:00:00Z"}`))
	if err != nil {
		t.Fatalf("parseStudioBilling fallback: %v", err)
	}
	if fb.Billing.BillingPeriod != "year" || fb.Billing.NextBillingAt == nil || fb.Billing.NextBillingAt.Format(time.RFC3339) != "2027-01-01T00:00:00Z" {
		t.Fatalf("unexpected period_end fallback: %+v", fb.Billing)
	}
	if !fb.Billing.CreditsMissing {
		t.Fatalf("expected CreditsMissing=true when credit fields are omitted, got %+v", fb.Billing)
	}
	explicitZero, err := parseStudioBilling([]byte(`{"is_active":true,"total_credits_left":0}`))
	if err != nil {
		t.Fatalf("parseStudioBilling explicit zero: %v", err)
	}
	if explicitZero.Billing.CreditsMissing || explicitZero.Billing.Credits != 0 {
		t.Fatalf("expected explicit 0 credits with CreditsMissing=false, got %+v", explicitZero.Billing)
	}
	if b.Billing.Replenish == nil || b.Billing.Replenish.Credits != 50 || b.Billing.Replenish.IntervalSecs != 86400 {
		t.Fatalf("unexpected replenish: %+v", b.Billing.Replenish)
	}
	if len(b.Models) != 1 || b.Models[0].MV != "chirp-crow" || !b.Models[0].IsDefault {
		t.Fatalf("unexpected models: %+v", b.Models)
	}
	// Non-tier subscription_type values (e.g. payment channel "stripe") must fall back to plan.plan_key / plan.name.
	stripePlan, err := parseStudioBilling([]byte(`{"subscription_type":"stripe","total_credits_left":2500,"plan":{"id":"plan-pro","name":"Pro Plan","plan_key":"pro_monthly"}}`))
	if err != nil {
		t.Fatalf("parseStudioBilling stripe: %v", err)
	}
	if stripePlan.Tier != "pro_monthly" {
		t.Fatalf("stripePlan.Tier = %q, want pro_monthly", stripePlan.Tier)
	}

	// Platinum's plan key is "artist" (GET /api/billing/usage-plans/, 2026-12-02).
	platinum, err := parseStudioBilling([]byte(`{"subscription_type":"artist","total_credits_left":15000,"plan":{"id":"7f842796-f99b-44e7-92d3-376c3dc95b43","name":"Platinum Plan","plan_key":"artist"}}`))
	if err != nil {
		t.Fatalf("parse platinum billing: %v", err)
	}
	if platinum.Tier != "artist" || platinum.Billing.PlanID != "7f842796-f99b-44e7-92d3-376c3dc95b43" {
		t.Fatalf("platinum = tier %q plan %q; want artist and the plan id", platinum.Tier, platinum.Billing.PlanID)
	}
}

func TestSunoOAuthClientRefreshSessionFallbackAndGeneric400NotRevoked(t *testing.T) {
	exp := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	jwt := makeTestJWT(t, map[string]any{"exp": exp.Unix(), "sub": "user_1"})

	var doerCalls int
	countingFactory := func(_ biz.ProxyChain) (sunoDoer, error) {
		doerCalls++
		return &fhttp.Client{}, nil
	}

	// 1. Step 2 returns 404 for stale session_id -> falls back once to Step 1
	// (/v1/client), discovers sess_fresh, mints JWT, and reuses ONE doer across steps.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/client":
			_, _ = w.Write([]byte(`{"response":{"last_active_session_id":"sess_fresh","sessions":[{"id":"sess_fresh"}]}}`))
		case "/v1/client/sessions/sess_stale/tokens":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"code":"resource_not_found","message":"session not found"}]}`))
		case "/v1/client/sessions/sess_fresh/tokens":
			_, _ = fmt.Fprintf(w, `{"jwt":%q}`, jwt)
		case "/v1/client/sessions/sess_bad_param/tokens":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":[{"code":"form_param_format_invalid","message":"invalid clerk version"}]}`))
		case "/v1/client/sessions/sess_revoked_400/tokens":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":[{"code":"client_not_found","message":"client not found"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newSunoOAuthClient(srv.URL, srv.URL, countingFactory)
	tok, err := c.RefreshSession(context.Background(), nil, "tok", "sess_stale", "")
	if err != nil {
		t.Fatalf("RefreshSession fallback: %v", err)
	}
	if tok.SessionID != "sess_fresh" || tok.AccessToken != jwt {
		t.Fatalf("unexpected fallback token: %+v", tok)
	}
	if doerCalls != 1 {
		t.Fatalf("expected RefreshSession to reuse 1 doer across steps, got %d", doerCalls)
	}

	// 2. Generic 400 containing "invalid" must NOT mark the session revoked.
	_, err = c.RefreshSession(context.Background(), nil, "tok", "sess_bad_param", "")
	var uerr *biz.SunoUpstreamError
	if !errors.As(err, &uerr) || uerr.Revoked {
		t.Fatalf("generic 400 containing 'invalid' must not be revoked, got %v", err)
	}

	// 3. Explicit Clerk revocation code on 400 IS marked revoked.
	_, err = c.RefreshSession(context.Background(), nil, "tok", "sess_revoked_400", "")
	uerr = nil
	if !errors.As(err, &uerr) || !uerr.Revoked {
		t.Fatalf("explicit client_not_found 400 should be revoked, got %v", err)
	}
}

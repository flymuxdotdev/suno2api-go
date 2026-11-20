package data

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
)

func TestSunoMCPClientEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.UserAgent(), "Chrome/146.0.0.0") {
			t.Errorf("%s %s: missing Chrome 146 User-Agent, got %q", r.Method, r.URL.Path, r.UserAgent())
		}
		if got := r.Header.Get("Sec-Ch-Ua"); got != sunoSecChUA {
			t.Errorf("%s %s: sec-ch-ua = %q, want %q", r.Method, r.URL.Path, got, sunoSecChUA)
		}
		switch r.URL.Path {
		case "/oauth/register/":
			if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Errorf("register Content-Type = %q", ct)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cid_dcr"})

		case "/oauth/token/":
			if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/x-www-form-urlencoded") {
				t.Errorf("token Content-Type = %q, want form-urlencoded", ct)
			}
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") != "code_1" || r.Form.Get("code_verifier") != "ver_1" {
					t.Errorf("unexpected form: %v", r.Form)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc_1",
					"refresh_token": "ref_1",
					"expires_in":    900,
					"scope":         "api:v0 offline_access",
				})
			case "refresh_token":
				if r.Form.Get("refresh_token") == "revoked" {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":             "invalid_grant",
						"error_description": "refresh token was already used",
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc_2",
					"refresh_token": "ref_2",
					"expires_in":    900,
				})
			}

		case "/v0/me":
			if r.Header.Get("Authorization") != "Bearer acc_1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"handle":       "example-handle",
				"display_name": "Kara",
			})

		case "/v0/account/usage":
			if r.Header.Get("Authorization") != "Bearer acc_1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"allowed_models": []string{"v6-mini", "v6", "v6-wild"},
				"features":       []string{"stems", "speech"},
				"suno_account": map[string]any{
					"credits_remaining":          10000,
					"download_credits_remaining": 67,
					"monthly_limit":              10000,
					"monthly_usage":              250,
					"renews_on":                  "2026-12-01T00:00:00Z",
					"plan": map[string]any{
						"name":   "Premier",
						"period": "monthly",
					},
				},
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var seenProxy *url.URL
	c := newSunoMCPClient(srv.URL+"/oauth", srv.URL, func(proxyURL *url.URL) (sunoDoer, error) {
		seenProxy = proxyURL
		return &fhttp.Client{}, nil
	})
	ctx := context.Background()
	proxyURL, _ := url.Parse("socks5h://proxy.local:1080")

	cid, err := c.RegisterClient(ctx, nil, "suno2api", biz.SunoMCPDefaultRedirectURI)
	if err != nil || cid != "cid_dcr" {
		t.Fatalf("RegisterClient: cid=%q err=%v", cid, err)
	}

	tok, err := c.ExchangeCode(ctx, proxyURL, cid, "code_1", biz.SunoMCPDefaultRedirectURI, "ver_1")
	if err != nil || tok.AccessToken != "acc_1" || tok.RefreshToken != "ref_1" {
		t.Fatalf("ExchangeCode: tok=%+v err=%v", tok, err)
	}
	if seenProxy == nil || seenProxy.String() != proxyURL.String() {
		t.Fatalf("seenProxy = %v, want %v", seenProxy, proxyURL)
	}

	me, err := c.GetMe(ctx, proxyURL, tok.AccessToken)
	if err != nil || me.Handle != "example-handle" {
		t.Fatalf("GetMe: me=%+v err=%v", me, err)
	}

	usage, err := c.GetUsage(ctx, proxyURL, tok.AccessToken)
	if err != nil || usage.Tier != "Premier" || usage.Billing.Credits != 10000 || usage.Billing.BillingPeriod != "month" || len(usage.AllowedModels) != 3 {
		t.Fatalf("GetUsage: usage=%+v err=%v", usage, err)
	}

	_, err = c.RefreshToken(ctx, proxyURL, cid, "revoked")
	var uerr *biz.SunoUpstreamError
	if !errors.As(err, &uerr) || !uerr.Revoked || uerr.Code != "invalid_grant" {
		t.Fatalf("expected revoked SunoUpstreamError, got %v", err)
	}
}

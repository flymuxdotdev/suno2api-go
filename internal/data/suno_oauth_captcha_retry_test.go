package data

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// The body is the one Studio answered a tokenless submission with on
// 2026-11-26.
const tokenRefusal = `{"status_code": 422, "detail": "We couldn't verify your request. Please refresh the page and try again.", "detail_fallback": "Token validation failed.", "error_type": "token_validation_failed", "retryable": false}`

// countingCaptchaProvider solves as many times as asked and counts them.
type countingCaptchaProvider struct {
	biz.CaptchaProvider
	solves int
}

func (p *countingCaptchaProvider) Solve(ctx context.Context, cfg biz.CaptchaConfig, ch biz.CaptchaChallenge) (biz.CaptchaSolution, error) {
	p.solves++
	return p.CaptchaProvider.Solve(ctx, cfg, ch)
}

// captchaRetryStudio stands in for Studio: its preflight, and whether it
// insists on a token however the preflight went.
type captchaRetryStudio struct {
	preflightRequired bool
	insist            bool
	refuseWith        string
	posts             []any
	auths             []string
}

func (s *captchaRetryStudio) answer(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/c/check":
		_ = json.NewEncoder(w).Encode(map[string]any{"required": s.preflightRequired})
	case "/api/generate/v2/":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.posts = append(s.posts, body["token"])
		s.auths = append(s.auths, r.Header.Get("Authorization"))
		switch {
		case s.refuseWith != "":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status_code": 422, "detail": "Something about your request isn't quite right.", "error_type": "` + s.refuseWith + `"}`))
		case s.insist && body["token"] == nil:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(tokenRefusal))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "batch-1",
				"clips": []map[string]any{{"id": "clip-1", "status": "submitted"}},
			})
		}
	default:
		http.NotFound(w, r)
	}
}

// Studio's preflight only says whether a challenge is expected. It can ask
// for none and still refuse the submission for want of a token; then the
// challenge is solved and the submission made once more, and nothing else is
// retried.
func TestSunoOAuthDriverSolvesCaptchaWhenStudioInsists(t *testing.T) {
	tests := []struct {
		name              string
		preflightRequired bool
		insist            bool
		refuseWith        string
		solver            string // "enabled", "failing" or none
		wantStatus        int
		wantCode          string
		wantPosts         []any
		wantSolves        int
	}{
		{
			name:       "no challenge was expected, then Studio insisted",
			insist:     true,
			solver:     "enabled",
			wantStatus: http.StatusOK,
			wantPosts:  []any{nil, "solved-hcaptcha-tok"},
			wantSolves: 1,
		},
		{
			name:              "a token was already sent",
			preflightRequired: true,
			refuseWith:        "token_validation_failed",
			solver:            "enabled",
			wantStatus:        http.StatusServiceUnavailable,
			wantCode:          "captcha_solve_failed",
			wantPosts:         []any{"solved-hcaptcha-tok"},
			wantSolves:        1,
		},
		{
			name:       "Studio refused for another reason",
			insist:     true,
			refuseWith: "invalid_input",
			solver:     "enabled",
			wantStatus: http.StatusUnprocessableEntity,
			wantPosts:  []any{nil},
		},
		{
			name:       "no solver is configured",
			insist:     true,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "captcha_required",
			wantPosts:  []any{nil},
		},
		{
			name:       "the solver fails",
			insist:     true,
			solver:     "failing",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "captcha_solve_failed",
			wantPosts:  []any{nil},
			wantSolves: 1,
		},
		{
			name:       "retry with solved token still returns token_validation_failed",
			insist:     true,
			refuseWith: "token_validation_failed",
			solver:     "enabled",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "captcha_solve_failed",
			wantPosts:  []any{nil, "solved-hcaptcha-tok"},
			wantSolves: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			studio := &captchaRetryStudio{
				preflightRequired: tc.preflightRequired,
				insist:            tc.insist,
				refuseWith:        tc.refuseWith,
			}
			srv := httptest.NewServer(http.HandlerFunc(studio.answer))
			defer srv.Close()

			var (
				counter *countingCaptchaProvider
				solver  *biz.CaptchaSolver
			)
			switch tc.solver {
			case "enabled":
				counter = &countingCaptchaProvider{CaptchaProvider: &fakeCaptchaProvider{token: "solved-hcaptcha-tok"}}
			case "failing":
				counter = &countingCaptchaProvider{CaptchaProvider: &fakeCaptchaProvider{err: errors.New("provider down")}}
			}
			if counter != nil {
				solver = newEnabledCaptchaSolver(t, counter)
			}

			resp, err := newTestOAuthDriver(srv.URL, solver).Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				AccessToken: "jwt-1",
				Body:        []byte(`{"lyrics":"la la","style":"pop"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d body=%s, want %d", resp.StatusCode, resp.Body, tc.wantStatus)
			}
			if tc.wantCode != "" {
				var parsed struct {
					Code string `json:"code"`
				}
				_ = json.Unmarshal(resp.Body, &parsed)
				if parsed.Code != tc.wantCode {
					t.Errorf("code = %q, want %q (body=%s)", parsed.Code, tc.wantCode, resp.Body)
				}
			}
			if !reflect.DeepEqual(studio.posts, tc.wantPosts) {
				t.Errorf("submissions carried tokens %v, want %v", studio.posts, tc.wantPosts)
			}
			if counter != nil && counter.solves != tc.wantSolves {
				t.Errorf("solved %d challenges, want %d", counter.solves, tc.wantSolves)
			}
		})
	}
}

// Solving a challenge takes long enough for the token the request came with
// to expire, so the submission after it reads the account's token again.
func TestSunoOAuthDriverRereadsTheTokenAfterACaptcha(t *testing.T) {
	for _, tc := range []struct {
		name   string
		studio *captchaRetryStudio
	}{
		{"the preflight asked for a challenge", &captchaRetryStudio{preflightRequired: true}},
		{"Studio insisted after a tokenless submission", &captchaRetryStudio{insist: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(tc.studio.answer))
			defer srv.Close()
			solver := newEnabledCaptchaSolver(t, &fakeCaptchaProvider{token: "solved-hcaptcha-tok"})
			resp, err := newTestOAuthDriver(srv.URL, solver).Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				AccessToken: "jwt-old",
				FreshToken:  func(context.Context) (string, error) { return "jwt-new", nil },
				Body:        []byte(`{"lyrics":"la la","style":"pop"}`),
			})
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("Forward = %v, %v", resp, err)
			}
			last := tc.studio.auths[len(tc.studio.auths)-1]
			if last != "Bearer jwt-new" {
				t.Fatalf("the submission after the challenge carried %q; auths=%v", last, tc.studio.auths)
			}
		})
	}
}

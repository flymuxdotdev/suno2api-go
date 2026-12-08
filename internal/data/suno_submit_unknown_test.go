package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// generateAnswerServer answers /api/generate/v2/ with whatever answer writes.
func generateAnswerServer(t *testing.T, answer func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			answer(w)
		default:
			http.NotFound(w, r)
		}
	}))
}

func assertSubmitUnknown(t *testing.T, resp *biz.SunoUpstreamResponse, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("Forward error = %v; want a 502 submit_unknown answer", err)
	}
	if resp == nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("Forward = %+v; want 502", resp)
	}
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	if out.Code != biz.SunoCodeSubmitUnknown {
		t.Fatalf("code = %q (body %s); want %q", out.Code, resp.Body, biz.SunoCodeSubmitUnknown)
	}
}

// A 2xx from /api/generate/v2/ means Suno took the generation and its
// credits. However little of the answer can be used, it is submit_unknown,
// never a network fault the account would be cooled down for.
func TestSubmitGenerateUnusableAcceptanceIsSubmitUnknown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(w http.ResponseWriter)
	}{
		{"undecodable", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"id":"b","clips":"x"}`)) }},
		{"no clips", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"id":"b","clips":[]}`)) }},
		{"clips without ids", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"id":"b","clips":[{"id":"","status":"submitted"},{"id":" ","status":"submitted"}]}`))
		}},
		{"body cut off", func(w http.ResponseWriter) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				panic("no hijacker")
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				panic(err)
			}
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"id\":\"b\",\"clips\":[")
			_ = buf.Flush()
			_ = conn.Close()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := generateAnswerServer(t, tc.answer)
			defer srv.Close()
			resp, err := newTestOAuthDriver(srv.URL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				ContentType: "application/json",
				AccessToken: "jwt-1",
				Body:        []byte(`{"description":"calm lo-fi piano","model":"v5"}`),
			})
			assertSubmitUnknown(t, resp, err)
		})
	}
}

func TestCreateStemsWithoutStemsIsSubmitUnknown(t *testing.T) {
	srv := generateAnswerServer(t, func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"id":"grp-1","clips":[]}`))
	})
	defer srv.Close()
	resp, err := newTestOAuthDriver(srv.URL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/stems",
		AccessToken: "jwt-1",
		Body:        []byte(`{"mode":"two"}`),
	})
	assertSubmitUnknown(t, resp, err)
}

// The feed read-back that sorts samples out is made with a fresh token: a
// captcha solve or a slow generation may have outlasted the one the
// submission went out with, and a refused read-back would throw away clips
// Suno already charged.
func TestPreviewReadBackUsesAFreshToken(t *testing.T) {
	for _, tc := range []struct {
		name              string
		preflightRequired bool
	}{
		{"after a captcha", true},
		{"without a captcha", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var feedAuths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/c/check":
					_ = json.NewEncoder(w).Encode(map[string]any{"required": tc.preflightRequired})
				case "/api/generate/v2/":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-1", "batch_size": 2, "clips": []map[string]any{
						bareClip("p1"), bareClip("p2"), bareClip("g1"), bareClip("g2"),
					}})
				case "/api/feed/v3":
					feedAuths = append(feedAuths, r.Header.Get("Authorization"))
					_ = json.NewEncoder(w).Encode(map[string]any{"clips": []map[string]any{
						previewClip("p1"), previewClip("p2"), genClip("g1"), genClip("g2"),
					}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			var solver *biz.CaptchaSolver
			if tc.preflightRequired {
				solver = newEnabledCaptchaSolver(t, &fakeCaptchaProvider{token: "solved-hcaptcha-tok"})
			}
			resp, err := newTestOAuthDriver(srv.URL, solver).Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:      http.MethodPost,
				Path:        "/v0/audio",
				ContentType: "application/json",
				AccessToken: "jwt-old",
				FreshToken:  func(context.Context) (string, error) { return "jwt-new", nil },
				Body:        []byte(`{"description":"calm lo-fi piano","model":"v6-mini"}`),
			})
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("Forward = %+v, %v", resp, err)
			}
			if len(feedAuths) != 1 || feedAuths[0] != "Bearer jwt-new" {
				t.Fatalf("feed read-back auths = %v; want one with the fresh token", feedAuths)
			}
		})
	}
}

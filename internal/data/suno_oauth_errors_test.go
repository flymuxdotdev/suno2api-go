package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// The error bodies are the ones Studio answered with on 2026-11-26.
func TestPassthroughStudioError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		raw    string
		want   string
	}{
		{
			name:   "a refusal with a plainer reason attached",
			status: http.StatusBadRequest,
			raw:    `{"status_code": 400, "detail": "Something about your request isn't quite right. Please check your inputs and try again.", "detail_fallback": "Invalid request. Inconsistent task and generation params", "error_type": "invalid_input", "retryable": false}`,
			want:   "Something about your request isn't quite right. Please check your inputs and try again. (Invalid request. Inconsistent task and generation params)",
		},
		{
			name:   "a failed validation names the field",
			status: http.StatusUnprocessableEntity,
			raw:    `{"detail": [{"type": "literal_error", "loc": ["body", "params", "task"], "msg": "Input should be 'extend', 'upload_extend', 'infill', 'fixed_infill', 'infill_intro', 'infill_outro', 'cover', 'concat' or ''", "ctx": {"expected": "'extend', 'upload_extend'"}}]}`,
			want:   "body.params.task: Input should be 'extend', 'upload_extend', 'infill', 'fixed_infill', 'infill_intro', 'infill_outro', 'cover', 'concat' or ''",
		},
		{
			name:   "several failed fields are joined",
			status: http.StatusUnprocessableEntity,
			raw:    `{"detail": [{"type": "missing", "loc": ["body", "continue_at"], "msg": "Field required"}, {"type": "literal_error", "loc": ["body", "params", "mv"], "msg": "Input should be 'chirp-hawk'"}]}`,
			want:   "body.continue_at: Field required; body.params.mv: Input should be 'chirp-hawk'",
		},
		{
			name:   "the same reason twice is said once",
			status: http.StatusBadRequest,
			raw:    `{"detail": "Invalid request.", "detail_fallback": "Invalid request."}`,
			want:   "Invalid request.",
		},
		{
			name:   "only the plainer reason",
			status: http.StatusUnprocessableEntity,
			raw:    `{"detail_fallback": "Token validation failed.", "error_type": "token_validation_failed"}`,
			want:   "Token validation failed.",
		},
		{
			name:   "an older shape",
			status: http.StatusPaymentRequired,
			raw:    `{"detail": "You have run out of credits.", "error": "insufficient credits"}`,
			want:   "You have run out of credits.",
		},
		{
			name:   "an error string only",
			status: http.StatusForbidden,
			raw:    `{"error": "no permission"}`,
			want:   "no permission",
		},
		{
			name:   "nothing to say",
			status: http.StatusNotFound,
			raw:    `{"detail": null}`,
			want:   http.StatusText(http.StatusNotFound),
		},
		{
			name:   "not JSON",
			status: http.StatusBadGateway,
			raw:    `<html>bad gateway</html>`,
			want:   http.StatusText(http.StatusBadGateway),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := passthroughStudioError(tc.status, []byte(tc.raw))
			if resp.StatusCode != tc.status {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			var out struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(resp.Body, &out); err != nil {
				t.Fatal(err)
			}
			if out.Error != tc.want {
				t.Errorf("error = %q, want %q", out.Error, tc.want)
			}
		})
	}
}

// The codes clients sort on are made from the status as before.
func TestPassthroughStudioErrorCodes(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusUnauthorized:        "unauthorized",
		http.StatusForbidden:           "forbidden",
		http.StatusNotFound:            "not_found",
		http.StatusTooManyRequests:     "rate_limited",
		http.StatusPaymentRequired:     "insufficient_credits",
		http.StatusBadRequest:          "invalid_request",
		http.StatusUnprocessableEntity: "invalid_request",
		http.StatusInternalServerError: "upstream_error",
	} {
		resp := passthroughStudioError(status, []byte(`{"detail": "no."}`))
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(resp.Body, &out)
		if out.Code != want {
			t.Errorf("status %d: code = %q, want %q", status, out.Code, want)
		}
	}
}

// A long list of what a field should have been is cut short, not dropped.
func TestPassthroughStudioErrorTruncates(t *testing.T) {
	long := strings.Repeat("'task_value_', ", 100)
	resp := passthroughStudioError(http.StatusUnprocessableEntity, []byte(`{"detail": [{"loc": ["body", "params", "task"], "msg": "Input should be `+long+`or ''"}]}`))
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	r := []rune(out.Error)
	if len(r) != maxStudioErrorRunes+1 || !strings.HasSuffix(out.Error, "…") || !strings.HasPrefix(out.Error, "body.params.task: Input should be 'task_value_'") {
		t.Errorf("error is %d runes long: %q…", len(r), string(r[:60]))
	}
}

// What Studio answers a refused generation reaches the client in Studio's
// own words, so that the field it objects to can be seen. The body is the
// one Studio gave a submission whose task was not on its list (2026-11-26).
func TestSunoOAuthDriverPassesAValidationRefusalThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status_code": 422, "detail": [{"type": "literal_error", "loc": ["body", "params", "task"], "msg": "Input should be 'extend', 'upload_extend', 'infill', 'fixed_infill', 'infill_intro', 'infill_outro', 'cover_infill', 'cover_extend', 'artist_infill', 'artist_consistency', 'cover', 'image_to_song', 'video_to_song', 'concat', 'concat_infilling', 'upsample', 'twitter_to_song', 'artist_cover', 'vox_cover', 'artist_extend', 'vox_extend', 'artist_cover_extend', 'vox', 'artist_vox', 'stem', 'gen_stem', 'generate', 'nonauth_preview', 'fast_nonauth_preview', 'holiday_card', 'pre_gen_song_d0', 'multi_artist_consistency', 'playlist_condition', 'underpainting', 'overpainting', 'stem_condition', 'cover_stem_condition', 'artist_stem_condition', 'stem_infill', 'stem_condition_infill', 'sample_condition', 'mashup_condition', 'chop_sample_condition', 'sum', 'sound', 'stacked', 'agentic_instant', 'agentic_thinking', 'audio_message_text', 'audio_message_cover', 'midi_condition', 'midi_stem_condition', 'midi_condition_infill' or ''"}], "ctx": {"expected": "…"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	resp, err := newTestOAuthDriver(srv.URL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		Body:        []byte(`{"lyrics":"la la","style":"pop"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	if resp.StatusCode != http.StatusUnprocessableEntity || out.Code != "invalid_request" ||
		!strings.Contains(out.Error, "body.params.task: Input should be 'extend'") {
		t.Errorf("answer = %d %s; want 422 invalid_request naming params.task", resp.StatusCode, resp.Body)
	}
}

func TestSunoOAuthDriverDetectsCloudflareWAFChallenge(t *testing.T) {
	// 1. cf-mitigated: challenge header on 403 -> 503 waf_challenge.
	srvHeader := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><body>blocked</body></html>`))
		}
	}))
	defer srvHeader.Close()

	resp, err := newTestOAuthDriver(srvHeader.URL, nil).Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		Body:        []byte(`{"lyrics":"hi","style":"pop"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	if resp.StatusCode != http.StatusServiceUnavailable || out.Code != biz.SunoCodeWAFChallenge {
		t.Fatalf("cf-mitigated 403 = %d %s; want 503 %s", resp.StatusCode, resp.Body, biz.SunoCodeWAFChallenge)
	}

	// 2. Cloudflare HTML challenge markers without header -> 503 waf_challenge via passthroughStudioError.
	html := `<!DOCTYPE html><html><head><title>Just a moment...</title></head><body><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></body></html>`
	resp2 := passthroughStudioError(http.StatusForbidden, []byte(html))
	out.Code = ""
	_ = json.Unmarshal(resp2.Body, &out)
	if resp2.StatusCode != http.StatusServiceUnavailable || out.Code != biz.SunoCodeWAFChallenge {
		t.Fatalf("cf html challenge = %d %s; want 503 %s", resp2.StatusCode, resp2.Body, biz.SunoCodeWAFChallenge)
	}
}

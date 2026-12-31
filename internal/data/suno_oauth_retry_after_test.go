package data

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
)

func TestParseRateLimitRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	cases := []struct {
		name    string
		headers map[string]string
		want    time.Duration
	}{
		{
			name:    "empty headers",
			headers: map[string]string{},
			want:    0,
		},
		{
			name:    "Retry-After delta seconds",
			headers: map[string]string{"Retry-After": "45"},
			want:    45 * time.Second,
		},
		{
			name:    "Retry-After HTTP date",
			headers: map[string]string{"Retry-After": now.Add(90 * time.Second).Format(http.TimeFormat)},
			want:    90 * time.Second,
		},
		{
			name:    "Retry-After-Seconds",
			headers: map[string]string{"Retry-After-Seconds": "30"},
			want:    30 * time.Second,
		},
		{
			name:    "Retry-After-Ms",
			headers: map[string]string{"Retry-After-Ms": "15500"},
			want:    15500 * time.Millisecond,
		},
		{
			name:    "X-Ms-Retry-After-MS",
			headers: map[string]string{"X-Ms-Retry-After-MS": "12000"},
			want:    12 * time.Second,
		},
		{
			name:    "RateLimit-Reset delta seconds",
			headers: map[string]string{"RateLimit-Reset": "25"},
			want:    25 * time.Second,
		},
		{
			name:    "RateLimit-Reset unix seconds",
			headers: map[string]string{"RateLimit-Reset": fmt.Sprintf("%d", now.Add(75*time.Second).Unix())},
			want:    75 * time.Second,
		},
		{
			name:    "RateLimit-Reset fractional unix seconds",
			headers: map[string]string{"RateLimit-Reset": fmt.Sprintf("%d.5", now.Add(75*time.Second).Unix())},
			want:    75500 * time.Millisecond,
		},
		{
			name:    "RateLimit-Reset unix millis",
			headers: map[string]string{"RateLimit-Reset": fmt.Sprintf("%d", now.Add(40*time.Second).UnixMilli())},
			want:    40 * time.Second,
		},
		{
			name:    "X-RateLimit-Reset-After float delta",
			headers: map[string]string{"X-RateLimit-Reset-After": "18.5"},
			want:    18500 * time.Millisecond,
		},
		{
			name:    "X-RateLimit-Reset-After HTTP date",
			headers: map[string]string{"X-RateLimit-Reset-After": now.Add(22 * time.Second).Format(http.TimeFormat)},
			want:    22 * time.Second,
		},
		{
			name:    "X-RateLimit-Reset unix seconds",
			headers: map[string]string{"X-RateLimit-Reset": fmt.Sprintf("%d", now.Add(50*time.Second).Unix())},
			want:    50 * time.Second,
		},
		{
			name:    "X-Rate-Limit-Reset delta",
			headers: map[string]string{"X-Rate-Limit-Reset": "17"},
			want:    17 * time.Second,
		},
		{
			name: "precedence Retry-After wins over RateLimit-Reset",
			headers: map[string]string{
				"Retry-After":     "12",
				"RateLimit-Reset": "99",
			},
			want: 12 * time.Second,
		},
		{
			name: "past HTTP date falls through to lower-precedence valid header",
			headers: map[string]string{
				"Retry-After":     now.Add(-10 * time.Second).Format(http.TimeFormat),
				"RateLimit-Reset": "33",
			},
			want: 33 * time.Second,
		},
		{
			name: "zero and NaN and Inf fall through to valid header",
			headers: map[string]string{
				"Retry-After":         "0",
				"Retry-After-Seconds": "NaN",
				"Retry-After-Ms":      "+Inf",
				"RateLimit-Reset":     "21",
			},
			want: 21 * time.Second,
		},
		{
			name:    "huge float seconds clamped without overflow",
			headers: map[string]string{"Retry-After": "1e30"},
			want:    maxParsedRetryAfter,
		},
		{
			name:    "huge milliseconds clamped without overflow",
			headers: map[string]string{"Retry-After-Ms": "999999999999999999999"},
			want:    maxParsedRetryAfter,
		},
		{
			name: "past HTTP date alone returns zero",
			headers: map[string]string{
				"Retry-After": now.Add(-10 * time.Second).Format(http.TimeFormat),
			},
			want: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := fhttp.Header{}
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			got := parseRateLimitRetryAfter(h, now)
			if got != tc.want {
				t.Fatalf("parseRateLimitRetryAfter(%v) = %v, want %v", tc.headers, got, tc.want)
			}
		})
	}
}

func TestSunoOAuthDriverForwardPropagatesRetryAfterOn429(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "37")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"Too Many Requests"}`))
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Account:     &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
		AccessToken: "jwt-token",
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"ambient"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d want 429", resp.StatusCode)
	}
	if resp.RetryAfter != 37*time.Second {
		t.Fatalf("RetryAfter=%v want 37s", resp.RetryAfter)
	}
}

func TestSunoOAuthDriverTruncated429BodyPreserves429AndRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate/v2/" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("hijacker unsupported")
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		// Advertise Content-Length: 100 with Retry-After: 44, then close early.
		_, _ = buf.WriteString("HTTP/1.1 429 Too Many Requests\r\nContent-Type: application/json\r\nRetry-After: 44\r\nContent-Length: 100\r\n\r\n{\"detail\":\"cut")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Account:     &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
		AccessToken: "jwt-token",
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"ambient"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("truncated 429 mislabeled as status=%d body=%s; want 429", resp.StatusCode, resp.Body)
	}
	if resp.RetryAfter != 44*time.Second {
		t.Fatalf("RetryAfter=%v want 44s", resp.RetryAfter)
	}
}

func TestSunoOAuthDriverTranscribeMIDIPropagatesRetryAfterOn429(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("RateLimit-Reset", "28")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"Too Many Requests"}`))
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	_, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{
		Account:     &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
		AccessToken: "jwt-token",
	}, "clip-midi-1")
	if err == nil {
		t.Fatal("expected 429 error from TranscribeMIDI")
	}
	var up *biz.SunoUpstreamError
	if !errors.As(err, &up) {
		t.Fatalf("expected *biz.SunoUpstreamError, got %T (%v)", err, err)
	}
	if up.StatusCode != http.StatusTooManyRequests || up.RetryAfter != 28*time.Second {
		t.Fatalf("got status=%d RetryAfter=%v; want 429, 28s", up.StatusCode, up.RetryAfter)
	}
}

func TestSunoOAuthDriverRetryAfterSinkResetsOnSubsequentResponse(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// Preflight returns 429 with Retry-After, then actual generate returns 422.
			w.Header().Set("Retry-After", "55")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"preflight rate limited"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":"moderation"}`))
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Account:     &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
		AccessToken: "jwt-token",
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"ambient"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d want 422", resp.StatusCode)
	}
	if resp.RetryAfter != 0 {
		t.Fatalf("stale RetryAfter=%v leaked onto 422 response; want 0", resp.RetryAfter)
	}
}

func TestSunoOAuthDriverVoiceCallPropagatesRetryAfterOn429(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "41")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"Too Many Requests"}`))
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	_, err := drv.ListVoicePersonas(context.Background(), biz.SunoUpstreamRequest{
		Account:     &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
		AccessToken: "jwt-token",
	})
	if err == nil {
		t.Fatal("expected 429 error from ListVoicePersonas")
	}
	var up *biz.SunoUpstreamError
	if !errors.As(err, &up) {
		t.Fatalf("expected *biz.SunoUpstreamError, got %T (%v)", err, err)
	}
	if up.StatusCode != http.StatusTooManyRequests || up.RetryAfter != 41*time.Second {
		t.Fatalf("got status=%d RetryAfter=%v; want 429, 41s", up.StatusCode, up.RetryAfter)
	}
}

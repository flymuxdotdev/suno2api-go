package data

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func makeTinyWAV(channels int) []byte {
	samples := make([]float64, 441*channels)
	for i := range samples {
		samples[i] = 0.25
	}
	return encodePCM16WAV(samples, 44100, channels)
}

func TestOAuthDriverExportWAVPaths(t *testing.T) {
	tinyWAV := makeTinyWAV(2)

	t.Run("path A wav_file already ready returns lossless ok", func(t *testing.T) {
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/gen/clip-a/wav_file/":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"wav_file_url":"` + srvURL + `/cdn/clip-a.wav"}`))
			case "/cdn/clip-a.wav":
				w.Header().Set("Content-Type", "audio/wav")
				_, _ = w.Write(tinyWAV)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		drv := newTestOAuthDriver(srv.URL, nil)
		res, err := drv.ExportWAV(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-1"}, "clip-a")
		if err != nil {
			t.Fatalf("ExportWAV: %v", err)
		}
		if res.Status != "ok" || len(res.WAV) != len(tinyWAV) || string(res.WAV[0:4]) != "RIFF" {
			t.Fatalf("unexpected res: status=%s len=%d", res.Status, len(res.WAV))
		}
	})

	t.Run("path A triggers convert_wav and returns processing", func(t *testing.T) {
		var convCalled atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/gen/clip-b/wav_file/":
				_, _ = w.Write([]byte(`{}`))
			case r.Method == http.MethodPost && r.URL.Path == "/api/gen/clip-b/convert_wav/":
				convCalled.Store(true)
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		res, err := drv.ExportWAV(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-1"}, "clip-b")
		if err != nil {
			t.Fatalf("ExportWAV: %v", err)
		}
		if !convCalled.Load() || res.Status != "processing" {
			t.Fatalf("convCalled=%v status=%s; want true, processing", convCalled.Load(), res.Status)
		}
	})

	t.Run("path B download authorize + download clip fallback", func(t *testing.T) {
		var authorized atomic.Bool
		var gotAuthBody string
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/gen/clip-c/wav_file/":
				http.NotFound(w, r)
			case r.Method == http.MethodGet && r.URL.Path == "/api/download/clip/clip-c" && r.URL.Query().Get("format") == "wav":
				w.Header().Set("Content-Type", "application/json")
				if !authorized.Load() {
					_, _ = w.Write([]byte(`{"ok":false,"reason":"not_authorized"}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"download_url":"` + srvURL + `/cdn/clip-c.wav"}`))
			case r.Method == http.MethodPost && r.URL.Path == "/api/download/authorize":
				raw, _ := io.ReadAll(r.Body)
				gotAuthBody = string(raw)
				authorized.Store(true)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true,"already_unlocked":false,"credit_deducted":true}`))
			case r.URL.Path == "/cdn/clip-c.wav":
				w.Header().Set("Content-Type", "audio/wav")
				_, _ = w.Write(tinyWAV)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		drv := newTestOAuthDriver(srv.URL, nil)
		res, err := drv.ExportWAV(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-1"}, "clip-c")
		if err != nil {
			t.Fatalf("ExportWAV: %v", err)
		}
		if res.Status != "ok" || len(res.WAV) != len(tinyWAV) {
			t.Fatalf("unexpected res: status=%s len=%d", res.Status, len(res.WAV))
		}
		wantAuth := `{"item_id":"clip-c","item_type":"clip","surface":"library"}`
		if gotAuthBody != wantAuth {
			t.Fatalf("authorize body = %s; want %s", gotAuthBody, wantAuth)
		}
	})

	t.Run("path B quota exhausted classifies cleanly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/gen/clip-q/wav_file/":
				http.NotFound(w, r)
			case "/api/download/clip/clip-q":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":false,"reason":"not_authorized"}`))
			case "/api/download/authorize":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":false,"reason":"download_limit_reached"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		res, err := drv.ExportWAV(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-1"}, "clip-q")
		if err != nil {
			t.Fatalf("ExportWAV: %v", err)
		}
		if res.Status != "quota_exhausted" {
			t.Fatalf("status=%s; want quota_exhausted", res.Status)
		}
	})
}

func TestOAuthDriverFetchExternalClipAudio(t *testing.T) {
	tinyWAV := makeTinyWAV(2)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/feed/v3":
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			if string(raw) != "" && containsClip(string(raw), "ext-1") {
				_, _ = w.Write([]byte(`{"clips":[{"id":"ext-1","title":"Migrated Song","status":"complete","audio_url":"` + srvURL + `/api/forbidden/ext-1.mp3","media_urls":[{"content_type":"m4a-opus","url":"` + srvURL + `/cdn/ext-1.wav"}]}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"clips":[]}`))
		case r.URL.Path == "/cdn/ext-1.wav":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(tinyWAV)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	drv := newTestOAuthDriver(srv.URL, nil)
	res, err := drv.FetchExternalClipAudio(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-other"}, "ext-1")
	if err != nil {
		t.Fatalf("FetchExternalClipAudio: %v", err)
	}
	if res.Status != "complete" || res.Title != "Migrated Song" || len(res.Audio) != len(tinyWAV) {
		t.Fatalf("unexpected external fetch res: status=%s title=%q bytes=%d", res.Status, res.Title, len(res.Audio))
	}

	miss, err := drv.FetchExternalClipAudio(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-other"}, "missing-id")
	if err != nil {
		t.Fatalf("FetchExternalClipAudio missing: %v", err)
	}
	if miss.Status != "not_found" {
		t.Fatalf("missing status=%s; want not_found", miss.Status)
	}
}

func containsClip(s, id string) bool {
	return len(s) > 0 && len(id) > 0 && (func() bool {
		for i := 0; i+len(id) <= len(s); i++ {
			if s[i:i+len(id)] == id {
				return true
			}
		}
		return false
	})()
}

func TestAudioConverterToStereoWAVPreservesStereo(t *testing.T) {
	in := makeTinyWAV(2)
	conv := NewAudioConverter()
	out, err := conv.ToStereoWAV(context.Background(), in, ".wav")
	if err != nil {
		t.Fatalf("ToStereoWAV: %v", err)
	}
	if len(out) < 44 || string(out[0:4]) != "RIFF" || string(out[8:12]) != "WAVE" {
		t.Fatalf("invalid WAV header: len=%d", len(out))
	}
	ch := binary.LittleEndian.Uint16(out[22:24])
	sr := binary.LittleEndian.Uint32(out[24:28])
	if ch != 2 || sr != 44100 {
		t.Fatalf("got channels=%d sampleRate=%d; want 2, 44100", ch, sr)
	}
	if len(out) != len(in) {
		t.Fatalf("streaming WAV len=%d; want %d", len(out), len(in))
	}
}

func TestToStereoWAVRejectsDurationOverflow(t *testing.T) {
	// 1 second of 44.1 kHz stereo PCM (44100 frames).
	samples := make([]float64, 44100*2)
	in := encodePCM16WAV(samples, 44100, 2)

	// Fits exactly within 1.0s limit -> succeeds.
	if _, err := toStereoWAVWithLimit(context.Background(), in, ".wav", 1.0); err != nil {
		t.Fatalf("exact limit failed: %v", err)
	}
	// Exceeds 0.5s limit -> must fail rather than silently truncating.
	if _, err := toStereoWAVWithLimit(context.Background(), in, ".wav", 0.5); err == nil {
		t.Fatal("expected error when audio exceeds transcode duration limit, got nil")
	}
}

func TestClassifyWAVDenial(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus string // "" means nil (transient error)
	}{
		{"429 rate limit must be transient", http.StatusTooManyRequests, `{"detail":"rate limit exceeded"}`, ""},
		{"502 upstream error must be transient", http.StatusBadGateway, `{"detail":"quota service unavailable"}`, ""},
		{"401 unauthorized must be transient", http.StatusUnauthorized, `{"detail":"token expired"}`, ""},
		{"402 payment required cools quota", http.StatusPaymentRequired, `{"detail":"monthly download limit reached"}`, "quota_exhausted"},
		{"403 quota message cools quota", http.StatusForbidden, `{"detail":"monthly download quota exceeded"}`, "quota_exhausted"},
		{"403 upgrade plan cools unavailable", http.StatusForbidden, `{"detail":"upgrade to pro plan for WAV downloads"}`, "unavailable"},
		{"403 per-clip no_permission does not cool account", http.StatusForbidden, `{"detail":"no_permission"}`, "clip_unavailable"},
		{"403 cloudflare html challenge must be transient", http.StatusForbidden, `<html><title>Just a moment...</title><body>Attention Required! | Cloudflare</body></html>`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyWAVDenial(tc.status, []byte(tc.body))
			if tc.wantStatus == "" {
				if got != nil {
					t.Fatalf("classifyWAVDenial(%d, %s) = %+v; want nil", tc.status, tc.body, got)
				}
				return
			}
			if got == nil || got.Status != tc.wantStatus {
				t.Fatalf("classifyWAVDenial(%d, %s) = %+v; want status=%q", tc.status, tc.body, got, tc.wantStatus)
			}
		})
	}
}

func TestClassifyDownloadReason(t *testing.T) {
	if got := classifyDownloadReason("service_busy", "try again later"); got != nil {
		t.Fatalf("unknown reason should return nil (transient retry), got %+v", got)
	}
	if got := classifyDownloadReason("no_permission", ""); got == nil || got.Status != "clip_unavailable" {
		t.Fatalf("no_permission = %+v; want clip_unavailable", got)
	}
	if got := classifyDownloadReason("download_limit", "monthly download quota exceeded"); got == nil || got.Status != "quota_exhausted" {
		t.Fatalf("download_limit = %+v; want quota_exhausted", got)
	}
	if got := classifyDownloadReason("requires_subscription", "upgrade to pro plan"); got == nil || got.Status != "unavailable" {
		t.Fatalf("requires_subscription = %+v; want unavailable", got)
	}
}

func TestOAuthDriverStructuredMediaAndStudioErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/feed/v3":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"token expired"}`))
		case "/api/mango/rights":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
		case "/api/gen/clip-401/wav_file/":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"token expired"}`))
		case "/cdn/missing.m4a":
			w.WriteHeader(http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	ctx := context.Background()

	// 1. fetchStudioClip surfaces 401 as *biz.SunoUpstreamError instead of nil/not_found.
	doer, err := drv.doerFor(nil)
	if err != nil {
		t.Fatalf("doerFor: %v", err)
	}
	if _, err := drv.fetchStudioClip(ctx, doer, "jwt", "clip-1"); biz.SunoUpstreamStatus(err) != http.StatusUnauthorized {
		t.Fatalf("fetchStudioClip(401) err = %v; want *biz.SunoUpstreamError 401", err)
	}

	// 2. fetchRights surfaces 429 as *biz.SunoUpstreamError.
	if _, err := drv.fetchRights(ctx, doer, "jwt", "clip-1"); biz.SunoUpstreamStatus(err) != http.StatusTooManyRequests {
		t.Fatalf("fetchRights(429) err = %v; want *biz.SunoUpstreamError 429", err)
	}

	// 3. ExportWAV surfaces 401 as *biz.SunoUpstreamError.
	if _, err := drv.ExportWAV(ctx, biz.SunoUpstreamRequest{AccessToken: "jwt"}, "clip-401"); biz.SunoUpstreamStatus(err) != http.StatusUnauthorized {
		t.Fatalf("ExportWAV(401) err = %v; want *biz.SunoUpstreamError 401", err)
	}

	// 4. getValidatedMedia wraps disallowed URL host in biz.ErrSunoMediaInvalid.
	strictDrv := newTestOAuthDriver(srv.URL, nil)
	strictDrv.allowAnyMediaHost = false
	if _, _, err := strictDrv.getValidatedMedia(ctx, doer, "https://evil.example.com/a.m4a", 1024, "audio"); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("getValidatedMedia(disallowed host) err = %v; want wrapped biz.ErrSunoMediaInvalid", err)
	}

	// 5. getValidatedMedia returns *biz.SunoUpstreamError on CDN 404.
	if _, _, err := drv.getValidatedMedia(ctx, doer, srv.URL+"/cdn/missing.m4a", 1024, "audio"); biz.SunoUpstreamStatus(err) != http.StatusNotFound {
		t.Fatalf("getValidatedMedia(404) err = %v; want *biz.SunoUpstreamError 404", err)
	}
}

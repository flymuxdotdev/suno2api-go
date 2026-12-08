package data

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestAndroidLyricsSpecMarshalJSONOrder(t *testing.T) {
	b, err := json.Marshal(androidLyricsSpec{
		Prompt: "summer ocean breeze",
		Tags:   "indie pop",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"prompt":"summer ocean breeze","gen_type":"full","tags":"indie pop","make_instrumental":false}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", string(b), want)
	}

	// Empty tags must be omitted (explicitNulls=false), defaults preserved.
	b2, err := json.Marshal(androidLyricsSpec{
		Prompt:           "rain",
		GenType:          "custom",
		MakeInstrumental: true,
	})
	if err != nil {
		t.Fatalf("marshal2: %v", err)
	}
	want2 := `{"prompt":"rain","gen_type":"custom","make_instrumental":true}`
	if string(b2) != want2 {
		t.Fatalf("got  %s\nwant %s", string(b2), want2)
	}
}

func TestOAuthDriverCreateLyricsSyncFlow(t *testing.T) {
	var pollCount atomic.Int32
	var gotSubmitBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/generate/lyrics/":
			raw, _ := io.ReadAll(r.Body)
			gotSubmitBody = string(raw)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"lyr-req-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/generate/lyrics/lyr-req-1":
			n := pollCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n < 3 {
				_, _ = w.Write([]byte(`{"title":"","text":"","status":"running","error_message":null}`))
				return
			}
			_, _ = w.Write([]byte(`{"title":"Midnight Waves","text":"[Verse 1]\nMoonlight on the bay","status":"complete","error_message":null}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	drv.lyricsPollEvery = time.Millisecond
	drv.lyricsPollMax = 2 * time.Second

	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/lyrics",
		AccessToken: "jwt-1",
		Body:        []byte(`{"prompt":"song about midnight waves","style":"synthpop"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
	}
	wantSubmit := `{"prompt":"song about midnight waves","gen_type":"full","tags":"synthpop","make_instrumental":false}`
	if gotSubmitBody != wantSubmit {
		t.Fatalf("submit body=%s want %s", gotSubmitBody, wantSubmit)
	}
	if pollCount.Load() != 3 {
		t.Fatalf("pollCount=%d want 3", pollCount.Load())
	}

	var out struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if out.Title != "Midnight Waves" || out.Text != "[Verse 1]\nMoonlight on the bay" {
		t.Fatalf("unexpected lyrics response: %+v", out)
	}
}

func TestOAuthDriverCreateLyricsErrorAndTimeout(t *testing.T) {
	t.Run("upstream rejection returns 422", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/generate/lyrics/":
				_, _ = w.Write([]byte(`{"id":"lyr-err-1"}`))
			case "/api/generate/lyrics/lyr-err-1":
				_, _ = w.Write([]byte(`{"title":"","text":"","status":"error","error_message":"Flagged content"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		drv.lyricsPollEvery = time.Millisecond
		drv.lyricsPollMax = time.Second

		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			AccessToken: "jwt-1",
			Body:        []byte(`{"prompt":"bad"}`),
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("status=%d want 422 body=%s", resp.StatusCode, string(resp.Body))
		}
	})

	t.Run("poll timeout returns 504", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/generate/lyrics/":
				_, _ = w.Write([]byte(`{"id":"lyr-slow"}`))
			case "/api/generate/lyrics/lyr-slow":
				_, _ = w.Write([]byte(`{"title":"","text":"","status":"running"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		drv.lyricsPollEvery = 5 * time.Millisecond
		drv.lyricsPollMax = 15 * time.Millisecond

		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			AccessToken: "jwt-1",
			Body:        []byte(`{"prompt":"slow"}`),
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusGatewayTimeout {
			t.Fatalf("status=%d want 504 body=%s", resp.StatusCode, string(resp.Body))
		}
	})

	t.Run("submit 429 passes through for gateway failover", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			AccessToken: "jwt-1",
			Body:        []byte(`{"prompt":"hello"}`),
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status=%d want 429 body=%s", resp.StatusCode, string(resp.Body))
		}
	})
}

func TestOAuthDriverGetAudioWaveform(t *testing.T) {
	t.Run("primary aligned_lyrics v2 waveform_data", func(t *testing.T) {
		var aggCalled atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/gen/clip-1/aligned_lyrics/v2":
				_, _ = w.Write([]byte(`{"aligned_words":[],"waveform_data":[0.1,0.5,0.9]}`))
			case "/api/processed_clip/clip-1/waveform-aggregates":
				aggCalled.Store(true)
				_, _ = w.Write([]byte(`{"amplitudes":[0.2]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodGet,
			Path:        "/v0/audio/clip-1/waveform",
			AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
		}
		if aggCalled.Load() {
			t.Fatal("expected secondary waveform-aggregates endpoint not to be called when v2 succeeds")
		}
		var out struct {
			AudioID  string    `json:"audio_id"`
			Status   string    `json:"status"`
			Waveform []float64 `json:"waveform"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.AudioID != "clip-1" || out.Status != "complete" || len(out.Waveform) != 3 || out.Waveform[2] != 0.9 {
			t.Fatalf("unexpected waveform response: %+v", out)
		}
	})

	t.Run("fallback to processed_clip waveform-aggregates when v2 returns 404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/gen/clip-2/aligned_lyrics/v2":
				http.NotFound(w, r)
			case "/api/processed_clip/clip-2/waveform-aggregates":
				_, _ = w.Write([]byte(`{"amplitudes":[0.25,0.75]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodGet,
			Path:        "/v0/audio/clip-2/waveform",
			AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		var out struct {
			Status   string    `json:"status"`
			Waveform []float64 `json:"waveform"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Status != "complete" || len(out.Waveform) != 2 || out.Waveform[1] != 0.75 {
			t.Fatalf("unexpected fallback waveform: %+v", out)
		}
	})

	t.Run("unavailable when both endpoints lack waveform data", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodGet,
			Path:        "/v0/audio/clip-3/waveform",
			AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
		}
		var out struct {
			AudioID  string    `json:"audio_id"`
			Status   string    `json:"status"`
			Waveform []float64 `json:"waveform"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.AudioID != "clip-3" || out.Status != "unavailable" || len(out.Waveform) != 0 {
			t.Fatalf("unexpected unavailable waveform: %+v", out)
		}
	})
}

func TestOAuthDriverUpsampleStyle(t *testing.T) {
	t.Run("primary prompts/upsample with Kotlin field order", func(t *testing.T) {
		var gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/prompts/upsample" {
				http.NotFound(w, r)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			gotBody = string(raw)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"upsampled":"Fast-paced 80s synthwave rock with driving bass","request_id":"req-1"}`))
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/styles/upsample",
			AccessToken: "jwt-1",
			Body:        []byte(`{"style":"fast rock","guidance":"80s retro"}`),
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
		}
		wantBody := `{"original_tags":"fast rock","user_guidance":"80s retro","is_instrumental":false}`
		if gotBody != wantBody {
			t.Fatalf("got body=%s\nwant %s", gotBody, wantBody)
		}
		var out struct {
			Style string `json:"style"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Style != "Fast-paced 80s synthwave rock with driving bass" {
			t.Fatalf("unexpected style: %q", out.Style)
		}
	})

	t.Run("fallback to generate/upsample-tags on 404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/prompts/upsample":
				http.NotFound(w, r)
			case "/api/generate/upsample-tags/":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"upsampled_tags":"Acoustic indie folk, warm guitar","request_id":"req-2"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/styles/upsample",
			AccessToken: "jwt-1",
			Body:        []byte(`{"style":"indie folk"}`),
		})
		if err != nil {
			t.Fatalf("Forward: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
		}
		var out struct {
			Style string `json:"style"`
		}
		_ = json.Unmarshal(resp.Body, &out)
		if out.Style != "Acoustic indie folk, warm guitar" {
			t.Fatalf("unexpected fallback style: %q", out.Style)
		}
	})
}

func TestOAuthDriverCoverAndExtendVoiceTask(t *testing.T) {
	var gotTasks []string
	var gotPersonas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/c/check":
			_, _ = w.Write([]byte(`{"required":false}`))
		case "/api/generate/v2/":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			task, _ := body["task"].(string)
			pid, _ := body["persona_id"].(string)
			gotTasks = append(gotTasks, task)
			gotPersonas = append(gotPersonas, pid)
			_, _ = w.Write([]byte(`{"id":"gen-1","clips":[{"id":"c-1","status":"submitted"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	cases := []struct {
		path      string
		body      string
		personaID string
		wantTask  string
	}{
		{"/v0/audio/src-1/covers", `{"style":"pop"}`, "", "cover"},
		{"/v0/audio/src-1/covers", `{"style":"pop","lyrics":"la"}`, "persona-abc", "vox_cover"},
		{"/v0/audio/src-1/extensions", `{"continue_at":30}`, "", "extend"},
		{"/v0/audio/src-1/extensions", `{"continue_at":30,"lyrics":"more"}`, "persona-xyz", "vox_extend"},
	}
	for _, tc := range cases {
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        tc.path,
			AccessToken: "jwt-1",
			PersonaID:   tc.personaID,
			Body:        []byte(tc.body),
		})
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s persona=%q -> status=%v err=%v", tc.path, tc.personaID, resp, err)
		}
	}
	for i, tc := range cases {
		if gotTasks[i] != tc.wantTask || gotPersonas[i] != tc.personaID {
			t.Fatalf("case %d (%s): got task=%q persona=%q; want task=%q persona=%q",
				i, tc.path, gotTasks[i], gotPersonas[i], tc.wantTask, tc.personaID)
		}
	}
}

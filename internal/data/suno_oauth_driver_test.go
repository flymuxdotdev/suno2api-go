package data

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

type fakeCaptchaSettingRepo struct {
	data map[string][]byte
}

func (r *fakeCaptchaSettingRepo) Load(_ context.Context, section string, dst any) (bool, error) {
	raw, ok := r.data[section]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, dst)
}

func (r *fakeCaptchaSettingRepo) Save(_ context.Context, section string, value any) error {
	if r.data == nil {
		r.data = make(map[string][]byte)
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	r.data[section] = b
	return nil
}

type fakeCaptchaProvider struct {
	gotChallenge biz.CaptchaChallenge
	token        string
	err          error
}

func (p *fakeCaptchaProvider) Solve(_ context.Context, _ biz.CaptchaConfig, ch biz.CaptchaChallenge) (biz.CaptchaSolution, error) {
	p.gotChallenge = ch
	if p.err != nil {
		return biz.CaptchaSolution{}, p.err
	}
	return biz.CaptchaSolution{Token: p.token}, nil
}

func (p *fakeCaptchaProvider) Balance(_ context.Context, _ biz.CaptchaConfig) (float64, error) {
	return 10.0, nil
}

func newEnabledCaptchaSolver(t *testing.T, prov biz.CaptchaProvider) *biz.CaptchaSolver {
	t.Helper()
	box, err := secure.NewBox("test-secret-key-at-least-32-bytes-long", "suno2api:test-captcha")
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeCaptchaSettingRepo{}
	_ = repo.Save(context.Background(), "captcha", map[string]any{
		"enabled":         true,
		"provider":        biz.CaptchaProviderYesCaptcha,
		"client_key_box":  box.Seal("yescaptcha-key"),
		"timeout_seconds": 60,
	})
	return biz.NewCaptchaSolver(repo, box, prov)
}

func newTestOAuthDriver(baseURL string, captcha *biz.CaptchaSolver) *sunoOAuthDriver {
	d := newSunoOAuthDriver(baseURL, captcha, func(*url.URL) (sunoDoer, error) {
		return &fhttp.Client{}, nil
	})
	d.allowAnyUploadHost = true
	return d
}

func TestSunoOAuthDriverGenerateAndCaptchaHCaptcha(t *testing.T) {
	var gotGen map[string]any
	var gotUA, gotAnonID string
	var gotWebHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"required":        true,
				"captcha_version": 1,
			})
		case "/api/generate/v2/":
			gotUA = r.Header.Get("User-Agent")
			gotAnonID = r.Header.Get("Anonymous-Id")
			if r.Header.Get("Sec-Ch-Ua") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" {
				gotWebHeader = true
			}
			_ = json.NewDecoder(r.Body).Decode(&gotGen)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "batch-1",
				"clips": []map[string]any{
					{"id": "clip-1", "status": "submitted", "created_at": "2026-11-21T00:00:00Z"},
					{"id": "clip-2", "status": "submitted", "created_at": "2026-11-21T00:00:00Z"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := &fakeCaptchaProvider{token: "solved-hcaptcha-tok"}
	drv := newTestOAuthDriver(srv.URL, newEnabledCaptchaSolver(t, prov))

	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		AccessToken: "jwt-1",
		Account: &biz.SunoAccount{
			ID:      uuid.New(),
			Billing: &biz.SunoAccountBilling{PlanID: "plan-premier-123"},
		},
		Body: []byte(`{"lyrics":"hello world","style":"indie rock","model":"v6-mini","title":"Demo"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if gotUA != sunoAndroidUA || gotAnonID == "" || gotWebHeader {
		t.Fatalf("unexpected headers: ua=%q anon=%q webHeader=%v", gotUA, gotAnonID, gotWebHeader)
	}
	if prov.gotChallenge.Kind != biz.CaptchaKindHCaptcha || prov.gotChallenge.WebsiteKey != sunoHCaptchaSiteKey || prov.gotChallenge.WebsiteURL != sunoWebsiteURL || prov.gotChallenge.UserAgent != sunoAndroidUA {
		t.Fatalf("unexpected captcha challenge: %+v", prov.gotChallenge)
	}
	if gotGen["token"] != "solved-hcaptcha-tok" {
		t.Fatalf("expected hcaptcha token in generate body, got %v", gotGen)
	}
	for _, webOnly := range []string{"token_provider", "transaction_uuid", "lyrics_project_id"} {
		if _, exists := gotGen[webOnly]; exists {
			t.Fatalf("unexpected web-only field %q in Android generate body: %v", webOnly, gotGen)
		}
	}
	if meta, _ := gotGen["metadata"].(map[string]any); meta["user_tier"] != "plan-premier-123" {
		t.Fatalf("metadata.user_tier=%v want plan-premier-123", meta["user_tier"])
	}
	if gotGen["mv"] != biz.StudioModelV6Mini {
		t.Fatalf("mv=%v want %s", gotGen["mv"], biz.StudioModelV6Mini)
	}

	var out map[string]any
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "clip-1" {
		t.Fatalf("id=%v want clip-1", out["id"])
	}
	if ids, _ := out["clip_ids"].([]any); len(ids) != 2 {
		t.Fatalf("expected 2 clip_ids, got %v", out["clip_ids"])
	}
}

func TestSunoOAuthDriverCaptchaPreflightFailureProceeds(t *testing.T) {
	genCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			http.Error(w, "upstream flake", http.StatusBadGateway)
		case "/api/generate/v2/":
			genCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "batch-1",
				"clips": []map[string]any{{"id": "clip-1", "status": "submitted"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		Body:        []byte(`{"description":"chill lo-fi"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !genCalled {
		t.Fatalf("expected preflight 502 to proceed to /api/generate/v2/, got status=%d genCalled=%v body=%s", resp.StatusCode, genCalled, resp.Body)
	}
}

func TestSunoOAuthDriverCaptchaDisabledReturns503(t *testing.T) {
	genCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": true, "captcha_version": 1})
		case "/api/generate/v2/":
			genCalled = true
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		Body:        []byte(`{"description":"chill lo-fi"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), `"captcha_required"`) {
		t.Fatalf("got %d %s, want 503 captcha_required", resp.StatusCode, resp.Body)
	}
	if genCalled {
		t.Fatal("generate should not be called when captcha is required and disabled")
	}
}

func TestSunoOAuthDriverFeedAndFetchClipAudioDecrypt(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.test.jwt"
	clipID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	m4aPlain := append([]byte{0x00, 0x00, 0x00, 0x18}, []byte("ftypM4A \x00\x00\x00\x00M4A mp42")...)
	keyB64, ivB64, ciphertext := encryptTestPlayback(t, jwt, clipID, m4aPlain)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/feed/v3":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clips": []map[string]any{{
					"id":                  clipID,
					"status":              "complete",
					"title":               "Night Drive",
					"created_at":          "2026-11-21T00:00:00Z",
					"audio_url":           "https://studio-api-prod.suno.com/api/forbidden",
					"image_url":           "https://cdn.example/cover.jpg",
					"image_large_url":     "https://cdn.example/cover_large.jpg",
					"major_model_version": "v6",
					"media_urls": []map[string]any{{
						"url":          srvURL + "/cdn/clip/" + clipID + ".m4a",
						"content_type": "m4a-opus",
					}},
					"metadata": map[string]any{
						"tags":     "synthwave",
						"prompt":   "[Verse] driving",
						"duration": 123.4,
					},
				}},
			})
		case "/api/mango/rights":
			if r.Header.Get("Authorization") != "Bearer "+jwt {
				http.Error(w, "bad bearer", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"key": keyB64, "iv": ivB64})
		case "/cdn/clip/" + clipID + ".m4a":
			if r.Header.Get("Authorization") != "" {
				http.Error(w, "must not send bearer to cdn", http.StatusBadRequest)
				return
			}
			_, _ = w.Write(ciphertext)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	drv := newTestOAuthDriver(srv.URL, nil)
	in := biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/" + clipID,
		AccessToken: jwt,
	}
	resp, err := drv.Forward(context.Background(), in)
	if err != nil {
		t.Fatalf("Forward GET clip: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
	var clipResp map[string]any
	if err := json.Unmarshal(resp.Body, &clipResp); err != nil {
		t.Fatal(err)
	}
	audioURL, _ := clipResp["audio_url"].(string)
	if audioURL != srv.URL+"/cdn/clip/"+clipID+".m4a" {
		t.Fatalf("audio_url=%q want cdn m4a url", audioURL)
	}

	plain, ct, err := drv.FetchClipAudio(context.Background(), in, clipID, audioURL)
	if err != nil {
		t.Fatalf("FetchClipAudio: %v", err)
	}
	if ct != "audio/mp4" || !bytes.Equal(plain, m4aPlain) {
		t.Fatalf("got ct=%q len=%d want audio/mp4 len=%d", ct, len(plain), len(m4aPlain))
	}
}

func TestSunoOAuthDriverFourStepUploadWithRedirect(t *testing.T) {
	var (
		s3PartOrder []string
		finished    bool
		initialized bool
		srvURL      string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":  "up-1",
				"url": srvURL + "/s3-redirect",
				"fields": map[string]string{
					"key":          "uploads/up-1.mp3",
					"Content-Type": "audio/mpeg",
					"policy":       "pol",
				},
			})
		case "/s3-redirect":
			w.Header().Set("Location", srvURL+"/s3-final")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/s3-final":
			if r.Header.Get("Authorization") != "" {
				http.Error(w, "unexpected auth header on s3", http.StatusBadRequest)
				return
			}
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				s3PartOrder = append(s3PartOrder, p.FormName())
				_, _ = io.ReadAll(p)
				_ = p.Close()
			}
			w.WriteHeader(http.StatusNoContent)
		case "/api/uploads/audio/up-1/upload-finish/":
			finished = true
			w.WriteHeader(http.StatusOK)
		case "/api/uploads/audio/up-1/initialize-clip/":
			initialized = true
			_ = json.NewEncoder(w).Encode(map[string]string{"clip_id": "uploaded-clip-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	var reqBuf bytes.Buffer
	mw := multipart.NewWriter(&reqBuf)
	part, _ := mw.CreateFormFile("file", "sample.mp3")
	_, _ = part.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-data"))
	_ = mw.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/uploads",
		ContentType: mw.FormDataContentType(),
		Body:        reqBuf.Bytes(),
		AccessToken: "jwt-1",
	})
	if err != nil {
		t.Fatalf("Forward upload: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"uploaded-clip-1"`) {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	if !finished || !initialized {
		t.Fatalf("finished=%v initialized=%v want both true", finished, initialized)
	}
	if len(s3PartOrder) != 4 || s3PartOrder[0] != "key" || s3PartOrder[1] != "Content-Type" || s3PartOrder[3] != "file" {
		t.Fatalf("unexpected s3 multipart order: %v", s3PartOrder)
	}
}

func TestSunoOAuthDriverInfillFullSongAndLyricsV3(t *testing.T) {
	var gotInfill map[string]any
	var gotConcat map[string]any
	var alignedPOSTCalled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case r.Method == http.MethodPost && r.URL.Path == "/api/feed/v3":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clips": []map[string]any{{
					"id":       "src-1",
					"title":    "烧成秋",
					"status":   "complete",
					"metadata": map[string]any{"tags": "落叶", "prompt": "[Intro]\n风吹来\n大雨的夜晚\n尾声", "duration": 50.0},
				}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/generate/v2/":
			_ = json.NewDecoder(r.Body).Decode(&gotInfill)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clips": []map[string]any{
					{"id": "cand-1", "status": "submitted"},
					{"id": "cand-2", "status": "submitted"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/generate/concat/v2/":
			_ = json.NewDecoder(r.Body).Decode(&gotConcat)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "full-1",
				"status": "queued",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/gen/src-1/aligned_lyrics/v3":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/gen/src-1/aligned_lyrics/v3":
			alignedPOSTCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": "complete",
				"alignment": []map[string]any{
					{"word": "[Intro]\n", "success": true, "start_s": 0.5, "end_s": 1.0, "p_align": 1.0},
					{"word": "风吹来\n", "success": true, "start_s": 10.0, "end_s": 12.0, "p_align": 1.0},
					{"word": "大雨", "success": true, "start_s": 21.72, "end_s": 24.76, "p_align": 1.0},
					{"word": "的夜晚\n", "success": true, "start_s": 25.0, "end_s": 28.0, "p_align": 1.0},
					{"word": "尾声", "success": true, "start_s": 55.0, "end_s": 58.0, "p_align": 1.0},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)

	// 1. Infill (start_s=21.72, end_s=24.76, duration=50 -> ctxEnd clamped to 50, excluding "尾声" at 55s from prompt!)
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/infill",
		Body:        []byte(`{"start_s":21.72,"end_s":24.76,"lyrics":"暴雨"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("infill failed: err=%v resp=%+v", err, resp)
	}
	if gotInfill["task"] != "infill" || gotInfill["continue_clip_id"] != "src-1" || gotInfill["title"] != "烧成秋" || gotInfill["is_remix"] != true {
		t.Fatalf("unexpected infill payload: %+v", gotInfill)
	}
	if gotInfill["prompt"] != "[Intro]\n风吹来\n暴雨的夜晚" {
		t.Fatalf("expected context-sliced prompt without post-50s lyrics, got %q", gotInfill["prompt"])
	}
	for _, webOnly := range []string{"infill_dur_s", "infill_context_start_s", "infill_context_end_s", "continued_aligned_prompt", "token_provider", "transaction_uuid"} {
		if _, exists := gotInfill[webOnly]; exists {
			t.Fatalf("unexpected web-only infill field %q in %+v", webOnly, gotInfill)
		}
	}

	// 2. Full song concat with is_infill=true
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/cand-1/full-song",
		Body:        []byte(`{"is_infill":true}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("concat failed: err=%v resp=%+v", err, resp)
	}
	if gotConcat["clip_id"] != "cand-1" || gotConcat["is_infill"] != true {
		t.Fatalf("unexpected concat payload: %+v", gotConcat)
	}

	// 3. Lyrics alignment v3 (GET 404 -> POST fallback)
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/src-1/lyrics-alignment",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK || !alignedPOSTCalled {
		t.Fatalf("lyrics-alignment v3 failed: err=%v status=%d post=%v body=%s", err, resp.StatusCode, alignedPOSTCalled, resp.Body)
	}
	if !strings.Contains(string(resp.Body), `"status":"complete"`) || !strings.Contains(string(resp.Body), `"大雨"`) {
		t.Fatalf("unexpected lyrics-alignment body: %s", resp.Body)
	}
}

func TestSunoOAuthDriverFetchMediaUsesAndroidHeaders(t *testing.T) {
	var gotUA, gotOrigin, gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("fake-jpeg-bytes"))
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	data, ct, err := drv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, srv.URL+"/cover.jpg")
	if err != nil {
		t.Fatalf("FetchMedia: %v", err)
	}
	if string(data) != "fake-jpeg-bytes" || ct != "image/jpeg" {
		t.Fatalf("unexpected FetchMedia result: ct=%q len=%d", ct, len(data))
	}
	if gotUA != sunoAndroidUA || gotOrigin != "" || gotReferer != "" {
		t.Fatalf("expected Android headers on FetchMedia, got ua=%q origin=%q referer=%q", gotUA, gotOrigin, gotReferer)
	}
}

func TestSunoOAuthDriver_NoRedirectDoerIsolated(t *testing.T) {
	drv := newSunoOAuthDriver(defaultStudioBaseURL, nil, nil)
	direct, err := drv.doerFor(nil)
	if err != nil {
		t.Fatalf("doerFor(nil): %v", err)
	}
	noRedir, err := drv.noRedirectDoerFor(nil)
	if err != nil {
		t.Fatalf("noRedirectDoerFor(nil): %v", err)
	}
	if direct == noRedir {
		t.Fatal("direct and no-redirect doers must be distinct instances")
	}
	type redirectChecker interface {
		GetFollowRedirect() bool
	}
	if dc, ok := direct.(redirectChecker); ok && !dc.GetFollowRedirect() {
		t.Fatal("shared direct doer must keep FollowRedirect enabled")
	}
	if nc, ok := noRedir.(redirectChecker); ok && nc.GetFollowRedirect() {
		t.Fatal("no-redirect doer must have FollowRedirect disabled")
	}
}

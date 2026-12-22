package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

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
	d := newSunoOAuthDriver(baseURL, captcha, func(biz.ProxyChain) (sunoDoer, error) {
		return &fhttp.Client{}, nil
	})
	d.allowAnyUploadHost = true
	d.allowAnyMediaHost = true
	d.uploadPollEvery = time.Millisecond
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
		pollCount   int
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
			if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer jwt-refreshed" {
				t.Errorf("audio upload-finish Authorization = %q; want Bearer jwt-refreshed", gotAuth)
			}
			// Suno titles the clip after this name without its extension:
			// the title, with an extension of the gateway's own choosing.
			var finish struct {
				UploadFilename string `json:"upload_filename"`
			}
			_ = json.NewDecoder(r.Body).Decode(&finish)
			if finish.UploadFilename != "My.Song.mp3" {
				t.Errorf("upload_filename = %q; want My.Song.mp3", finish.UploadFilename)
			}
			w.WriteHeader(http.StatusOK)
		case "/api/uploads/audio/up-1/":
			pollCount++
			if pollCount == 1 {
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "up-1", "status": "parsing"})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "up-1", "status": "complete"})
			}
		case "/api/uploads/audio/up-1/initialize-clip/":
			if pollCount < 2 {
				http.Error(w, "upload not complete", http.StatusBadRequest)
				return
			}
			initialized = true
			_ = json.NewEncoder(w).Encode(map[string]string{"clip_id": "uploaded-clip-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newMemRemoteObjectStore()
	store.objects["files/f1"] = []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-data")
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		UploadObjectKey: "files/f1",
		UploadTitle:     "My.Song",
		AccessToken:     "jwt-1",
		FreshToken: func(_ context.Context) (string, error) {
			return "jwt-refreshed", nil
		},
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

func TestSunoOAuthDriverStreamsUploadFromObjectStore(t *testing.T) {
	wantAudio := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), bytes.Repeat([]byte("abc12345"), 512)...)
	var gotAudio []byte
	var gotContentLength int64
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "up-stream-1",
				"url":    srvURL + "/s3-post",
				"fields": map[string]string{"key": "uploads/up-stream-1.mp3", "Content-Type": "audio/mpeg", "policy": "p1"},
			})
		case "/s3-post":
			gotContentLength = r.ContentLength
			mr, err := r.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if p.FormName() == "file" {
					gotAudio, _ = io.ReadAll(p)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case "/api/uploads/audio/up-stream-1/upload-finish/":
			w.WriteHeader(http.StatusOK)
		case "/api/uploads/audio/up-stream-1/":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "up-stream-1", "status": "complete"})
		case "/api/uploads/audio/up-stream-1/initialize-clip/":
			_ = json.NewEncoder(w).Encode(map[string]string{"clip_id": "streamed-clip-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newMemRemoteObjectStore()
	store.objects["files/t1"] = wantAudio
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store

	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		UploadObjectKey: "files/t1",
		UploadTitle:     "track",
		AccessToken:     "jwt-1",
	})
	if err != nil {
		t.Fatalf("Forward streamed upload: %v", err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"streamed-clip-1"`) {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	if gotContentLength <= int64(len(wantAudio)) {
		t.Fatalf("S3 POST Content-Length = %d; want exact multipart length > %d", gotContentLength, len(wantAudio))
	}
	if !bytes.Equal(gotAudio, wantAudio) {
		t.Fatalf("S3 got %d bytes; want %d exact bytes", len(gotAudio), len(wantAudio))
	}
}

type failOnNthOpenStore struct {
	*memRemoteObjectStore
	openCalls int
	failOn    int
	openErr   error
	statErr   error
}

func (s *failOnNthOpenStore) Stat(ctx context.Context, key string) (*biz.ObjectInfo, error) {
	if s.statErr != nil {
		return nil, s.statErr
	}
	return s.memRemoteObjectStore.Stat(ctx, key)
}

func (s *failOnNthOpenStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	s.openCalls++
	if s.failOn > 0 && s.openCalls == s.failOn && s.openErr != nil {
		return nil, s.openErr
	}
	return s.memRemoteObjectStore.Open(ctx, key)
}

func TestSunoOAuthDriverUploadAudioStorageErrors(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "up-s3-1",
				"url":    srvURL + "/s3-post",
				"fields": map[string]string{"key": "uploads/up-s3-1.mp3", "Content-Type": "audio/mpeg"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cases := []struct {
		name       string
		statErr    error
		failOnOpen int
		openErr    error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "stat not found maps to 400 file_not_found",
			statErr:    biz.ErrObjectNotFound,
			wantStatus: http.StatusBadRequest,
			wantCode:   "file_not_found",
		},
		{
			name:       "first open not found maps to 400 file_not_found",
			failOnOpen: 1,
			openErr:    biz.ErrObjectNotFound,
			wantStatus: http.StatusBadRequest,
			wantCode:   "file_not_found",
		},
		{
			name:       "second open (during S3 stream) not found maps to 400 file_not_found instead of transport err",
			failOnOpen: 2,
			openErr:    biz.ErrObjectNotFound,
			wantStatus: http.StatusBadRequest,
			wantCode:   "file_not_found",
		},
		{
			name:       "second open (during S3 stream) storage error maps to 503 storage_error instead of transport err",
			failOnOpen: 2,
			openErr:    errors.New("kodo origin 502"),
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "storage_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := newMemRemoteObjectStore()
			base.objects["files/t1"] = []byte("ID3-sample-audio-bytes")
			store := &failOnNthOpenStore{
				memRemoteObjectStore: base,
				failOn:               tc.failOnOpen,
				openErr:              tc.openErr,
				statErr:              tc.statErr,
			}
			drv := newTestOAuthDriver(srv.URL, nil)
			drv.store = store

			resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:          http.MethodPost,
				Path:            "/v0/audio/uploads",
				UploadObjectKey: "files/t1",
				UploadTitle:     "track",
				AccessToken:     "jwt-1",
			})
			if err != nil {
				t.Fatalf("Forward returned raw Go error %v; storage errors must never look like transport failures", err)
			}
			if resp == nil || resp.StatusCode != tc.wantStatus || !strings.Contains(string(resp.Body), `"`+tc.wantCode+`"`) {
				t.Fatalf("resp = %+v, want status=%d code=%q", resp, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

func TestSunoOAuthDriverUploadProcessingError(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "up-err-1",
				"url":    srvURL + "/s3-post",
				"fields": map[string]string{"key": "uploads/up-err-1.mp3", "Content-Type": "audio/mpeg"},
			})
		case "/s3-post":
			w.WriteHeader(http.StatusNoContent)
		case "/api/uploads/audio/up-err-1/upload-finish/":
			w.WriteHeader(http.StatusOK)
		case "/api/uploads/audio/up-err-1/":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"id":            "up-err-1",
				"status":        "error",
				"error_message": "uploaded audio duration is not supported",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newMemRemoteObjectStore()
	store.objects["files/f2"] = []byte("ID3\x03\x00\x00\x00\x00\x00\x00tiny")
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		UploadObjectKey: "files/f2",
		AccessToken:     "jwt-1",
	})
	if err != nil {
		t.Fatalf("Forward upload: %v", err)
	}
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(resp.Body), "uploaded audio duration is not supported") {
		t.Fatalf("got %d %s; want 400 with error_message", resp.StatusCode, resp.Body)
	}
}

func TestSunoOAuthDriverInfillFullSongAndLyricsV3(t *testing.T) {
	var gotInfill map[string]any
	var gotConcat map[string]any
	var alignedPOSTBodies []map[string]any
	clipType := "gen"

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
					"metadata": map[string]any{"type": clipType, "tags": "落叶", "prompt": "[Intro]\n风吹来\n大雨的夜晚\n尾声", "duration": 50.0},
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
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			alignedPOSTBodies = append(alignedPOSTBodies, body)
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

	// 1a. Mid-line infill selection (21.72..24.76 inside "大雨的夜晚" [21.72, 28.0])
	// extends end_s rightward to the next word's start_s (25.0) to absorb vocal
	// tails and slices lyrics at word level.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/infill",
		Body:        []byte(`{"start_s":21.72,"end_s":24.76,"lyrics":"暴雨"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for mid-line infill, got err=%v resp=%+v", err, resp)
	}
	if gotInfill["infill_start_s"] != 21.72 || gotInfill["infill_end_s"] != 25.0 || gotInfill["infill_dur_s"] != 3.28 {
		t.Fatalf("expected mid-line timing extended to next word [21.72, 25.0] dur 3.28, got start=%v end=%v dur=%v",
			gotInfill["infill_start_s"], gotInfill["infill_end_s"], gotInfill["infill_dur_s"])
	}
	if gotInfill["prompt"] != "[Intro]\n风吹来\n暴雨的夜晚" {
		t.Fatalf("expected word-spliced prompt, got %q", gotInfill["prompt"])
	}
	if len(alignedPOSTBodies) != 1 || alignedPOSTBodies[0]["enable_augmentation"] != true {
		t.Fatalf("expected enable_augmentation=true for gen clip, got %+v", alignedPOSTBodies)
	}

	// 1b. Whole-line infill (start_s=21.5, end_s=28.2 extends rightward toward
	// next word "尾声" at 55s, clamped to clip duration - 0.1s margin -> [21.5, 49.9] dur 28.4,
	// while excluding post-50s "尾声" from the context prompt).
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/infill",
		Body:        []byte(`{"start_s":21.5,"end_s":28.2,"lyrics":"暴雨的夜晚"}`),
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
	if gotInfill["continued_aligned_prompt"] != "[Intro]\n风吹来\n暴雨的夜晚\n尾声" {
		t.Fatalf("expected full continued_aligned_prompt, got %q", gotInfill["continued_aligned_prompt"])
	}
	if gotInfill["infill_start_s"] != 21.5 || gotInfill["infill_end_s"] != 49.9 || gotInfill["infill_dur_s"] != 28.4 {
		t.Fatalf("expected extended infill timing [21.5, 49.9] dur 28.4, got start=%v end=%v dur=%v",
			gotInfill["infill_start_s"], gotInfill["infill_end_s"], gotInfill["infill_dur_s"])
	}
	if gotInfill["infill_context_start_s"] != 0.0 || gotInfill["infill_context_end_s"] != 50.0 {
		t.Fatalf("expected infill context [0, 50], got start=%v end=%v",
			gotInfill["infill_context_start_s"], gotInfill["infill_context_end_s"])
	}
	meta, _ := gotInfill["metadata"].(map[string]any)
	if meta["infill_lyrics"] != "暴雨的夜晚" || meta["lyrics_updated"] != true {
		t.Fatalf("expected metadata infill_lyrics & lyrics_updated=true, got %+v", meta)
	}
	for _, webOnly := range []string{"token_provider", "transaction_uuid"} {
		if _, exists := gotInfill[webOnly]; exists {
			t.Fatalf("unexpected web-only infill field %q in %+v", webOnly, gotInfill)
		}
	}

	// 1c. Short lyric line (< 3s, "风吹来" [10.0, 12.0]) extends to next line's
	// start_s (21.72), satisfying the 3s minimum instead of failing with 400.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/infill",
		Body:        []byte(`{"start_s":10.0,"end_s":12.0,"lyrics":"雨落下来"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("short-line infill should succeed after extending to next word, got err=%v resp=%+v", err, resp)
	}
	if gotInfill["infill_start_s"] != 10.0 || gotInfill["infill_end_s"] != 21.72 || gotInfill["infill_dur_s"] != 11.72 {
		t.Fatalf("expected short-line timing extended to [10.0, 21.72] dur 11.72, got start=%v end=%v dur=%v",
			gotInfill["infill_start_s"], gotInfill["infill_end_s"], gotInfill["infill_dur_s"])
	}
	if gotInfill["prompt"] != "[Intro]\n雨落下来\n大雨的夜晚" {
		t.Fatalf("expected short-line prompt, got %q", gotInfill["prompt"])
	}

	// 1d. Concat source clip disables enable_augmentation on aligned_lyrics/v3 POST.
	clipType = "concat"
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/infill",
		Body:        []byte(`{"start_s":21.72,"end_s":28.0,"lyrics":"暴雨的夜晚"}`),
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("concat infill failed: err=%v resp=%+v", err, resp)
	}
	lastAligned := alignedPOSTBodies[len(alignedPOSTBodies)-1]
	if lastAligned["enable_augmentation"] != false {
		t.Fatalf("expected enable_augmentation=false for concat clip, got %+v", lastAligned)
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

	// 3. Lyrics alignment v3 (GET 404 -> POST fallback, respects concat clipType)
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/src-1/lyrics-alignment",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("lyrics-alignment v3 failed: err=%v status=%d body=%s", err, resp.StatusCode, resp.Body)
	}
	if !strings.Contains(string(resp.Body), `"status":"complete"`) || !strings.Contains(string(resp.Body), `"大雨"`) {
		t.Fatalf("unexpected lyrics-alignment body: %s", resp.Body)
	}
	if alignedPOSTBodies[len(alignedPOSTBodies)-1]["enable_augmentation"] != false {
		t.Fatalf("expected lyrics-alignment POST enable_augmentation=false for concat clip, got %+v", alignedPOSTBodies[len(alignedPOSTBodies)-1])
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

func TestSunoOAuthDriverDoesNotLeakProxyToCaptcha(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": true, "captcha_version": 1})
		case "/api/generate/v2/":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "b1", "clips": []map[string]any{{"id": "c1", "status": "submitted"}}})
		}
	}))
	defer srv.Close()

	prov := &fakeCaptchaProvider{token: "tok"}
	drv := newTestOAuthDriver(srv.URL, newEnabledCaptchaSolver(t, prov))
	proxyURL, _ := url.Parse("http://proxyuser:proxypass@10.0.0.1:8080")
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		ProxyChain:  biz.ProxyChain{proxyURL},
		Body:        []byte(`{"description":"chill"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("Forward = %+v, %v", resp, err)
	}
	if prov.gotChallenge.ProxyURL != "" || prov.gotChallenge.SendProxy {
		t.Fatalf("captcha challenge leaked proxy: %+v", prov.gotChallenge)
	}
}

func TestSunoOAuthDriverMediaSSRFAndRedirectValidation(t *testing.T) {
	// Production driver (allowAnyMediaHost == false) rejects non-https, private IPs, and non-Suno hosts.
	prod := newSunoOAuthDriver(defaultStudioBaseURL, nil, func(biz.ProxyChain) (sunoDoer, error) {
		return &fhttp.Client{
			CheckRedirect: func(*fhttp.Request, []*fhttp.Request) error {
				return fhttp.ErrUseLastResponse
			},
		}, nil
	})
	for _, bad := range []string{
		"http://cdn1.suno.ai/song.mp3",
		"https://127.0.0.1/secret",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/internal",
		"https://[::1]/secret",
		"https://evil.example.com/a.mp3",
		"https://user:pass@cdn1.suno.ai/a.mp3",
		"https://evil-bucket.s3.amazonaws.com/a.mp3",
	} {
		if _, err := prod.validateSunoMediaURL(bad); err == nil {
			t.Errorf("expected validateSunoMediaURL(%q) to reject", bad)
		}
	}
	for _, good := range []string{
		"https://cdn1.suno.ai/image_123.jpeg",
		"https://cdn2.suno.com/clip/abc.m4a",
		"https://d1234abcd.cloudfront.net/clip/abc.m4a",
		"https://suno-uploads.s3.amazonaws.com/foo.mp3",
		"https://suno-data-uploads.s3.us-east-2.amazonaws.com/foo.mp3",
	} {
		if _, err := prod.validateSunoMediaURL(good); err != nil {
			t.Errorf("expected validateSunoMediaURL(%q) to allow, got %v", good, err)
		}
	}

	// Redirect loop > maxSunoMediaRedirects is rejected using no-redirect doer.
	var hops int
	loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hops++
		w.Header().Set("Location", "/next")
		w.WriteHeader(http.StatusFound)
	}))
	defer loopSrv.Close()

	drv := newSunoOAuthDriver(loopSrv.URL, nil, func(biz.ProxyChain) (sunoDoer, error) {
		return &fhttp.Client{
			CheckRedirect: func(*fhttp.Request, []*fhttp.Request) error {
				return fhttp.ErrUseLastResponse
			},
		}, nil
	})
	drv.allowAnyMediaHost = true
	if _, _, err := drv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, loopSrv.URL+"/start"); err == nil || !strings.Contains(err.Error(), "max redirects") {
		t.Fatalf("expected max redirects error, got %v", err)
	}
}

func TestSunoOAuthDriverEncryptedM4ASkipsPlaintextSniffing(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.test.jwt"
	clipID := "11111111-bbbb-cccc-dddd-eeeeeeeeeeee"
	// Build a plaintext m4a whose AES-CTR ciphertext is forced to start with "ID3"
	// by choosing ciphertext prefix = "ID3..." and decrypting it into valid ftyp m4a.
	// Wait: easier — encrypt valid m4a and verify rights endpoint IS called even
	// if we also check isEncryptedSunoAudioURL directly.
	if !isEncryptedSunoAudioURL("https://cdn.suno.com/clip/123.m4a?sig=1") {
		t.Fatal("expected .m4a URL to be treated as encrypted")
	}
	if !isEncryptedSunoAudioURL("https://cdn.suno.com/audio?encoding=m4a-opus") {
		t.Fatal("expected m4a-opus URL to be treated as encrypted")
	}
	if isEncryptedSunoAudioURL("https://cdn1.suno.ai/song.mp3") {
		t.Fatal("plain .mp3 URL should not be treated as encrypted")
	}

	// Serve bytes starting with "ID3" at a .m4a URL: FetchClipAudio MUST NOT
	// short-circuit as plaintext audio/mpeg; it MUST call /api/mango/rights!
	var rightsCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cdn/clip/" + clipID + ".m4a":
			_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00ciphertext-looks-like-id3"))
		case "/api/mango/rights":
			rightsCalled = true
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	_, _, err := drv.FetchClipAudio(context.Background(), biz.SunoUpstreamRequest{AccessToken: jwt}, clipID, srv.URL+"/cdn/clip/"+clipID+".m4a")
	if err == nil || !rightsCalled {
		t.Fatalf("expected encrypted .m4a starting with ID3 to call /api/mango/rights, rightsCalled=%v err=%v", rightsCalled, err)
	}
}

func TestSunoS3HygieneAndErrorSanitization(t *testing.T) {
	// 1. Filename control-char stripping & quote escaping.
	if got := sanitizeS3Filename("a\"b\\c\r\nX-Injected: 1\x00.mp3"); got != `a\"b\\cX-Injected: 1.mp3` {
		t.Fatalf("sanitizeS3Filename = %q", got)
	}

	// 2. Strict S3 upload host allowlist.
	for _, host := range []string{"suno-uploads.s3.amazonaws.com", "suno-uploads.s3.us-east-2.amazonaws.com"} {
		if !allowedSunoS3Host(host) {
			t.Errorf("expected allowedSunoS3Host(%q) = true", host)
		}
	}
	for _, host := range []string{
		"evil.s3.amazonaws.com",
		"other.s3.us-east-1.amazonaws.com",
		"suno-uploads.s3.us-east-1.evil.amazonaws.com",
		"suno-uploads.s3..amazonaws.com",
	} {
		if allowedSunoS3Host(host) {
			t.Errorf("expected allowedSunoS3Host(%q) = false", host)
		}
	}

	// 3. Raw S3 XML errors are sanitized (never leaked in /v0/ 502 response), and
	// transport errors are returned as Go errors for failover.
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "up-err-1",
				"url":    srvURL + "/s3-fail",
				"fields": map[string]string{"key": "uploads/up-err-1.mp3"},
			})
		case "/s3-fail":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<Error><Code>AccessDenied</Code><RequestId>SECRET_REQ_ID</RequestId></Error>`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	drv := newTestOAuthDriver(srv.URL, nil)
	store := newMemRemoteObjectStore()
	store.objects["files/f3"] = []byte("ID3\x03\x00\x00\x00\x00\x00\x00mp3")
	drv.store = store
	resp, err := drv.uploadAudioFromStore(context.Background(), biz.SunoUpstreamRequest{AccessToken: "jwt-1"}, "files/f3", "demo")
	if err != nil {
		t.Fatalf("expected 502 response for S3 403, got err=%v", err)
	}
	if resp.StatusCode != http.StatusBadGateway || strings.Contains(string(resp.Body), "AccessDenied") || strings.Contains(string(resp.Body), "SECRET_REQ_ID") {
		t.Fatalf("S3 XML leaked in 502 response: status=%d body=%s", resp.StatusCode, resp.Body)
	}
}

func TestSunoOAuthDriverPostWriteFailureBecomesSubmitUnknown(t *testing.T) {
	t.Run("timeout after POST written returns submit_unknown", func(t *testing.T) {
		received := make(chan struct{})
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/c/check" {
				_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				return
			}
			if r.URL.Path == "/api/generate/v2/" {
				close(received)
				<-release
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		drv := newTestOAuthDriver(srv.URL, nil)
		drv.minSubmitPostBudget = 50 * time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()

		resp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"test","model":"v6"}`),
			AccessToken: "jwt-1",
		})
		<-received
		if err != nil {
			t.Fatalf("Forward returned err=%v; want 502 submit_unknown response after write", err)
		}
		if resp == nil || resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(resp.Body), biz.SunoCodeSubmitUnknown) {
			t.Fatalf("resp = %+v body=%s; want 502 submit_unknown", resp, string(resp.Body))
		}
	})

	t.Run("connection dropped after POST written returns submit_unknown", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/c/check" {
				_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				return
			}
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
				}
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"test","model":"v6"}`),
			AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatalf("Forward returned err=%v; want 502 submit_unknown after drop", err)
		}
		if resp == nil || resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(resp.Body), biz.SunoCodeSubmitUnknown) {
			t.Fatalf("resp = %+v body=%s; want 502 submit_unknown", resp, string(resp.Body))
		}
	})

	t.Run("dial failure before write stays transport error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := srv.URL
		srv.Close()

		drv := newTestOAuthDriver(closedURL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"test","model":"v6"}`),
			AccessToken: "jwt-1",
		})
		if err == nil || resp != nil {
			t.Fatalf("Forward = (%+v, %v); want transport error before request is written", resp, err)
		}
	})

	t.Run("insufficient remaining budget skips POST and requests requeue", func(t *testing.T) {
		postCalls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/c/check" {
				_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				return
			}
			if r.URL.Path == "/api/generate/v2/" {
				postCalls++
			}
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		drv.minSubmitPostBudget = 5 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()

		resp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"test","model":"v6"}`),
			AccessToken: "jwt-1",
		})
		if err != nil {
			t.Fatalf("Forward err = %v; want 503 submit_budget_exhausted", err)
		}
		if postCalls != 0 {
			t.Fatalf("POST /api/generate/v2/ called %d times; want 0 when budget exhausted", postCalls)
		}
		if resp == nil || resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), "submit_budget_exhausted") {
			t.Fatalf("resp = %+v body=%s; want 503 submit_budget_exhausted", resp, string(resp.Body))
		}
	})
}

func TestSunoOAuthDriverSubmitPreservesInitialTitle(t *testing.T) {
	t.Run("submitGenerate keeps per-clip titles alongside clip_ids", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/c/check":
				_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
			case "/api/generate/v2/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"clips": []map[string]any{
						{"id": "c-1", "title": "First Title", "status": "submitted", "created_at": "2026-12-22T00:00:00Z"},
						{"id": "c-2", "title": "Second Title", "status": "submitted", "created_at": "2026-12-22T00:00:00Z"},
					},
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
			Body:        []byte(`{"description":"coastline folk","model":"v6"}`),
			AccessToken: "jwt-1",
		})
		if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("Forward = (%+v, %v); want 200", resp, err)
		}
		var out struct {
			ID      string   `json:"id"`
			Title   string   `json:"title"`
			ClipIDs []string `json:"clip_ids"`
			Clips   []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"clips"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ID != "c-1" || out.Title != "First Title" || len(out.ClipIDs) != 2 || len(out.Clips) != 2 ||
			out.Clips[0].Title != "First Title" || out.Clips[1].Title != "Second Title" {
			t.Fatalf("unexpected submit response: %+v", out)
		}
	})

	t.Run("handleCreateFullSong keeps title", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/generate/concat/v2/" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "full-1", "title": "Full Song Title", "status": "queued", "created_at": "2026-12-22T00:00:00Z",
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		drv := newTestOAuthDriver(srv.URL, nil)
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/src-1/full-song",
			AccessToken: "jwt-1",
		})
		if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("Forward = (%+v, %v); want 200", resp, err)
		}
		var out struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ID != "full-1" || out.Title != "Full Song Title" {
			t.Fatalf("full-song resp = %+v; want title Full Song Title", out)
		}
	})

	t.Run("uploadAudioStream keeps title", func(t *testing.T) {
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/uploads/audio/":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":     "up-1",
					"url":    srvURL + "/s3-upload",
					"fields": map[string]string{"key": "k"},
				})
			case "/s3-upload":
				w.WriteHeader(http.StatusNoContent)
			case "/api/uploads/audio/up-1/upload-finish/":
				w.WriteHeader(http.StatusOK)
			case "/api/uploads/audio/up-1/":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "complete"})
			case "/api/uploads/audio/up-1/initialize-clip/":
				_ = json.NewEncoder(w).Encode(map[string]any{"clip_id": "clip-up-1"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		store := newMemRemoteObjectStore()
		_, _ = store.Put(context.Background(), "files/f-1", strings.NewReader("ID3-audio"), 9, "audio/mpeg")
		drv := newTestOAuthDriver(srv.URL, nil)
		drv.store = store
		drv.allowAnyUploadHost = true
		resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
			Method:          http.MethodPost,
			Path:            "/v0/audio/uploads",
			UploadObjectKey: "files/f-1",
			UploadTitle:     "Uploaded Demo",
			AccessToken:     "jwt-1",
		})
		if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("Forward = (%+v, %v); want 200", resp, err)
		}
		var out struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ID != "clip-up-1" || out.Title != "Uploaded Demo" {
			t.Fatalf("upload resp = %+v; want title Uploaded Demo", out)
		}
	})
}

func TestSunoOAuthDriverDefaultTitleFallbacks(t *testing.T) {
	tests := []struct {
		name           string
		path           string
		body           string
		feedStatus     int
		feedTitle      string
		wantFeedCalls  int
		wantSentTitle  string
	}{
		{
			name:          "cover without title inherits source clip title",
			path:          "/v0/audio/src-1/covers",
			body:          `{"style":"jazz"}`,
			feedStatus:    http.StatusOK,
			feedTitle:     "Original Ballad",
			wantFeedCalls: 1,
			wantSentTitle: "Original Ballad",
		},
		{
			name:          "cover with explicit title skips source lookup",
			path:          "/v0/audio/src-1/covers",
			body:          `{"style":"jazz","title":"Custom Cover"}`,
			feedStatus:    http.StatusOK,
			feedTitle:     "Original Ballad",
			wantFeedCalls: 0,
			wantSentTitle: "Custom Cover",
		},
		{
			name:          "cover without title still submits when feed lookup fails",
			path:          "/v0/audio/src-1/covers",
			body:          `{"style":"jazz"}`,
			feedStatus:    http.StatusInternalServerError,
			wantFeedCalls: 1,
			wantSentTitle: "",
		},
		{
			name:          "extension without title inherits source clip title",
			path:          "/v0/audio/src-1/extensions",
			body:          `{"continue_at":30}`,
			feedStatus:    http.StatusOK,
			feedTitle:     "Midnight Walk",
			wantFeedCalls: 1,
			wantSentTitle: "Midnight Walk",
		},
		{
			name:          "extension with explicit title skips source lookup",
			path:          "/v0/audio/src-1/extensions",
			body:          `{"continue_at":30,"title":"Part 2"}`,
			feedStatus:    http.StatusOK,
			feedTitle:     "Midnight Walk",
			wantFeedCalls: 0,
			wantSentTitle: "Part 2",
		},
		{
			name:          "sounds without title defaults to description",
			path:          "/v0/sounds",
			body:          `{"description":"  rain on tin roof  ","loop":true}`,
			wantFeedCalls: 0,
			wantSentTitle: "rain on tin roof",
		},
		{
			name:          "sounds with explicit title keeps explicit title",
			path:          "/v0/sounds",
			body:          `{"description":"rain on tin roof","title":"Tin Roof SFX"}`,
			wantFeedCalls: 0,
			wantSentTitle: "Tin Roof SFX",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			feedCalls := 0
			var gotGen map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/c/check":
					_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
				case "/api/feed/v3":
					feedCalls++
					if tc.feedStatus >= 400 {
						w.WriteHeader(tc.feedStatus)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"clips": []map[string]any{{"id": "src-1", "title": tc.feedTitle, "status": "complete"}},
					})
				case "/api/generate/v2/":
					_ = json.NewDecoder(r.Body).Decode(&gotGen)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"clips": []map[string]any{{"id": "gen-1", "status": "submitted"}},
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			drv := newTestOAuthDriver(srv.URL, nil)
			resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
				Method:      http.MethodPost,
				Path:        tc.path,
				Body:        []byte(tc.body),
				AccessToken: "jwt-1",
			})
			if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("Forward = (%+v, %v); want 200", resp, err)
			}
			if feedCalls != tc.wantFeedCalls {
				t.Fatalf("feedCalls = %d; want %d", feedCalls, tc.wantFeedCalls)
			}
			if gotTitle, _ := gotGen["title"].(string); gotTitle != tc.wantSentTitle {
				t.Fatalf("sent title = %q; want %q", gotTitle, tc.wantSentTitle)
			}
		})
	}
}

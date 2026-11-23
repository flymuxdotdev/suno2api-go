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

func TestSunoOAuthDriverGenerateAndCaptchaTurnstile(t *testing.T) {
	var gotGen map[string]any
	var createdLyricsProj bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"required":        true,
				"captcha_version": 2,
			})
		case "/api/lyrics-projects":
			createdLyricsProj = true
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "lp-1"})
		case "/api/lyrics-projects/lp-1/flush":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "lp-1"})
		case "/api/generate/v2-web/":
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

	prov := &fakeCaptchaProvider{token: "solved-turnstile-tok"}
	drv := newTestOAuthDriver(srv.URL, newEnabledCaptchaSolver(t, prov))

	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		AccessToken: "jwt-1",
		Account:     &biz.SunoAccount{ID: uuid.New()},
		Body:        []byte(`{"lyrics":"hello world","style":"indie rock","model":"v6-mini","title":"Demo"}`),
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, resp.Body)
	}
	if prov.gotChallenge.Kind != biz.CaptchaKindTurnstile || prov.gotChallenge.WebsiteKey != sunoTurnstileSiteKey || prov.gotChallenge.WebsiteURL != sunoWebsiteURL {
		t.Fatalf("unexpected captcha challenge: %+v", prov.gotChallenge)
	}
	if !createdLyricsProj {
		t.Fatal("expected lyrics project to be created for custom lyrics")
	}
	if gotGen["token"] != "solved-turnstile-tok" || gotGen["token_provider"] != float64(sunoTokenProviderTurnstile) {
		t.Fatalf("expected turnstile token in generate body, got %v", gotGen)
	}
	if gotGen["mv"] != sunoMiniMV {
		t.Fatalf("mv=%v want %s", gotGen["mv"], sunoMiniMV)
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

func TestSunoOAuthDriverCaptchaDisabledReturns503(t *testing.T) {
	genCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": true, "captcha_version": 1})
		case "/api/generate/v2-web/":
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
					"id":              clipID,
					"status":          "complete",
					"title":           "Night Drive",
					"created_at":      "2026-11-21T00:00:00Z",
					"audio_url":       "https://studio-api-prod.suno.com/api/forbidden",
					"image_url":       "https://cdn.example/cover.jpg",
					"image_large_url": "https://cdn.example/cover_large.jpg",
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

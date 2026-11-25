package data

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
)

type testMemObjectStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newTestMemObjectStore() *testMemObjectStore {
	return &testMemObjectStore{data: make(map[string][]byte)}
}

func (s *testMemObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, ct string) (*biz.ObjectInfo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.data[key] = b
	s.mu.Unlock()
	return &biz.ObjectInfo{Key: key, Size: int64(len(b)), ContentType: ct}, nil
}

func (s *testMemObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	b, ok := s.data[key]
	s.mu.Unlock()
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *testMemObjectStore) Stat(_ context.Context, key string) (*biz.ObjectInfo, error) {
	s.mu.Lock()
	b, ok := s.data[key]
	s.mu.Unlock()
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return &biz.ObjectInfo{Key: key, Size: int64(len(b))}, nil
}

func (s *testMemObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.data, key)
	s.mu.Unlock()
	return nil
}

func (s *testMemObjectStore) PresignGet(_ context.Context, key string, _ time.Duration, _ string) (string, error) {
	return "https://s3.example/get/" + key, nil
}

func (s *testMemObjectStore) PresignPut(_ context.Context, key string, _ time.Duration) (string, error) {
	return "https://s3.example/put/" + key, nil
}

func TestSunoOAuthDriverControlsSpeechAndPatchMetadata(t *testing.T) {
	var (
		gotBodies []map[string]any
		gotPatch  map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/c/check":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": false})
		case "/api/generate/v2/":
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			gotBodies = append(gotBodies, m)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "batch-1",
				"clips": []map[string]any{{"id": "clip-1", "status": "submitted"}},
			})
		case "/api/gen/clip-1/set_metadata/":
			_ = json.NewDecoder(r.Body).Decode(&gotPatch)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)

	// 1. Controls mapping: audio_influence -> audio_weight, variety -> aug_creativity.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		AccessToken: "jwt-1",
		Body:        []byte(`{"lyrics":"hi","style":"pop","controls":{"weirdness":0.4,"style_influence":0.7,"audio_influence":0.3,"variety":2}}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create audio failed: err=%v resp=%+v", err, resp)
	}
	meta0, _ := gotBodies[0]["metadata"].(map[string]any)
	sliders, _ := meta0["control_sliders"].(map[string]any)
	if sliders["weirdness_constraint"] != 0.4 || sliders["style_weight"] != 0.7 || sliders["audio_weight"] != 0.3 || sliders["aug_creativity"] != float64(2) {
		t.Fatalf("unexpected control_sliders: %+v", sliders)
	}

	// 2. Speech with backing_music, vocal_gender and voice persona.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/speech",
		AccessToken: "jwt-1",
		PersonaID:   "persona-speech-1",
		Body:        []byte(`{"script":"welcome aboard","backing_music":true,"vocal_gender":"female"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create speech failed: err=%v resp=%+v", err, resp)
	}
	speechBody := gotBodies[1]
	speechMeta, _ := speechBody["metadata"].(map[string]any)
	if speechBody["persona_id"] != "persona-speech-1" || speechBody["task"] != "vox" {
		t.Fatalf("unexpected speech persona/task: %+v", speechBody)
	}
	if speechMeta["is_speech"] != true || speechMeta["backing_music"] != true || speechMeta["vocal_gender"] != "f" {
		t.Fatalf("unexpected speech metadata: %+v", speechMeta)
	}

	// 3. PATCH /v0/audio/{id} sends "lyrics" (ClipMetadataSpec) instead of "prompt".
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPatch,
		Path:        "/v0/audio/clip-1",
		AccessToken: "jwt-1",
		Body:        []byte(`{"title":"New Title","lyrics":"new line"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("patch audio failed: err=%v resp=%+v", err, resp)
	}
	if gotPatch["lyrics"] != "new line" || gotPatch["title"] != "New Title" {
		t.Fatalf("unexpected set_metadata body: %+v", gotPatch)
	}
	if _, hasPrompt := gotPatch["prompt"]; hasPrompt {
		t.Fatalf("set_metadata should use lyrics, not prompt: %+v", gotPatch)
	}
}

func TestSunoOAuthDriverStemsCreateAndGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/edit/stem/src-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "grp-1",
				"clips": []map[string]any{
					{"id": "s1", "title": "Song (Vocals)", "status": "submitted"},
					{"id": "s2", "title": "Song (Instrumental)", "status": "submitted"},
					{"id": "s3", "title": "Song (Vocals)", "status": "submitted"},
					{"id": "s4", "title": "Song (Instrumental)", "status": "submitted"},
				},
			})
		case "/api/feed/v3":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clips": []map[string]any{
					{"id": "s1", "title": "Song (Vocals)", "status": "complete", "metadata": map[string]any{"duration": 120.5}},
					{"id": "s2", "title": "Song (Instrumental)", "status": "complete", "metadata": map[string]any{"duration": 120.5}},
					{"id": "s3", "title": "Song (Vocals)", "status": "complete", "metadata": map[string]any{"duration": 120.5}},
					{"id": "s4", "title": "Song (Instrumental)", "status": "complete", "metadata": map[string]any{"duration": 120.5}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)

	// 1. Create stems.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/stems",
		AccessToken: "jwt-1",
		Body:        []byte(`{"mode":"two"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create stems failed: err=%v resp=%+v", err, resp)
	}
	var created struct {
		ID            string `json:"id"`
		SourceAudioID string `json:"source_audio_id"`
		Mode          string `json:"mode"`
		Status        string `json:"status"`
		Stems         []struct {
			Name    string `json:"name"`
			AudioID string `json:"audio_id"`
			Take    int    `json:"take"`
			Status  string `json:"status"`
		} `json:"stems"`
	}
	if err := json.Unmarshal(resp.Body, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != "grp-1" || created.SourceAudioID != "src-1" || created.Status != "pending" || len(created.Stems) != 4 {
		t.Fatalf("unexpected create stems response: %+v", created)
	}
	if created.Stems[0].Name != "vocals" || created.Stems[0].Take != 1 || created.Stems[2].Name != "vocals" || created.Stems[2].Take != 2 {
		t.Fatalf("unexpected stem takes: %+v", created.Stems)
	}

	// 2. Get stems -> complete.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/src-1/stems/grp-1",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("get stems failed: err=%v resp=%+v", err, resp)
	}
	var polled struct {
		Status string `json:"status"`
		Stems  []struct {
			AudioID  string  `json:"audio_id"`
			Status   string  `json:"status"`
			Duration float64 `json:"duration"`
		} `json:"stems"`
	}
	if err := json.Unmarshal(resp.Body, &polled); err != nil {
		t.Fatal(err)
	}
	if polled.Status != "complete" || len(polled.Stems) != 4 || polled.Stems[0].Duration != 120.5 {
		t.Fatalf("unexpected polled stems: %+v", polled)
	}

	// 3. Mismatched source clip returns 404.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/other-clip/stems/grp-1",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for wrong source clip, got err=%v resp=%+v", err, resp)
	}
}

func TestSunoOAuthDriverUploadSessionFlow(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads/audio/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":  "up-sess-1",
				"url": srvURL + "/s3-post",
				"fields": map[string]string{
					"key":          "uploads/up-sess-1.mp3",
					"Content-Type": "audio/mpeg",
				},
			})
		case "/s3-post":
			w.WriteHeader(http.StatusNoContent)
		case "/api/uploads/audio/up-sess-1/upload-finish/":
			w.WriteHeader(http.StatusOK)
		case "/api/uploads/audio/up-sess-1/initialize-clip/":
			_ = json.NewEncoder(w).Encode(map[string]string{"clip_id": "clip-from-session"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	store := newTestMemObjectStore()
	drv := newTestOAuthDriver(srv.URL, nil)
	drv.store = store

	// 1. Create upload session.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/upload-sessions",
		AccessToken: "jwt-1",
		Body:        []byte(`{"title":"demo.mp3"}`),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create upload session failed: err=%v resp=%+v", err, resp)
	}
	var sess struct {
		ID            string `json:"id"`
		UploadURL     string `json:"upload_url"`
		UploadPageURL string `json:"upload_page_url"`
		ExpiresAt     string `json:"expires_at"`
	}
	if err := json.Unmarshal(resp.Body, &sess); err != nil {
		t.Fatal(err)
	}
	if sess.ID == "" || !strings.Contains(sess.UploadURL, sess.ID) || sess.ExpiresAt == "" {
		t.Fatalf("unexpected upload session response: %+v", sess)
	}

	// 2. Complete before file arrives -> 409 upload_not_ready.
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/upload-sessions/" + sess.ID + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 before upload, got err=%v resp=%+v", err, resp)
	}

	// 3. Simulate client PUT into ObjectStore, then complete -> 200 clip_id & cleanup.
	_, err = store.Put(context.Background(), "uploads/sessions/"+sess.ID, bytes.NewReader([]byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3")), -1, "audio/mpeg")
	if err != nil {
		t.Fatal(err)
	}
	resp, err = drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/upload-sessions/" + sess.ID + "/complete",
		AccessToken: "jwt-1",
	})
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"clip-from-session"`) {
		t.Fatalf("complete upload session failed: err=%v resp=%+v", err, resp)
	}
	if _, serr := store.Stat(context.Background(), "uploads/sessions/"+sess.ID); serr == nil {
		t.Fatal("expected temporary object to be deleted after successful completion")
	}
}

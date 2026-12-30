package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	migrationssqlite "github.com/flymuxdotdev/suno2api-go/internal/data/migrations_sqlite"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
)

type memV0TestObjectStore struct {
	objs map[string][]byte
}

func newMemV0TestObjectStore() *memV0TestObjectStore {
	return &memV0TestObjectStore{objs: map[string][]byte{}}
}

func (m *memV0TestObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, contentType string) (*biz.ObjectInfo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	m.objs[key] = b
	return &biz.ObjectInfo{Key: key, Size: int64(len(b)), ContentType: contentType}, nil
}

func (m *memV0TestObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := m.objs[key]
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *memV0TestObjectStore) Stat(_ context.Context, key string) (*biz.ObjectInfo, error) {
	b, ok := m.objs[key]
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return &biz.ObjectInfo{Key: key, Size: int64(len(b)), ContentType: "application/octet-stream"}, nil
}

func (m *memV0TestObjectStore) PresignGet(_ context.Context, key string, _ time.Duration, _ string) (string, error) {
	return "https://store.local/" + key, nil
}

func (m *memV0TestObjectStore) Delete(_ context.Context, key string) error {
	delete(m.objs, key)
	return nil
}

func TestSunoV0DriverCapabilitiesAndExternalFetcherIsolation(t *testing.T) {
	drv := newSunoV0Driver(nil)
	if !drv.Supports(biz.SunoCapAudio) || !drv.Supports(biz.SunoCapUpload) || !drv.Supports(biz.SunoCapSounds) || !drv.Supports(biz.SunoCapSpeech) {
		t.Fatalf("expected core capabilities enabled")
	}
	if drv.Supports(biz.SunoCapVoiceRead) || drv.Supports(biz.SunoCapVoiceGenerate) || drv.Supports(biz.SunoCapVoiceEnroll) {
		t.Fatalf("expected voice capabilities disabled on v0 driver")
	}
	if _, ok := any(drv).(biz.SunoExternalAudioFetcher); ok {
		t.Fatalf("sunoV0Driver must not implement SunoExternalAudioFetcher")
	}
}

func TestSunoV0DriverForwardModelRewriteIdempotencyAndNoRedirectLeak(t *testing.T) {
	var gotAuth, gotPath, gotModel, gotIdem string
	var redirectTargetHit atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHit.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotIdem = r.Header.Get("Idempotency-Key")
		switch r.URL.Path {
		case "/v0/audio", "/v0/audio/clip-1/mashups":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotModel, _ = body["model"].(string)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"remote-task-1","status":"submitted"}`))
		case "/v0/echo-200":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"error","error":"upstream echoed sk-v0-secret"}`))
		case "/v0/lyrics":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"title":"Sky","text":"Hello"}`))
		case "/v0/rate-limited":
			w.Header().Set("Retry-After", "42")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"rate_limited","error":"slow down"}`))
		case "/v0/redirect":
			http.Redirect(w, r, redirectTarget.URL+"/steal", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv := newSunoV0Driver(nil)
	acc := &biz.SunoAccount{
		ID:       uuid.New(),
		AuthType: biz.SunoAuthTypeV0,
		BaseURL:  srv.URL,
	}

	// Even when client omitted "model" and ModelMapping is empty, ResolvedModel
	// is injected into model-bearing /v0/audio requests, along with Idempotency-Key.
	resp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:         http.MethodPost,
		Path:           "/v0/audio",
		ContentType:    "application/json",
		Body:           []byte(`{"description":"ambient piano"}`),
		AccessToken:    "sk-v0-secret",
		Account:        acc,
		ResolvedModel:  biz.StudioModelV61,
		IdempotencyKey: "task-idem-123",
	})
	if err != nil {
		t.Fatalf("Forward /v0/audio: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	if gotAuth != "Bearer sk-v0-secret" {
		t.Fatalf("Authorization=%q, want Bearer sk-v0-secret", gotAuth)
	}
	if gotPath != "/v0/audio" || gotModel != "v6.1" || gotIdem != "task-idem-123" {
		t.Fatalf("gotPath=%q gotModel=%q gotIdem=%q, want /v0/audio, v6.1, task-idem-123", gotPath, gotModel, gotIdem)
	}

	// /v0/audio/{id}/mashups also receives resolved model rewrite.
	gotModel = ""
	mResp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:        http.MethodPost,
		Path:          "/v0/audio/clip-1/mashups",
		ContentType:   "application/json",
		Body:          []byte(`{"other_audio_id":"clip-2"}`),
		AccessToken:   "sk-v0-secret",
		Account:       acc,
		ResolvedModel: biz.StudioModelV6,
	})
	if err != nil || mResp.StatusCode != http.StatusOK || gotModel != "v6" {
		t.Fatalf("Forward mashups: resp=%+v err=%v gotModel=%q", mResp, err, gotModel)
	}

	// HTTP 200 body that echoes the Bearer API key is also redacted.
	echoResp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/echo-200",
		AccessToken: "sk-v0-secret",
		Account:     acc,
	})
	if err != nil || echoResp.StatusCode != http.StatusOK || strings.Contains(string(echoResp.Body), "sk-v0-secret") {
		t.Fatalf("expected 200 response secret redacted, got body=%s err=%v", string(echoResp.Body), err)
	}

	// Redirect on Bearer request must NOT be followed (prevents credential leak).
	redResp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/redirect",
		AccessToken: "sk-v0-secret",
		Account:     acc,
	})
	if err != nil || redResp.StatusCode != http.StatusFound || redirectTargetHit.Load() != 0 {
		t.Fatalf("redirect should not be followed: resp=%+v err=%v targetHits=%d", redResp, err, redirectTargetHit.Load())
	}

	// Sync lyrics endpoint.
	lResp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/lyrics",
		Body:        []byte(`{"prompt":"ocean"}`),
		AccessToken: "sk-v0-secret",
		Account:     acc,
	})
	if err != nil || lResp.StatusCode != http.StatusOK || !strings.Contains(string(lResp.Body), "Sky") {
		t.Fatalf("Forward /v0/lyrics: resp=%+v err=%v", lResp, err)
	}

	// 429 Retry-After parsing.
	rlResp, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodPost,
		Path:        "/v0/rate-limited",
		AccessToken: "sk-v0-secret",
		Account:     acc,
	})
	if err != nil || rlResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("Forward /v0/rate-limited: resp=%+v err=%v", rlResp, err)
	}
	if rlResp.RetryAfter != 42*time.Second {
		t.Fatalf("RetryAfter=%v, want 42s", rlResp.RetryAfter)
	}
}

func TestSunoV0DriverCheckConnectivityStrictValidationAndRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/tasks/"+sunoV0ProbeTaskID {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer good-key":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found","error":"Task not found"}`))
		case "Bearer bad-key-echo":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthorized","error":"Rejected Bearer bad-key-echo"}`))
		case "Bearer html-200":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html>Landing Page</html>`))
		case "Bearer unrelated-json-200":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "Bearer good-detail-404":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"task not found"}`))
		case "Bearer unrelated-404":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"random unrelated string"}`))
		case "Bearer https-redirect":
			u := "https://" + r.Host + r.URL.Path
			http.Redirect(w, r, u, http.StatusMovedPermanently)
		case "Bearer empty-json-404":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{}`))
		case "Bearer redirect-302":
			http.Redirect(w, r, "https://evil.example.com/capture", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<html>Not Found</html>`))
		}
	}))
	defer srv.Close()

	client := NewSunoV0Client()
	ctx := context.Background()

	res, err := client.CheckConnectivity(ctx, nil, srv.URL+"/", "good-key")
	if err != nil || !res.OK || res.StatusCode != http.StatusNotFound {
		t.Fatalf("good-key check: res=%+v err=%v", res, err)
	}
	res, err = client.CheckConnectivity(ctx, nil, srv.URL+"/v0", "good-detail-404")
	if err != nil || !res.OK || res.StatusCode != http.StatusNotFound {
		t.Fatalf("good-detail-404 with trailing /v0 check: res=%+v err=%v", res, err)
	}
	res, err = client.CheckConnectivity(ctx, nil, srv.URL, "https-redirect")
	if err != nil || res.OK || !strings.Contains(res.Message, "https://") {
		t.Fatalf("expected friendly HTTPS redirect hint, got res=%+v err=%v", res, err)
	}

	// 401 must fail with safe generic summary, never echoing the API key.
	res, err = client.CheckConnectivity(ctx, nil, srv.URL, "bad-key-echo")
	if err != nil || res.OK || res.StatusCode != http.StatusUnauthorized || strings.Contains(res.Message, "bad-key-echo") {
		t.Fatalf("bad-key-echo check leaked key or wrong result: res=%+v err=%v", res, err)
	}

	// Reject HTML 200, unrelated JSON 200, unrelated 404 JSON, empty JSON 404, HTML 404, and 302 redirect.
	for _, key := range []string{"html-200", "unrelated-json-200", "unrelated-404", "empty-json-404", "html-404", "redirect-302"} {
		res, err := client.CheckConnectivity(ctx, nil, srv.URL, key)
		if err != nil || res.OK {
			t.Fatalf("expected connectivity failure for %s, got res=%+v err=%v", key, res, err)
		}
	}
}

func TestSunoV0DriverFetchMediaSSRFAndMIMEValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>not audio</body></html>`))
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
		case "/mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-frame"))
		case "/redirect-to-meta":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Default production driver (allowLoopbackMedia=false) blocks non-same-origin loopback and metadata targets.
	prodDrv := newSunoV0Driver(nil)
	for _, blocked := range []string{srv.URL + "/mp3", "http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/secret.mp3"} {
		if _, _, err := prodDrv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, blocked); !errors.Is(err, biz.ErrSunoMediaInvalid) {
			t.Fatalf("expected SSRF block for %s, got err=%v", blocked, err)
		}
	}

	// Same-origin media matching admin-configured account.BaseURL IS allowed (supports Docker/LAN chaining).
	sameOriginAcc := &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeV0, BaseURL: srv.URL}
	if data, ct, err := prodDrv.FetchClipAudio(context.Background(), biz.SunoUpstreamRequest{Account: sameOriginAcc}, "c1", srv.URL+"/mp3"); err != nil || len(data) == 0 || !strings.HasPrefix(ct, "audio/") {
		t.Fatalf("expected same-origin media allowed for admin-configured BaseURL, got len=%d ct=%q err=%v", len(data), ct, err)
	}
	// Same-origin redirect to metadata IP is STILL blocked!
	if _, _, err := prodDrv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{Account: sameOriginAcc}, srv.URL+"/redirect-to-meta"); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("expected redirect from same-origin to metadata IP blocked, got err=%v", err)
	}

	// Test driver with loopback allowed still blocks redirects to private/metadata IPs and non-media MIME types.
	testDrv := newSunoV0Driver(nil)
	testDrv.allowLoopbackMedia = true
	if _, _, err := testDrv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, srv.URL+"/redirect-to-meta"); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("expected redirect to metadata IP blocked, got err=%v", err)
	}
	if _, _, err := testDrv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, srv.URL+"/html"); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("expected HTML rejected as invalid media, got err=%v", err)
	}
	if _, _, err := testDrv.FetchMedia(context.Background(), biz.SunoUpstreamRequest{}, srv.URL+"/json"); !errors.Is(err, biz.ErrSunoMediaInvalid) {
		t.Fatalf("expected JSON rejected as invalid media, got err=%v", err)
	}
	data, ct, err := testDrv.FetchClipAudio(context.Background(), biz.SunoUpstreamRequest{}, "c1", srv.URL+"/mp3")
	if err != nil || len(data) == 0 || !strings.HasPrefix(ct, "audio/") {
		t.Fatalf("expected valid mp3 accepted, got len=%d ct=%q err=%v", len(data), ct, err)
	}
}

func TestSunoV0DriverUploadMIDIAndTranscribe(t *testing.T) {
	store := newMemV0TestObjectStore()
	store.objs["files/mid-1"] = []byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x01\xe0")

	var midiTaskPolls atomic.Int32
	var gotMIDIIdem string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v0/files":
			mr, err := r.MultipartReader()
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			p, err := mr.NextPart()
			if err != nil || p.FormName() != "file" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.ReadAll(p)
			_, _ = w.Write([]byte(`{"id":"remote-file-99","status":"ready"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v0/midi/uploads":
			_, _ = w.Write([]byte(`{"task_id":"remote-midi-up-1","status":"submitted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/remote-midi-up-1":
			_, _ = w.Write([]byte(`{"id":"remote-midi-up-1","status":"complete","midi_upload":{"midi_upload_id":"up-midi-777"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/clip-1/midi":
			gotMIDIIdem = r.Header.Get("Idempotency-Key")
			_, _ = w.Write([]byte(`{"task_id":"remote-midi-job-1","status":"submitted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/remote-midi-job-1":
			if midiTaskPolls.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"remote-midi-job-1","status":"queued"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"remote-midi-job-1","status":"complete","midi":{"status":"ok","url":"` + srv.URL + `/dl/test.mid","instruments":[{"name":"Piano","program":0,"is_drum":false,"note_count":1,"notes":[{"pitch":60,"start":0,"end":0.5,"velocity":0.8}]}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/dl/test.mid":
			w.Header().Set("Content-Type", "audio/midi")
			_, _ = w.Write([]byte("MThd-fake-midi-bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv := newSunoV0Driver(store)
	drv.uploadPollEvery = 5 * time.Millisecond
	drv.allowLoopbackMedia = true
	acc := &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeV0, BaseURL: srv.URL}
	ctx := context.Background()

	// Upload MIDI via /v0/files -> /v0/midi/uploads -> poll /v0/tasks/{id}.
	upResp, err := drv.Forward(ctx, biz.SunoUpstreamRequest{
		Method:          http.MethodPost,
		Path:            "/v0/midi/uploads",
		AccessToken:     "sk-v0",
		Account:         acc,
		UploadObjectKey: "files/mid-1",
	})
	if err != nil || upResp.StatusCode != http.StatusOK || !strings.Contains(string(upResp.Body), "up-midi-777") {
		t.Fatalf("MIDI upload failed: resp=%+v err=%v", upResp, err)
	}

	// TranscribeMIDI: 1st call creates upstream task (with Idempotency-Key), 2nd polls processing, 3rd completes & persists.
	res1, err := drv.TranscribeMIDI(ctx, biz.SunoUpstreamRequest{Account: acc, AccessToken: "sk-v0", IdempotencyKey: "midi-idem-1"}, "clip-1")
	if err != nil || res1.Status != "processing" || res1.UpstreamTaskID != "remote-midi-job-1" || gotMIDIIdem != "midi-idem-1" {
		t.Fatalf("TranscribeMIDI step 1: res=%+v err=%v idem=%q", res1, err, gotMIDIIdem)
	}
	res2, err := drv.TranscribeMIDI(ctx, biz.SunoUpstreamRequest{Account: acc, AccessToken: "sk-v0", UpstreamTaskID: res1.UpstreamTaskID}, "clip-1")
	if err != nil || res2.Status != "processing" {
		t.Fatalf("TranscribeMIDI step 2: res=%+v err=%v", res2, err)
	}
	res3, err := drv.TranscribeMIDI(ctx, biz.SunoUpstreamRequest{Account: acc, AccessToken: "sk-v0", UpstreamTaskID: res1.UpstreamTaskID}, "clip-1")
	if err != nil || res3.Status != "ok" || len(res3.Instruments) != 1 {
		t.Fatalf("TranscribeMIDI step 3: res=%+v err=%v", res3, err)
	}
	if string(store.objs[res3.ObjectKey]) != "MThd-fake-midi-bytes" {
		t.Fatalf("stored midi bytes mismatch: %q", string(store.objs[res3.ObjectKey]))
	}
}

func TestSunoV0AccountAndTaskSQLitePersistence(t *testing.T) {
	d := sqliteData(t, ":memory:")
	ctx := context.Background()
	accRepo := NewSunoAccountRepo(d)
	taskRepo := NewSunoTaskRepo(d)

	// Create v0 account with base_url.
	acc, err := accRepo.Create(ctx, &biz.SunoAccount{
		Name:                 "HUM Music Cloud",
		AuthType:             biz.SunoAuthTypeV0,
		BaseURL:              "https://api.humdock.com",
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierFree,
		CredentialsEncrypted: "sealed-v0-key",
		Priority:             0,
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("Create v0 account: %v", err)
	}
	if acc.AuthType != biz.SunoAuthTypeV0 || acc.BaseURL != "https://api.humdock.com" {
		t.Fatalf("unexpected created v0 account: %+v", acc)
	}

	// CHECK constraint rejects unsupported auth_type.
	if _, err := accRepo.Create(ctx, &biz.SunoAccount{
		Name:                 "bad-type",
		AuthType:             "legacy",
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierFree,
		CredentialsEncrypted: "sealed",
		Weight:               1,
	}); err == nil {
		t.Fatalf("expected CHECK constraint failure for auth_type=legacy")
	}

	// Update base_url and rotate sealed credentials.
	newSealed := "sealed-v0-key-v2"
	updated, err := accRepo.Update(ctx, acc.ID, biz.SunoAccountUpdateInput{
		Name:                 "HUM Cloud Updated",
		Priority:             50,
		Weight:               2,
		BaseURL:              "https://eu.api.humdock.com",
		CredentialsEncrypted: &newSealed,
	})
	if err != nil {
		t.Fatalf("Update v0 account: %v", err)
	}
	if updated.BaseURL != "https://eu.api.humdock.com" || updated.CredentialsEncrypted != newSealed {
		t.Fatalf("unexpected updated v0 account: %+v", updated)
	}

	// SunoTask.MarkSubmittedRemote persists upstream_task_id + RemotePoll metadata
	// and is picked up by ListStaleRemoteTasks (not ListStaleSubmitted).
	taskID := uuid.New()
	if err := taskRepo.Create(ctx, &biz.SunoTask{
		ID:        taskID,
		RequestID: "req-v0-sqlite-1",
		APIKeyID:  uuid.New(),
		Operation: "generate",
		Status:    biz.ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("Create task: %v", err)
	}
	marked, applied, err := taskRepo.MarkSubmittedRemote(ctx, taskID, acc.ID, "remote-task-xyz", 0, &biz.SunoTaskRemotePollMeta{
		MaxMode:  true,
		StemMode: "twelve",
	})
	if err != nil || !applied || marked.UpstreamTaskID != "remote-task-xyz" || marked.Status != biz.ClipUpstreamQueued {
		t.Fatalf("MarkSubmittedRemote: task=%+v applied=%v err=%v", marked, applied, err)
	}
	if marked.Result == nil || marked.Result.RemotePoll == nil || !marked.Result.RemotePoll.MaxMode || marked.Result.RemotePoll.StemMode != "twelve" {
		t.Fatalf("expected RemotePoll metadata persisted, got %+v", marked.Result)
	}

	future := time.Now().UTC().Add(time.Minute)
	staleSub, err := taskRepo.ListStaleSubmitted(ctx, future, future, 10)
	if err != nil {
		t.Fatalf("ListStaleSubmitted: %v", err)
	}
	if len(staleSub) != 0 {
		t.Fatalf("expected remote task excluded from ListStaleSubmitted, got %d", len(staleSub))
	}
	staleRem, err := taskRepo.ListStaleRemoteTasks(ctx, future, 10)
	if err != nil {
		t.Fatalf("ListStaleRemoteTasks: %v", err)
	}
	if len(staleRem) != 1 || staleRem[0].ID != taskID || staleRem[0].UpstreamTaskID != "remote-task-xyz" {
		t.Fatalf("unexpected ListStaleRemoteTasks: %+v", staleRem)
	}
}

func TestSunoV0SQLiteMigrationDownBlocksDataLoss(t *testing.T) {
	ctx := context.Background()
	dbPath := t.TempDir() + "/rollback-guard.db"

	// 1. Migrate up and insert a v0 account; Down MUST fail rather than silently dropping it.
	d := sqliteData(t, dbPath)
	provider, err := goose.NewProvider(goose.DialectSQLite3, d.sqlDB, migrationssqlite.FS)
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	accRepo := NewSunoAccountRepo(d)
	v0Acc, err := accRepo.Create(ctx, &biz.SunoAccount{
		Name:                 "HUM Cloud",
		AuthType:             biz.SunoAuthTypeV0,
		BaseURL:              "https://api.humdock.com",
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierFree,
		CredentialsEncrypted: "sealed",
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("create v0 account: %v", err)
	}
	if _, err := provider.Down(ctx); err == nil {
		t.Fatalf("expected SQLite Down migration to abort when a v0 account exists")
	}

	// Verify the v0 account was NOT deleted when Down aborted.
	if got, err := accRepo.Get(ctx, v0Acc.ID); err != nil || got == nil || got.AuthType != biz.SunoAuthTypeV0 {
		t.Fatalf("v0 account should remain intact after aborted rollback: got=%+v err=%v", got, err)
	}

	// 2. Remove the v0 account, insert a task with non-empty upstream_task_id; Down MUST still abort.
	if err := accRepo.Delete(ctx, v0Acc.ID); err != nil {
		t.Fatalf("delete v0 account: %v", err)
	}
	taskRepo := NewSunoTaskRepo(d)
	if err := taskRepo.Create(ctx, &biz.SunoTask{
		ID:             uuid.New(),
		RequestID:      "req-rollback-guard",
		APIKeyID:       uuid.New(),
		UpstreamTaskID: "remote-123",
		Operation:      "generate",
		Status:         biz.ClipUpstreamQueued,
	}); err != nil {
		t.Fatalf("create remote task: %v", err)
	}
	if _, err := provider.Down(ctx); err == nil {
		t.Fatalf("expected SQLite Down migration to abort when a task has non-empty upstream_task_id")
	}
}

func TestSunoV0DriverIdempotencyKeyTransparentlyReconnectsOnStaleKeepAlive(t *testing.T) {
	// Prime a keep-alive connection with a GET, then drop the pooled connection
	// on the first POST carrying Idempotency-Key. With standard bytes.NewReader
	// (no noRetryBody), Go's net/http transparently reconnects and succeeds.
	var midiPostCount atomic.Int32
	var gotIdemKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/warmup":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"warmup","status":"queued"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/clip-1/midi":
			gotIdemKey = r.Header.Get("Idempotency-Key")
			if midiPostCount.Add(1) == 1 {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"remote-midi-reconnected"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv := newSunoV0Driver(newMemV0TestObjectStore())
	acc := &biz.SunoAccount{
		ID:       uuid.New(),
		AuthType: biz.SunoAuthTypeV0,
		BaseURL:  srv.URL,
	}

	if _, err := drv.Forward(context.Background(), biz.SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/tasks/warmup",
		AccessToken: "hum_test_key",
		Account:     acc,
	}); err != nil {
		t.Fatalf("warmup GET failed: %v", err)
	}

	res, err := drv.TranscribeMIDI(context.Background(), biz.SunoUpstreamRequest{
		AccessToken:    "hum_test_key",
		Account:        acc,
		IdempotencyKey: "midi-idem-key-1",
	}, "clip-1")
	if err != nil {
		t.Fatalf("expected transparent reconnect on stale keep-alive EOF, got err=%v", err)
	}
	if res == nil || res.UpstreamTaskID != "remote-midi-reconnected" || gotIdemKey != "midi-idem-key-1" {
		t.Fatalf("unexpected MIDI result=%+v idem=%q", res, gotIdemKey)
	}
	if got := midiPostCount.Load(); got != 2 {
		t.Fatalf("expected net/http keep-alive reconnect (2 attempts), got %d", got)
	}
}

func TestSunoTaskRepoSQLiteAtomicUsageRecordedAndStaleMIDIRecovery(t *testing.T) {
	ctx := context.Background()
	d := sqliteData(t, t.TempDir()+"/task-atomic.db")

	keyRepo := NewSunoAPIKeyRepo(d)
	apiKey, err := keyRepo.Create(ctx, biz.SunoAPIKeyInput{
		Name: "atomic-usage-key",
	}, "hash-atomic-usage-key", "sk-test...key")
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	accID := uuid.New()
	taskRepo := NewSunoTaskRepo(d)
	taskID := uuid.New()
	if err := taskRepo.Create(ctx, &biz.SunoTask{
		ID:             taskID,
		RequestID:      "req-sqlite-atomic-usage",
		APIKeyID:       apiKey.ID,
		AccountID:      &accID,
		UpstreamTaskID: "remote-sqlite-1",
		Operation:      "midi",
		Status:         biz.ClipUpstreamQueued,
		Result:         &biz.SunoTaskResult{RemotePoll: &biz.SunoTaskRemotePollMeta{SourceAudioID: "clip-midi-1"}},
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Verify ListStaleRemoteTasks includes accepted v0 MIDI tasks (upstream_task_id != "").
	staleRemote, err := taskRepo.ListStaleRemoteTasks(ctx, time.Now().UTC().Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("ListStaleRemoteTasks: %v", err)
	}
	if len(staleRemote) != 1 || staleRemote[0].ID != taskID || staleRemote[0].Operation != "midi" {
		t.Fatalf("expected stale accepted v0 MIDI task in ListStaleRemoteTasks, got %+v", staleRemote)
	}

	now := time.Now().UTC()
	if _, applied, err := taskRepo.UpdateStatus(ctx, taskID, biz.SunoTaskUpdate{
		Result: &biz.SunoTaskResult{
			RemotePoll: &biz.SunoTaskRemotePollMeta{ClipsSynced: true},
		},
		RecordRemoteKeyUsage: &biz.SunoTaskKeyUsage{
			APIKeyID: apiKey.ID,
			Success:  true,
			Songs:    2,
			At:       now,
		},
	}); err != nil || !applied {
		t.Fatalf("atomic finalize failed: applied=%v err=%v", applied, err)
	}

	// Stale snapshot attempting to overwrite UsageRecorded/ClipsSynced back to
	// false AND re-record key usage MUST preserve true flags and not double-count.
	updated, applied, err := taskRepo.UpdateStatus(ctx, taskID, biz.SunoTaskUpdate{
		Result: &biz.SunoTaskResult{
			RemotePoll: &biz.SunoTaskRemotePollMeta{ClipsSynced: false, UsageRecorded: false},
		},
		RecordRemoteKeyUsage: &biz.SunoTaskKeyUsage{
			APIKeyID: apiKey.ID,
			Success:  true,
			Songs:    2,
			At:       now,
		},
	})
	if err != nil || !applied {
		t.Fatalf("stale update failed: applied=%v err=%v", applied, err)
	}
	if updated.Result == nil || updated.Result.RemotePoll == nil || !updated.Result.RemotePoll.UsageRecorded || !updated.Result.RemotePoll.ClipsSynced {
		t.Fatalf("expected monotonic UsageRecorded=true & ClipsSynced=true preserved in SQLite, got %+v", updated.Result)
	}
	gotKey, err := keyRepo.Get(ctx, apiKey.ID)
	if err != nil {
		t.Fatalf("get api key: %v", err)
	}
	if gotKey.TotalCalls != 1 || gotKey.SuccessfulCalls != 1 || gotKey.Songs != 2 {
		t.Fatalf("expected SQLite atomic key usage once (calls=1, ok=1, songs=2), got %+v", gotKey)
	}
}

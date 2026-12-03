package biz

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

type fakeRemoteAudioFetcher struct {
	fn    func(rawURL string) ([]byte, *SunoRemoteAudio, error)
	calls int
}

func (f *fakeRemoteAudioFetcher) FetchAudioToStore(ctx context.Context, rawURL string, maxBytes int64, dst ObjectStore, key string) (*SunoRemoteAudio, error) {
	f.calls++
	if maxBytes != SunoImportMaxBytes {
		return nil, errors.New("unexpected size cap")
	}
	data, meta, err := f.fn(rawURL)
	if err != nil {
		return nil, err
	}
	if _, perr := dst.Put(ctx, key, bytes.NewReader(data), int64(len(data)), firstNonEmpty(meta.ContentType, "application/octet-stream")); perr != nil {
		return nil, perr
	}
	if meta.Size == 0 {
		meta.Size = int64(len(data))
	}
	return meta, nil
}

var importedAudio = []byte("ID3-not-really-an-mp3")

func importFixture(t *testing.T) (*gatewayFixture, string, *SunoAccount, *memSunoClipRepo, *memSunoTaskRepo, *memSunoClipQueue, *memObjectStore, *fakeRemoteAudioFetcher) {
	t.Helper()
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 1, "tok1")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	fetcher := &fakeRemoteAudioFetcher{fn: func(string) ([]byte, *SunoRemoteAudio, error) {
		return importedAudio, &SunoRemoteAudio{Filename: "song.mp3", ContentType: "audio/mpeg"}, nil
	}}
	f.uc.UseRemoteAudioFetcher(fetcher)
	return f, rawKey, acc, clipRepo, taskRepo, queue, store, fetcher
}

func importRequest(rawKey string) SunoGatewayRequest {
	return SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/imports",
		BearerToken: rawKey,
		ContentType: "application/json",
		Body:        []byte(`{"url":"https://cdn.example.com/a/song.mp3?sig=secret","title":"My song"}`),
		Route: &SunoGatewayRoute{
			Operation:       SunoOperationImport,
			Capability:      SunoCapUpload,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			FreeCredits:     true,
			TracksAsyncClip: true,
		},
	}
}

func enqueueImport(t *testing.T, f *gatewayFixture, rawKey string, queue *memSunoClipQueue) SunoSubmitClipPayload {
	t.Helper()
	resp := f.uc.Handle(context.Background(), importRequest(rawKey))
	if resp.StatusCode != http.StatusOK || !bytes.Contains(resp.Body, []byte(`"task_id"`)) {
		t.Fatalf("Handle = %d %s; want a task receipt", resp.StatusCode, resp.Body)
	}
	if len(queue.submits) != 1 {
		t.Fatalf("submits = %d; want the import queued once", len(queue.submits))
	}
	return queue.submits[0]
}

// Import runs in two attempts: the first streams the URL into ObjectStore and
// hands off to a fresh attempt so Suno upload gets its own full attempt timeout;
// the second streams straight from ObjectStore without buffering in req.Body.
func TestImportUploadsTheFetchedFile(t *testing.T) {
	f, rawKey, acc, clipRepo, taskRepo, queue, store, fetcher := importFixture(t)
	var sent SunoUpstreamRequest
	driverCalls := 0
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		driverCalls++
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1","status":"complete"}`)}, nil
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)

	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil || task.Operation != SunoOperationImport || task.Result == nil ||
		len(task.Result.PendingObjectKeys) != 1 || task.Result.PendingObjectKeys[0] != importSourceKey(payload.TaskID) {
		t.Fatalf("task = %+v, %v; want an import naming its file for the sweep", task, err)
	}

	// Phase 1 delivery: download to ObjectStore and hand off to Attempt+1.
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip phase 1: %v", err)
	}
	if driverCalls != 0 || fetcher.calls != 1 {
		t.Fatalf("phase 1: driverCalls=%d fetches=%d; want 0 and 1", driverCalls, fetcher.calls)
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; !ok {
		t.Fatal("phase 1 should keep stored file for upload attempt")
	}
	if len(queue.submits) != 2 || queue.submits[1].Attempt != payload.Attempt+1 || queue.submits[1].ImportFilename != "song.mp3" {
		t.Fatalf("submits = %+v; want immediate handoff to attempt 2", queue.submits)
	}

	// Phase 2 delivery: stream straight from ObjectStore to Suno.
	if err := f.uc.SubmitClip(ctx, queue.submits[1]); err != nil {
		t.Fatalf("SubmitClip phase 2: %v", err)
	}
	if sent.Method != http.MethodPost || sent.Path != "/v0/audio/uploads" {
		t.Fatalf("driver got %s %s; want POST /v0/audio/uploads", sent.Method, sent.Path)
	}
	if sent.UploadObjectKey != importSourceKey(payload.TaskID) || sent.UploadFilename != "song.mp3" || sent.UploadTitle != "My song" || len(sent.Body) != 0 {
		t.Fatalf("sent = key:%q file:%q title:%q body:%d; want streaming upload metadata with empty body",
			sent.UploadObjectKey, sent.UploadFilename, sent.UploadTitle, len(sent.Body))
	}
	clip, err := clipRepo.GetByClipID(ctx, "up-1")
	if err != nil || clip.TaskID == nil || *clip.TaskID != payload.TaskID || clip.Operation != "upload" || clip.CreditsUsed != 0 || clip.AccountID != acc.ID {
		t.Fatalf("clip = %+v, %v; want the uploaded clip under the task, free", clip, err)
	}
	if task, _ := taskRepo.Get(ctx, payload.TaskID); !task.IsSubmitted() {
		t.Fatalf("task = %+v; want it submitted", task)
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; ok {
		t.Fatal("the fetched file was kept after Suno took the upload")
	}
	if fetcher.calls != 1 {
		t.Fatalf("fetches = %d; want 1", fetcher.calls)
	}
}

// A link that cannot be fetched is the client's: the task ends at once, no
// account is tried and none is held responsible.
func TestImportFailsForABadLinkWithoutTouchingAccounts(t *testing.T) {
	f, rawKey, acc, _, taskRepo, queue, store, fetcher := importFixture(t)
	fetcher.fn = func(string) ([]byte, *SunoRemoteAudio, error) {
		return nil, nil, &SunoRemoteAudioError{Code: RemoteAudioNotFound, Message: "the link was not found"}
	}
	driverCalls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		driverCalls++
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1"}`)}, nil
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamError || task.ErrorStage != ClipErrStageSourceDownload || task.ErrorMessage != "source_not_found: the link was not found" {
		t.Fatalf("task = %+v; want it failed at source_download", task)
	}
	if driverCalls != 0 || len(queue.submits) != 1 {
		t.Fatalf("driver calls = %d, submits = %d; want neither", driverCalls, len(queue.submits))
	}
	if got := accountOf(t, f, acc.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("account = %s, cooldown %v; a bad link is not its fault", got.Status, got.CooldownUntil)
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; ok {
		t.Fatal("an object was left behind")
	}
}

// A site that is down or slow is tried again under the same deadline.
func TestImportWaitsOutATemporaryFailure(t *testing.T) {
	f, rawKey, _, clipRepo, taskRepo, queue, _, fetcher := importFixture(t)
	first := true
	fetcher.fn = func(string) ([]byte, *SunoRemoteAudio, error) {
		if first {
			first = false
			return nil, nil, &SunoRemoteAudioError{Code: RemoteAudioUnreachable, Message: "the link is temporarily unavailable", Temporary: true}
		}
		return importedAudio, &SunoRemoteAudio{ContentType: "audio/mpeg"}, nil
	}
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1","status":"complete"}`)}, nil
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 2 || queue.submits[1].Attempt != payload.Attempt+1 || !queue.submits[1].DeadlineAt.Equal(payload.DeadlineAt) {
		t.Fatalf("submits = %+v; want the import put back once under the same deadline", queue.submits)
	}
	if task, _ := taskRepo.Get(ctx, payload.TaskID); task.Status != ClipUpstreamSubmitted || task.IsSubmitted() {
		t.Fatalf("task = %+v; want it still waiting", task)
	}
	// Attempt 2 downloads and hands off to attempt 3.
	if err := f.uc.SubmitClip(ctx, queue.submits[1]); err != nil {
		t.Fatalf("SubmitClip attempt 2: %v", err)
	}
	if len(queue.submits) != 3 {
		t.Fatalf("submits = %d; want handoff to upload attempt 3", len(queue.submits))
	}
	// Attempt 3 uploads to Suno.
	if err := f.uc.SubmitClip(ctx, queue.submits[2]); err != nil {
		t.Fatalf("SubmitClip attempt 3: %v", err)
	}
	if clip, err := clipRepo.GetByClipID(ctx, "up-1"); err != nil || clip.TaskID == nil || *clip.TaskID != payload.TaskID {
		t.Fatalf("clip = %+v, %v", clip, err)
	}
}

// Past its deadline a site that stays down ends the task with what it met.
func TestImportGivesUpOnATemporaryFailureAtTheDeadline(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue, _, fetcher := importFixture(t)
	fetcher.fn = func(string) ([]byte, *SunoRemoteAudio, error) {
		return nil, nil, &SunoRemoteAudioError{Code: RemoteAudioTimeout, Message: "the link took too long to answer", Temporary: true}
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)
	payload.DeadlineAt = time.Now().Add(time.Second)

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamError || task.ErrorStage != ClipErrStageSourceDownload || task.ErrorMessage != "source_timeout: the link took too long to answer" {
		t.Fatalf("task = %+v; want it failed at source_download", task)
	}
	if len(queue.submits) != 1 {
		t.Fatalf("submits = %d; want no retry past the deadline", len(queue.submits))
	}
}

// A delivery that finds the deadline passed ends the task and deletes the
// file an earlier delivery stored.
func TestImportPastItsDeadlineDeletesTheStoredFile(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue, store, fetcher := importFixture(t)
	fetcher.fn = func(string) ([]byte, *SunoRemoteAudio, error) {
		t.Fatal("the file was fetched past the deadline")
		return nil, nil, nil
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)
	store.objects[importSourceKey(payload.TaskID)] = []byte("stored-bytes")
	payload.DeadlineAt = time.Now().Add(-time.Second)

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if !task.IsTerminal() || task.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("task = %+v; want it ended as submit_timeout", task)
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; ok {
		t.Fatal("the stored file was left behind")
	}
}

// An import the queue gave up on leaves no stored file behind.
func TestImportAbandonedByTheQueueDeletesTheStoredFile(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue, store, _ := importFixture(t)
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)
	store.objects[importSourceKey(payload.TaskID)] = []byte("stored-bytes")

	f.uc.AbandonSubmission(ctx, payload, context.DeadlineExceeded)

	if task, _ := taskRepo.Get(ctx, payload.TaskID); !task.IsTerminal() {
		t.Fatalf("task = %+v; want it failed", task)
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; ok {
		t.Fatal("the stored file was left behind")
	}
}

// An import the sweep gives up on leaves no stored file behind either.
func TestImportGivenUpBySweepDeletesTheStoredFile(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue, store, _ := importFixture(t)
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)
	store.objects[importSourceKey(payload.TaskID)] = []byte("stored-bytes")
	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil {
		t.Fatal(err)
	}

	if !f.uc.pipeline.giveUpUnrecordedTask(ctx, task) {
		t.Fatal("the sweep did not give the import up")
	}
	if _, ok := store.objects[importSourceKey(payload.TaskID)]; ok {
		t.Fatal("the stored file was left behind")
	}
}

// A redelivery reuses the file an earlier delivery stored.
func TestImportReusesTheStoredFile(t *testing.T) {
	f, rawKey, _, clipRepo, _, queue, store, fetcher := importFixture(t)
	fetcher.fn = func(string) ([]byte, *SunoRemoteAudio, error) {
		t.Fatal("the file was fetched again")
		return nil, nil, nil
	}
	var sent SunoUpstreamRequest
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1","status":"complete"}`)}, nil
	}
	ctx := context.Background()
	payload := enqueueImport(t, f, rawKey, queue)
	store.objects[importSourceKey(payload.TaskID)] = []byte("stored-bytes")

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if sent.UploadObjectKey != importSourceKey(payload.TaskID) || sent.UploadFilename != "song.mp3" {
		t.Fatalf("sent = key:%q file:%q; want stored key named after the link", sent.UploadObjectKey, sent.UploadFilename)
	}
	if _, err := clipRepo.GetByClipID(ctx, "up-1"); err != nil {
		t.Fatalf("clip: %v", err)
	}
}

// Without the task queue an import cannot run: it is refused, not sent on.
func TestImportNeedsTheTaskQueue(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	f.addAccount(t, "acc1", 1, "tok1")
	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{}`)}, nil
	}
	resp := f.uc.Handle(context.Background(), importRequest(rawKey))
	if resp.StatusCode != http.StatusServiceUnavailable || !bytes.Contains(resp.Body, []byte("import_unavailable")) || called {
		t.Fatalf("Handle = %d %s, driver called %v; want 503 import_unavailable", resp.StatusCode, resp.Body, called)
	}
}

func TestImportFilename(t *testing.T) {
	cases := []struct{ url, given, want string }{
		{"https://x.com/a/song.mp3?sig=1", "", "song.mp3"},
		{"https://x.com/a/my%20song.m4a", "", "my song.m4a"},
		{"https://x.com/", "", ""},
		{"https://x.com/a/b.bin", "given.mp3", "given.mp3"},
		{"https://x.com/a/b.bin", "../../etc/passwd", "passwd"},
	}
	for _, tc := range cases {
		if got := importFilename(tc.url, tc.given); got != tc.want {
			t.Errorf("importFilename(%q, %q) = %q; want %q", tc.url, tc.given, got, tc.want)
		}
	}
}

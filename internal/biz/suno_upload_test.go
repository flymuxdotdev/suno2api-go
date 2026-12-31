package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type uploadFixture struct {
	*gatewayFixture
	rawKey      string
	account     *SunoAccount
	clips       *memSunoClipRepo
	tasks       *memSunoTaskRepo
	queue       *memSunoClipQueue
	store       *memObjectStore
	files       *SunoFileUsecase
	fileRepo    *memSunoFileRepo
	fileQueue   *memSunoFileQueue
	fileFetcher *fakeRemoteFetcher
}

func newUploadFixture(t *testing.T) *uploadFixture {
	t.Helper()
	g := newGatewayFixture()
	rawKey, _ := g.addKey(t, "k1")
	acc := g.addAccount(t, "acc1", 1, "tok1")
	f := &uploadFixture{
		gatewayFixture: g,
		rawKey:         rawKey,
		account:        acc,
		clips:          newMemSunoClipRepo(),
		tasks:          newMemSunoTaskRepo(),
		queue:          &memSunoClipQueue{},
		store:          newMemObjectStore(),
		fileRepo:       newMemSunoFileRepo(),
		fileQueue:      &memSunoFileQueue{},
		fileFetcher:    &fakeRemoteFetcher{},
	}
	g.uc.pipeline = NewSunoClipPipelineUsecase(f.clips, f.tasks, f.queue, f.store, g.accRepo, g.tokens, nil, []SunoDriver{g.driver})
	f.files = NewSunoFileUsecase(f.fileRepo, f.store, f.fileQueue, f.fileFetcher, g.uc.keys, nil)
	f.files.waitPollInterval = time.Millisecond
	g.uc.fileWaitWindow = 5 * time.Millisecond
	g.uc.UseFiles(f.files)
	return f
}

// readyFile stores data as a ready file, as POST /v0/files does.
func (f *uploadFixture) readyFile(t *testing.T, data []byte) *SunoFile {
	t.Helper()
	file, err := f.files.Create(context.Background(), f.rawKey, SunoFileCreateInput{Body: bytes.NewReader(data), Filename: "evil/../name.wav"})
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func uploadRequest(rawKey, body string) SunoGatewayRequest {
	return SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/uploads",
		BearerToken: rawKey,
		ContentType: "application/json",
		Body:        []byte(body),
		Route: &SunoGatewayRoute{
			Operation:       SunoOperationUpload,
			Capability:      SunoCapUpload,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			FreeCredits:     true,
			TracksAsyncClip: true,
		},
	}
}

func midiUploadRequest(rawKey, body string) SunoGatewayRequest {
	return SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/midi/uploads",
		BearerToken: rawKey,
		ContentType: "application/json",
		Body:        []byte(body),
		Route: &SunoGatewayRoute{
			Operation:     SunoOperationMIDIUpload,
			Capability:    SunoCapUpload,
			RequiredModel: StudioModelV6Wild,
			FixedModel:    true,
			AffinityMode:  AffinityNone,
			EmitsType:     SunoResourceMIDIUpload,
			FreeCredits:   true,
		},
	}
}

func taskIDOf(t *testing.T, resp *SunoGatewayResponse) uuid.UUID {
	t.Helper()
	var out struct {
		TaskID string `json:"task_id"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(resp.Body, &out) != nil {
		t.Fatalf("resp = %d %s; want a task receipt", resp.StatusCode, resp.Body)
	}
	id, err := uuid.Parse(out.TaskID)
	if err != nil {
		t.Fatalf("task_id %q: %v", out.TaskID, err)
	}
	return id
}

// An audio upload reads its file from storage in the background and sends
// Suno the title, never the client's file name.
func TestUploadSendsTheStoredFileToSuno(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("ID3-not-really-an-mp3"))
	var sent SunoUpstreamRequest
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-1","status":"complete"}`)}, nil
	}

	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`","title":"My song"}`)))
	if len(f.queue.submits) != 1 {
		t.Fatalf("submits = %d; want the upload queued", len(f.queue.submits))
	}
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatal(err)
	}
	if sent.Path != "/v0/audio/uploads" || sent.UploadObjectKey != "files/"+file.ID.String() || sent.UploadTitle != "My song" || len(sent.Body) != 0 {
		t.Fatalf("sent = path %q key %q title %q body %d", sent.Path, sent.UploadObjectKey, sent.UploadTitle, len(sent.Body))
	}
	clip, err := f.clips.GetByClipID(ctx, "up-1")
	if err != nil || clip.TaskID == nil || *clip.TaskID != taskID || clip.Operation != SunoOperationUpload || clip.CreditsUsed != 0 {
		t.Fatalf("clip = %+v, %v", clip, err)
	}
	// The file stays for another use.
	if f.store.objects[file.ObjectKey] == nil {
		t.Fatal("the file was deleted after one use")
	}
}

func TestUploadWithoutTitleIsNamedAfterTheFileID(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("ID3"))
	var sent SunoUpstreamRequest
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-2","status":"complete"}`)}, nil
	}
	taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatal(err)
	}
	if sent.UploadTitle != file.ID.String() || strings.Contains(sent.UploadTitle, "name.wav") {
		t.Fatalf("title = %q; want the file id, never the client's file name", sent.UploadTitle)
	}
}

func TestUploadRefusesAFileThatIsNotReady(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	// A link still downloading.
	waiting, _ := f.files.Create(ctx, f.rawKey, SunoFileCreateInput{URL: "https://cdn.example.com/song.mp3"})
	for name, tc := range map[string]struct {
		body string
		code int
		want string
	}{
		"no file_id":    {`{}`, http.StatusBadRequest, "invalid_request"},
		"unknown file":  {`{"file_id":"` + uuid.NewString() + `"}`, http.StatusNotFound, "file_not_found"},
		"still waiting": {`{"file_id":"` + waiting.ID.String() + `"}`, http.StatusConflict, "file_not_ready"},
	} {
		resp := f.uc.Handle(ctx, uploadRequest(f.rawKey, tc.body))
		if resp.StatusCode != tc.code || !bytes.Contains(resp.Body, []byte(`"`+tc.want+`"`)) {
			t.Errorf("%s: %d %s; want %d %s", name, resp.StatusCode, resp.Body, tc.code, tc.want)
		}
	}
	if len(f.queue.submits) != 0 {
		t.Fatalf("submits = %d; want no task for a file that is not ready", len(f.queue.submits))
	}
}

// A file purged before the worker runs fails the task before any account is tried.
func TestUploadOfADeletedFileFailsTheTask(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("ID3"))
	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK}, nil
	}
	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	if err := f.fileRepo.Delete(ctx, file.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatal(err)
	}
	task, _ := f.tasks.Get(ctx, taskID)
	if !task.IsTerminal() || task.ErrorStage != ClipErrStageFile || called {
		t.Fatalf("task = %+v, driver called %v; want it failed at the file stage", task, called)
	}
}

func TestMIDIUploadRunsInTheBackground(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("MThd-score"))
	var sent SunoUpstreamRequest
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"midi_upload_id":"mu-1"}`)}, nil
	}

	taskID := taskIDOf(t, f.uc.Handle(ctx, midiUploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	if len(f.queue.midiUploads) != 1 || f.queue.midiUploads[0].FileID != file.ID {
		t.Fatalf("midi uploads = %+v", f.queue.midiUploads)
	}
	if err := f.uc.ProcessMIDIUpload(ctx, f.queue.midiUploads[0]); err != nil {
		t.Fatal(err)
	}
	if sent.Path != "/v0/midi/uploads" || sent.UploadObjectKey != "files/"+file.ID.String() {
		t.Fatalf("sent = %q %q", sent.Path, sent.UploadObjectKey)
	}
	task, _ := f.tasks.Get(ctx, taskID)
	if task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.MIDIUpload == nil || task.Result.MIDIUpload.MIDIUploadID != "mu-1" {
		t.Fatalf("task = %+v", task)
	}
	// POST /v0/audio with it must run on the account holding the upload.
	res, err := f.resRepo.Get(ctx, SunoResourceMIDIUpload, "mu-1")
	if err != nil || res.AccountID != f.account.ID {
		t.Fatalf("resource = %+v, %v; want it on the uploading account", res, err)
	}
	reply, err := f.uc.pipeline.BuildClientTaskResponse(ctx, task, nil)
	if err != nil || reply.MIDIUpload == nil || reply.MIDIUpload.MIDIUploadID != "mu-1" {
		t.Fatalf("task reply = %+v, %v", reply, err)
	}
}

func TestMIDIUploadRefusesALargeFile(t *testing.T) {
	f := newUploadFixture(t)
	file := f.readyFile(t, make([]byte, SunoMIDIUploadMaxBytes+1))
	resp := f.uc.Handle(context.Background(), midiUploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`))
	if resp.StatusCode != http.StatusRequestEntityTooLarge || len(f.queue.midiUploads) != 0 {
		t.Fatalf("resp = %d %s, queued %d", resp.StatusCode, resp.Body, len(f.queue.midiUploads))
	}
}

func TestMIDIUploadRefusedByTheAccountFailsTheTask(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("not a score"))
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: http.StatusBadRequest, Body: []byte(`{"error":"not a MIDI file","code":"invalid_request"}`)}, nil
	}
	taskID := taskIDOf(t, f.uc.Handle(ctx, midiUploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	if err := f.uc.ProcessMIDIUpload(ctx, f.queue.midiUploads[0]); err != nil {
		t.Fatalf("ProcessMIDIUpload = %v; want the task failed, not retried", err)
	}
	if task, _ := f.tasks.Get(ctx, taskID); task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v; want error", task)
	}
}

// Without the task queue an upload cannot run: it is refused, not sent on.
func TestUploadNeedsTheTaskQueue(t *testing.T) {
	f := newUploadFixture(t)
	file := f.readyFile(t, []byte("ID3"))
	f.uc.pipeline = nil
	resp := f.uc.Handle(context.Background(), uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("resp = %d %s; want 503", resp.StatusCode, resp.Body)
	}
}

func TestUploadTransientResolveErrorRetriesInsteadOfFailingTask(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("ID3"))
	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))

	// Simulate transient DB failure when worker resolves the file.
	f.fileRepo.getErr = errors.New("postgres connection reset")
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip = %v; want safe requeue via waitForSubmit", err)
	}
	task, err := f.tasks.Get(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.IsTerminal() {
		t.Fatalf("task became terminal (%s: %s) on transient DB error; want retry", task.Status, task.ErrorMessage)
	}
	if len(f.queue.submits) != 2 {
		t.Fatalf("submits = %d; want retry attempt enqueued", len(f.queue.submits))
	}

	// Persistent prepareUpload failure stops once maxSubmitGatewayFailures is reached.
	for i := 1; i < maxSubmitGatewayFailures; i++ {
		if err := f.uc.SubmitClip(ctx, f.queue.submits[len(f.queue.submits)-1]); err != nil {
			t.Fatalf("delivery %d SubmitClip: %v", i+1, err)
		}
	}
	task, _ = f.tasks.Get(ctx, taskID)
	if !task.IsTerminal() || task.ErrorStage != ClipErrStageFile {
		t.Fatalf("after %d gateway failures task = %+v; want terminal at file stage", maxSubmitGatewayFailures, task)
	}
}

func TestUploadMissingObjectInStorageFailsFastBeforeTryingAccount(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("ID3-audio"))
	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK}, nil
	}

	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	// Delete the object directly from storage while leaving the Postgres row ready.
	delete(f.store.objects, file.ObjectKey)

	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if called {
		t.Fatal("driver must not be called when upload object is missing in storage")
	}
	if len(f.queue.submits) != 1 {
		t.Fatalf("submits = %d; missing object must fail fast without requeuing", len(f.queue.submits))
	}
	task, _ := f.tasks.Get(ctx, taskID)
	if !task.IsTerminal() || task.Status != ClipUpstreamError || task.ErrorStage != ClipErrStageFile {
		t.Fatalf("task = %+v; want terminal error at file stage", task)
	}
}

func TestTrimErrPreservesValidUTF8(t *testing.T) {
	// 511 ASCII bytes + a 3-byte Chinese character ("中") puts byte 512 in the middle of the rune.
	input := strings.Repeat("a", 511) + "中文错误详情"
	got := trimErr(input)
	if len(got) > 512 {
		t.Fatalf("len(trimErr) = %d; want <= 512", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("trimErr produced invalid UTF-8: %q", got)
	}
	if got != strings.Repeat("a", 511) {
		t.Fatalf("trimErr = %q; want truncated cleanly before multi-byte rune", got)
	}
}

func TestAudioUploadFromFileURLAsyncFlow(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()

	// Both file_id and file_url -> 400.
	resp := f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_id":"f-1","file_url":"https://cdn.example.com/a.mp3"}`))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("both file_id and file_url: %d %s", resp.StatusCode, resp.Body)
	}

	// Valid file_url -> returns task_id immediately, queues file:fetch on files queue,
	// and strips the raw URL from SunoSubmitClipPayload.Body.
	secretURL := "https://cdn.example.com/song.mp3?token=super-secret-sig"
	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_url":"`+secretURL+`","title":"My URL Song"}`)))
	if len(f.fileQueue.fetches) != 1 || f.fileQueue.fetches[0].URL != secretURL || f.fileQueue.fetches[0].MaxBytes != SunoFileMaxBytes {
		t.Fatalf("file fetches = %+v", f.fileQueue.fetches)
	}
	if len(f.queue.submits) != 1 {
		t.Fatalf("submits = %d; want 1", len(f.queue.submits))
	}
	if strings.Contains(string(f.queue.submits[0].Body), "super-secret-sig") || strings.Contains(string(f.queue.submits[0].Body), "file_url") {
		t.Fatalf("submit payload leaked file_url: %s", f.queue.submits[0].Body)
	}

	// While file is still processing, SubmitClip requeues without incrementing GatewayFailures.
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip(processing): %v", err)
	}
	if len(f.queue.submits) != 2 || f.queue.submits[1].Attempt != 2 || f.queue.submits[1].GatewayFailures != 0 {
		t.Fatalf("requeued submit = %+v; want Attempt=2 GatewayFailures=0", f.queue.submits)
	}

	// Complete file:fetch -> object is stored in S3 under files/{id}, then SubmitClip uploads it.
	f.fileFetcher.data = []byte("ID3-fetched-from-url")
	if err := f.files.ProcessFetch(ctx, f.fileQueue.fetches[0]); err != nil {
		t.Fatalf("ProcessFetch: %v", err)
	}
	expectedKey := SunoFileObjectKey(f.fileQueue.fetches[0].FileID)
	if string(f.store.objects[expectedKey]) != "ID3-fetched-from-url" {
		t.Fatalf("stored object %s = %q", expectedKey, f.store.objects[expectedKey])
	}
	var sent SunoUpstreamRequest
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		sent = in
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"up-url-1","status":"complete"}`)}, nil
	}
	if err := f.uc.SubmitClip(ctx, f.queue.submits[1]); err != nil {
		t.Fatalf("SubmitClip(ready): %v", err)
	}
	if sent.UploadObjectKey != expectedKey || sent.UploadTitle != "My URL Song" {
		t.Fatalf("driver got key=%q title=%q; want %q / %q", sent.UploadObjectKey, sent.UploadTitle, expectedKey, "My URL Song")
	}
	if task, _ := f.tasks.Get(ctx, taskID); !task.IsSubmitted() {
		t.Fatalf("task = %+v; want submitted", task)
	}

	// Permanent fetch error (404) fails task fast at ClipErrStageFile without touching Suno.
	f.fileFetcher.err = &SunoRemoteFetchError{Code: RemoteFetchNotFound, Message: "the link returned HTTP 404"}
	taskID2 := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_url":"https://cdn.example.com/missing.mp3"}`)))
	if err := f.files.ProcessFetch(ctx, f.fileQueue.fetches[1]); err != nil {
		t.Fatalf("ProcessFetch(404): %v", err)
	}
	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK}, nil
	}
	if err := f.uc.SubmitClip(ctx, f.queue.submits[len(f.queue.submits)-1]); err != nil {
		t.Fatalf("SubmitClip(failed fetch): %v", err)
	}
	if called {
		t.Fatal("driver must not be called when file_url fetch failed")
	}
	task2, _ := f.tasks.Get(ctx, taskID2)
	if task2.Status != ClipUpstreamError || task2.ErrorStage != ClipErrStageFile || !strings.Contains(task2.ErrorMessage, RemoteFetchNotFound) {
		t.Fatalf("task2 = %+v; want error/file mentioning %s", task2, RemoteFetchNotFound)
	}
}

func TestMIDIUploadFromFileURLAsyncFlow(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()

	taskID := taskIDOf(t, f.uc.Handle(ctx, midiUploadRequest(f.rawKey, `{"file_url":"https://cdn.example.com/melody.mid"}`)))
	if len(f.fileQueue.fetches) != 1 || f.fileQueue.fetches[0].MaxBytes != SunoMIDIUploadMaxBytes {
		t.Fatalf("midi file fetches = %+v; want MaxBytes=%d", f.fileQueue.fetches, SunoMIDIUploadMaxBytes)
	}
	if len(f.queue.midiUploads) != 1 {
		t.Fatalf("midiUploads = %d; want 1", len(f.queue.midiUploads))
	}

	// Still processing -> requeues cleanly with Attempt=2.
	if err := f.uc.ProcessMIDIUpload(ctx, f.queue.midiUploads[0]); err != nil {
		t.Fatalf("ProcessMIDIUpload(processing): %v", err)
	}
	if len(f.queue.midiUploads) != 2 || f.queue.midiUploads[1].Attempt != 2 {
		t.Fatalf("requeued midiUploads = %+v; want Attempt=2", f.queue.midiUploads)
	}

	// Finish fetch -> ProcessMIDIUpload uploads to Suno and completes.
	f.fileFetcher.data = []byte("MThd-url-score")
	if err := f.files.ProcessFetch(ctx, f.fileQueue.fetches[0]); err != nil {
		t.Fatalf("ProcessFetch(midi): %v", err)
	}
	var gotKey string
	f.driver.fn = func(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		gotKey = in.UploadObjectKey
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"midi_upload_id":"mid-url-1"}`)}, nil
	}
	if err := f.uc.ProcessMIDIUpload(ctx, f.queue.midiUploads[1]); err != nil {
		t.Fatalf("ProcessMIDIUpload(ready): %v", err)
	}
	expectedKey := SunoFileObjectKey(f.fileQueue.fetches[0].FileID)
	if gotKey != expectedKey {
		t.Fatalf("driver UploadObjectKey = %q; want %q", gotKey, expectedKey)
	}
	task, _ := f.tasks.Get(ctx, taskID)
	if task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.MIDIUpload == nil || task.Result.MIDIUpload.MIDIUploadID != "mid-url-1" {
		t.Fatalf("midi task = %+v; want complete with mid-url-1", task)
	}

	// Permanent fetch error fails MIDI task fast at ClipErrStageFile.
	f.fileFetcher.err = &SunoRemoteFetchError{Code: RemoteFetchTooLarge, Message: "too big"}
	taskID2 := taskIDOf(t, f.uc.Handle(ctx, midiUploadRequest(f.rawKey, `{"file_url":"https://cdn.example.com/huge.mid"}`)))
	if err := f.files.ProcessFetch(ctx, f.fileQueue.fetches[1]); err != nil {
		t.Fatalf("ProcessFetch(midi fail): %v", err)
	}
	if err := f.uc.ProcessMIDIUpload(ctx, f.queue.midiUploads[len(f.queue.midiUploads)-1]); err != nil {
		t.Fatalf("ProcessMIDIUpload(failed fetch): %v", err)
	}
	task2, _ := f.tasks.Get(ctx, taskID2)
	if task2.Status != ClipUpstreamError || task2.ErrorStage != ClipErrStageFile || !strings.Contains(task2.ErrorMessage, RemoteFetchTooLarge) {
		t.Fatalf("midi task2 = %+v; want error/file mentioning %s", task2, RemoteFetchTooLarge)
	}
}

// A transient Redis enqueue error while waiting for a processing file_url must
// return an error for Asynq to retry rather than permanently failing the task
// as a client download timeout.
func TestUploadRequeueRedisErrorReturnsRetryError(t *testing.T) {
	ctx := context.Background()

	// 1. Audio upload
	f := newUploadFixture(t)
	taskID := taskIDOf(t, f.uc.Handle(ctx, uploadRequest(f.rawKey, `{"file_url":"https://cdn.example.com/slow.mp3"}`)))
	f.queue.submitErr = errors.New("redis connection refused")
	if err := f.uc.SubmitClip(ctx, f.queue.submits[0]); err == nil {
		t.Fatal("SubmitClip should return Redis enqueue error for Asynq retry")
	}
	if task, _ := f.tasks.Get(ctx, taskID); task.IsTerminal() {
		t.Fatalf("audio task became terminal (%+v) on Redis enqueue error; want retryable", task)
	}

	// 2. MIDI upload
	f2 := newUploadFixture(t)
	midiTaskID := taskIDOf(t, f2.uc.Handle(ctx, midiUploadRequest(f2.rawKey, `{"file_url":"https://cdn.example.com/slow.mid"}`)))
	f2.queue.midiUploadErr = errors.New("redis connection refused")
	if err := f2.uc.ProcessMIDIUpload(ctx, f2.queue.midiUploads[0]); err == nil {
		t.Fatal("ProcessMIDIUpload should return Redis enqueue error for Asynq retry")
	}
	if task, _ := f2.tasks.Get(ctx, midiTaskID); task.IsTerminal() {
		t.Fatalf("midi task became terminal (%+v) on Redis enqueue error; want retryable", task)
	}
}

func TestMIDIUploadPastDeadlineDoesNotSubmitToSuno(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	file := f.readyFile(t, []byte("MThd-score"))

	called := false
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"midi_upload_id":"mid-late"}`)}, nil
	}

	taskID := taskIDOf(t, f.uc.Handle(ctx, midiUploadRequest(f.rawKey, `{"file_id":"`+file.ID.String()+`"}`)))
	p := f.queue.midiUploads[0]

	// Advance clock past DeadlineAt before worker runs.
	f.uc.now = func() time.Time { return p.DeadlineAt.Add(time.Second) }
	if err := f.uc.ProcessMIDIUpload(ctx, p); err != nil {
		t.Fatalf("ProcessMIDIUpload(expired): %v", err)
	}
	if called {
		t.Fatal("expired MIDI upload must NOT call Suno upstream")
	}
	task, _ := f.tasks.Get(ctx, taskID)
	if task.Status != ClipUpstreamError || task.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("expired MIDI task = %+v; want error/submit_timeout", task)
	}

	// Clock advancing past DeadlineAt during candidate selection must also stop before calling Suno.
	f2 := newUploadFixture(t)
	file2 := f2.readyFile(t, []byte("MThd-score-2"))
	called2 := false
	f2.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		called2 = true
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"midi_upload_id":"mid-late-2"}`)}, nil
	}
	taskID2 := taskIDOf(t, f2.uc.Handle(ctx, midiUploadRequest(f2.rawKey, `{"file_id":"`+file2.ID.String()+`"}`)))
	p2 := f2.queue.midiUploads[0]
	nowCalls := 0
	f2.uc.now = func() time.Time {
		nowCalls++
		// First 3 checks (entry, post-wait, pre-resolve) stay before deadline;
		// 4th check (after candidate lookup) crosses DeadlineAt.
		if nowCalls <= 3 {
			return p2.DeadlineAt.Add(-time.Second)
		}
		return p2.DeadlineAt.Add(time.Second)
	}
	if err := f2.uc.ProcessMIDIUpload(ctx, p2); err != nil {
		t.Fatalf("ProcessMIDIUpload(expired during candidate lookup): %v", err)
	}
	if called2 {
		t.Fatal("MIDI upload expiring during candidate selection must NOT call Suno upstream")
	}
	task2, _ := f2.tasks.Get(ctx, taskID2)
	if task2.Status != ClipUpstreamError || task2.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("expired MIDI task2 = %+v; want error/submit_timeout", task2)
	}
}

func TestUploadPrechecksFileIDBeforeAccountScheduling(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()

	ready := f.readyFile(t, []byte("ID3-ready"))
	waiting, err := f.files.Create(ctx, f.rawKey, SunoFileCreateInput{URL: "https://cdn.example.com/pending.mp3"})
	if err != nil {
		t.Fatal(err)
	}
	initialFetches := len(f.fileQueue.fetches)

	// Cool down the only account so resolveRouteCandidates returns 503 pool_unavailable.
	if err := f.accRepo.SetCooldown(ctx, f.account.ID, f.uc.now().Add(time.Hour), cooldownRateLimited); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		req  SunoGatewayRequest
		code int
		want string
	}{
		{
			name: "audio upload unknown file_id returns 404",
			req:  uploadRequest(f.rawKey, `{"file_id":"`+uuid.NewString()+`"}`),
			code: http.StatusNotFound,
			want: "file_not_found",
		},
		{
			name: "audio upload processing file_id returns 409",
			req:  uploadRequest(f.rawKey, `{"file_id":"`+waiting.ID.String()+`"}`),
			code: http.StatusConflict,
			want: "file_not_ready",
		},
		{
			name: "midi upload unknown file_id returns 404",
			req:  midiUploadRequest(f.rawKey, `{"file_id":"`+uuid.NewString()+`"}`),
			code: http.StatusNotFound,
			want: "file_not_found",
		},
		{
			name: "midi upload processing file_id returns 409",
			req:  midiUploadRequest(f.rawKey, `{"file_id":"`+waiting.ID.String()+`"}`),
			code: http.StatusConflict,
			want: "file_not_ready",
		},
		{
			name: "audio upload invalid file_url returns 400",
			req:  uploadRequest(f.rawKey, `{"file_url":"ftp://example.com/song.mp3"}`),
			code: http.StatusBadRequest,
			want: "invalid_request",
		},
		{
			name: "audio upload ready file_id returns 503 when pool cooled down",
			req:  uploadRequest(f.rawKey, `{"file_id":"`+ready.ID.String()+`"}`),
			code: http.StatusServiceUnavailable,
			want: SunoCodePoolUnavailable,
		},
		{
			name: "audio upload valid file_url returns 503 without creating file when pool cooled down",
			req:  uploadRequest(f.rawKey, `{"file_url":"https://cdn.example.com/new.mp3"}`),
			code: http.StatusServiceUnavailable,
			want: SunoCodePoolUnavailable,
		},
	}

	for _, tc := range cases {
		resp := f.uc.Handle(ctx, tc.req)
		if resp.StatusCode != tc.code || !bytes.Contains(resp.Body, []byte(`"`+tc.want+`"`)) {
			t.Errorf("%s: got %d %s; want %d %s", tc.name, resp.StatusCode, resp.Body, tc.code, tc.want)
		}
	}
	if len(f.fileQueue.fetches) != initialFetches {
		t.Fatalf("file fetches = %d; want %d (valid file_url must not enqueue fetch when no account is eligible)", len(f.fileQueue.fetches), initialFetches)
	}
	if len(f.queue.submits) != 0 || len(f.queue.midiUploads) != 0 {
		t.Fatalf("queued submits=%d midiUploads=%d; want 0", len(f.queue.submits), len(f.queue.midiUploads))
	}
}

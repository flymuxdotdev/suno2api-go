package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

type uploadFixture struct {
	*gatewayFixture
	rawKey   string
	account  *SunoAccount
	clips    *memSunoClipRepo
	tasks    *memSunoTaskRepo
	queue    *memSunoClipQueue
	store    *memObjectStore
	files    *SunoFileUsecase
	fileRepo *memSunoFileRepo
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
	}
	g.uc.pipeline = NewSunoClipPipelineUsecase(f.clips, f.tasks, f.queue, f.store, g.accRepo, g.tokens, nil, []SunoDriver{g.driver})
	f.files = NewSunoFileUsecase(f.fileRepo, f.store, &memSunoFileQueue{}, &fakeRemoteFetcher{}, g.uc.keys, nil)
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

// A file deleted between the request and the worker ends the task as the
// client's doing, before any account is tried.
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
	if err := f.files.Delete(ctx, f.rawKey, file.ID.String()); err != nil {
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

func TestVoiceRecordingFileIsReadFromStorage(t *testing.T) {
	f := newUploadFixture(t)
	ctx := context.Background()
	small := f.readyFile(t, []byte("RIFF....WAVE"))
	data, errResp := f.uc.readRecordingFile(ctx, "r1", small.ID.String())
	if errResp != nil || string(data) != "RIFF....WAVE" {
		t.Fatalf("read = %q, %+v", data, errResp)
	}
	big := f.readyFile(t, make([]byte, VoiceMaxUploadBytes+1))
	if _, errResp := f.uc.readRecordingFile(ctx, "r2", big.ID.String()); errResp == nil || errResp.StatusCode < 400 {
		t.Fatalf("a file over the voice limit was read: %+v", errResp)
	}
	if _, errResp := f.uc.readRecordingFile(ctx, "r3", uuid.NewString()); errResp == nil || errResp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown file = %+v; want 404", errResp)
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

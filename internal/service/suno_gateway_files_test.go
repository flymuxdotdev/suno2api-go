package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v3/transport"

	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

type stubFiles struct {
	in      biz.SunoFileCreateInput
	data    string // the upload's bytes, read as biz would
	created int
}

func (s *stubFiles) Create(_ context.Context, _ string, in biz.SunoFileCreateInput) (*biz.SunoFile, error) {
	s.in = in
	s.created++
	if in.Body != nil {
		b, err := io.ReadAll(in.Body)
		if err != nil {
			return nil, err
		}
		s.data = string(b)
	}
	return &biz.SunoFile{ID: uuid.New(), Status: biz.SunoFileReady, CreatedAt: time.Now()}, nil
}

func (s *stubFiles) Get(context.Context, string, string) (*biz.SunoFile, error) {
	return &biz.SunoFile{ID: uuid.New(), Status: biz.SunoFileError, ErrorCode: "source_not_found", ErrorMessage: "the link was not found or has expired", CreatedAt: time.Now()}, nil
}

func (s *stubFiles) Delete(context.Context, string, string) error { return nil }

// formPart is one part of a multipart body: a file when filename is set.
type formPart struct{ name, filename, content string }

// multipartCtx is the context of a multipart POST /v0/files as the HTTP
// server hands it to the service: the decoder checked it and left the body
// unread.
func multipartCtx(t *testing.T, parts ...formPart) context.Context {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		var (
			w   io.Writer
			err error
		)
		if p.filename != "" {
			w, err = mw.CreateFormFile(p.name, p.filename)
		} else {
			w, err = mw.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(p.content))
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v0/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return transport.NewServerContext(context.Background(), &stubHTTPTransporter{req: req, reply: http.Header{}})
}

func TestSunoGatewayServiceCreateFile(t *testing.T) {
	ctx := context.Background()
	tooMany := make([]formPart, 0, uploadMaxFields+2)
	for range uploadMaxFields + 1 {
		tooMany = append(tooMany, formPart{name: "note", content: "x"})
	}
	tooMany = append(tooMany, formPart{name: "file", filename: "a.mp3", content: "x"})
	for name, tc := range map[string]struct {
		ctx context.Context
		req *sunov0.V0CreateFileRequest
	}{
		"neither a file nor a link":       {ctx, &sunov0.V0CreateFileRequest{}},
		"a multipart body without a file": {multipartCtx(t, formPart{name: "other", content: "x"}), &sunov0.V0CreateFileRequest{}},
		"too many parts before the file":  {multipartCtx(t, tooMany...), &sunov0.V0CreateFileRequest{}},
		"a large part before the file":    {multipartCtx(t, formPart{name: "note", content: strings.Repeat("x", uploadFieldMaxBytes+1)}, formPart{name: "file", filename: "a.mp3", content: "x"}), &sunov0.V0CreateFileRequest{}},
		"a link that is not http(s)":      {ctx, &sunov0.V0CreateFileRequest{FileUrl: "ftp://a.example/x"}},
		"a link with credentials":         {ctx, &sunov0.V0CreateFileRequest{FileUrl: "https://u:p@a.example/x"}},
	} {
		files := &stubFiles{}
		if _, err := (&SunoGatewayService{files: files}).V0CreateFile(tc.ctx, tc.req); err == nil || files.created != 0 {
			t.Errorf("%s: err = %v, created %d; want refused at the boundary", name, err, files.created)
		}
	}

	files := &stubFiles{}
	svc := &SunoGatewayService{files: files}
	// The first part named "file" is the upload, whatever comes before or
	// after it.
	upload := multipartCtx(t,
		formPart{name: "purpose", content: "audio"},
		formPart{name: "file", filename: "../My Song.wav", content: "RIFF-bytes"},
		formPart{name: "file", filename: "second.wav", content: "ignored"},
	)
	out, err := svc.V0CreateFile(upload, &sunov0.V0CreateFileRequest{})
	if err != nil || files.data != "RIFF-bytes" || files.in.Filename != "My Song.wav" || files.in.URL != "" || out.GetStatus() != biz.SunoFileReady {
		t.Fatalf("upload: %+v, %v, in %+v, data %q", out, err, files.in, files.data)
	}
	out, err = svc.V0CreateFile(ctx, &sunov0.V0CreateFileRequest{FileUrl: "  https://cdn.example.com/a.mp3?sig=1  "})
	if err != nil || files.in.URL != "https://cdn.example.com/a.mp3?sig=1" || files.in.Body != nil || out.GetStatus() != biz.SunoFileReady {
		t.Fatalf("link: %+v, %v, in %+v", out, err, files.in)
	}
	failed, err := svc.V0GetFile(ctx, &sunov0.V0FileIDRequest{Id: "x"})
	if err != nil || failed.GetError().GetValue() != "source_not_found: the link was not found or has expired" {
		t.Fatalf("failed file: %+v, %v", failed, err)
	}
}

func TestSunoGatewayServiceUploadsTakeAFileID(t *testing.T) {
	ctx := context.Background()
	gw := &stubGateway{body: []byte(`{"task_id":"t-1","status":"submitted","created_at":"2026-12-03T00:00:00Z"}`)}
	svc := &SunoGatewayService{uc: gw}
	if _, err := svc.V0UploadAudio(ctx, &sunov0.V0UploadAudioRequest{}); err == nil || gw.last.Route != nil {
		t.Fatal("an upload without file_id reached the usecase")
	}
	out, err := svc.V0UploadAudio(ctx, &sunov0.V0UploadAudioRequest{FileId: " f-1 ", Title: " Song "})
	if err != nil || out.GetTaskId() != "t-1" {
		t.Fatalf("upload: %+v, %v", out, err)
	}
	r := gw.last.Route
	if gw.last.Path != "/v0/audio/uploads" || r.Operation != biz.SunoOperationUpload || !r.TracksAsyncClip || !r.FreeCredits {
		t.Fatalf("route = %+v path %s", r, gw.last.Path)
	}
	var body struct {
		FileID string `json:"file_id"`
		Title  string `json:"title"`
	}
	if json.Unmarshal(gw.last.Body, &body) != nil || body.FileID != "f-1" || body.Title != "Song" {
		t.Fatalf("body = %s", gw.last.Body)
	}

	if _, err := svc.V0CreateMIDIUpload(ctx, &sunov0.V0MIDIUploadRequest{FileId: "f-2"}); err != nil {
		t.Fatal(err)
	}
	r = gw.last.Route
	if gw.last.Path != "/v0/midi/uploads" || r.Operation != biz.SunoOperationMIDIUpload || r.RequiredModel != biz.StudioModelV6Wild || !r.FixedModel {
		t.Fatalf("midi route = %+v path %s", r, gw.last.Path)
	}

	if _, err := svc.V0CreateVoice(ctx, &sunov0.V0CreateVoiceRequest{
		FileId: "f-3", VerificationFileId: "f-4", PhraseId: "p-1", Name: "My voice",
	}); err != nil {
		t.Fatal(err)
	}
	if gw.last.Route.VoiceCreate.FileID != "f-3" || gw.last.Route.VoiceCreate.VerificationFileID != "f-4" || len(gw.last.Body) != 0 {
		t.Fatalf("voice create = %+v body %d", gw.last.Route.VoiceCreate, len(gw.last.Body))
	}

	// Audio & MIDI uploads also accept file_url (and reject both or invalid URLs).
	if _, err := svc.V0UploadAudio(ctx, &sunov0.V0UploadAudioRequest{FileUrl: " https://cdn.example.com/a.mp3 ", Title: "From URL"}); err != nil {
		t.Fatalf("V0UploadAudio(file_url): %v", err)
	}
	var urlBody struct {
		FileID  string `json:"file_id"`
		FileURL string `json:"file_url"`
		Title   string `json:"title"`
	}
	if json.Unmarshal(gw.last.Body, &urlBody) != nil || urlBody.FileID != "" || urlBody.FileURL != "https://cdn.example.com/a.mp3" || urlBody.Title != "From URL" {
		t.Fatalf("audio file_url body = %s", gw.last.Body)
	}
	if _, err := svc.V0UploadAudio(ctx, &sunov0.V0UploadAudioRequest{FileId: "f-1", FileUrl: "https://cdn.example.com/a.mp3"}); err == nil {
		t.Fatal("V0UploadAudio with both file_id and file_url should fail")
	}
	if _, err := svc.V0UploadAudio(ctx, &sunov0.V0UploadAudioRequest{FileUrl: "ftp://cdn.example.com/a.mp3"}); err == nil {
		t.Fatal("V0UploadAudio with ftp file_url should fail")
	}

	if _, err := svc.V0CreateMIDIUpload(ctx, &sunov0.V0MIDIUploadRequest{FileUrl: "https://cdn.example.com/score.mid"}); err != nil {
		t.Fatalf("V0CreateMIDIUpload(file_url): %v", err)
	}
	if _, err := svc.V0CreateMIDIUpload(ctx, &sunov0.V0MIDIUploadRequest{FileId: "f-2", FileUrl: "https://cdn.example.com/score.mid"}); err == nil {
		t.Fatal("V0CreateMIDIUpload with both file_id and file_url should fail")
	}
	if _, err := svc.V0CreateMIDIUpload(ctx, &sunov0.V0MIDIUploadRequest{FileUrl: "https://user:pass@cdn.example.com/score.mid"}); err == nil {
		t.Fatal("V0CreateMIDIUpload with credentials in file_url should fail")
	}
}

// An upload outlives the server's handler timeout but not a client that
// went away.
func TestUploadContext(t *testing.T) {
	timedOut, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	uctx, stop := uploadContext(timedOut)
	defer stop()
	<-timedOut.Done()
	time.Sleep(10 * time.Millisecond)
	if uctx.Err() != nil {
		t.Fatalf("after the handler timeout: %v; want the upload still running", uctx.Err())
	}
	if deadline, ok := uctx.Deadline(); !ok || time.Until(deadline) < biz.SunoFileUploadTimeout-time.Minute {
		t.Fatalf("upload deadline = %v, %v; want about biz.SunoFileUploadTimeout", deadline, ok)
	}

	gone, leave := context.WithCancel(context.Background())
	uctx, stop = uploadContext(gone)
	defer stop()
	leave()
	select {
	case <-uctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the upload went on after the client left")
	}
}

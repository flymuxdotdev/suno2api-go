package service

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v3/transport"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

type stubFiles struct {
	in      biz.SunoFileCreateInput
	created int
}

func (s *stubFiles) Create(_ context.Context, _ string, in biz.SunoFileCreateInput) (*biz.SunoFile, error) {
	s.in = in
	s.created++
	f := &biz.SunoFile{ID: uuid.New(), Status: biz.SunoFileReady, CreatedAt: time.Now()}
	if in.Data == nil && in.URL == "" {
		exp := time.Now().Add(time.Hour)
		f.Status, f.UploadURL, f.UploadExpiresAt = biz.SunoFileAwaitingUpload, "https://s3.local/put", &exp
	}
	return f, nil
}

func (s *stubFiles) Get(context.Context, string, string) (*biz.SunoFile, error) {
	return &biz.SunoFile{ID: uuid.New(), Status: biz.SunoFileError, ErrorCode: "source_not_found", ErrorMessage: "the link was not found or has expired", CreatedAt: time.Now()}, nil
}

func (s *stubFiles) Delete(context.Context, string, string) error { return nil }

// multipartCtx is the context of a multipart POST /v0/files whose form the
// request decoder has parsed, as the HTTP server hands it to the service.
func multipartCtx(t *testing.T, filename, content string) context.Context {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(content))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v0/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	return transport.NewServerContext(context.Background(), &stubHTTPTransporter{req: req, reply: http.Header{}})
}

func TestSunoGatewayServiceCreateFile(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		ctx context.Context
		req *sunov0.V0CreateFileRequest
	}{
		"both a file and a link":     {multipartCtx(t, "a.mp3", "x"), &sunov0.V0CreateFileRequest{FileUrl: "https://a.example/x"}},
		"an empty file":              {multipartCtx(t, "a.mp3", ""), &sunov0.V0CreateFileRequest{}},
		"a link that is not http(s)": {ctx, &sunov0.V0CreateFileRequest{FileUrl: "ftp://a.example/x"}},
		"a link with credentials":    {ctx, &sunov0.V0CreateFileRequest{FileUrl: "https://u:p@a.example/x"}},
	} {
		files := &stubFiles{}
		if _, err := (&SunoGatewayService{files: files}).V0CreateFile(tc.ctx, tc.req); err == nil || files.created != 0 {
			t.Errorf("%s: err = %v, created %d; want refused at the boundary", name, err, files.created)
		}
	}

	files := &stubFiles{}
	svc := &SunoGatewayService{files: files}
	out, err := svc.V0CreateFile(multipartCtx(t, "../My Song.wav", "RIFF-bytes"), &sunov0.V0CreateFileRequest{})
	if err != nil || string(files.in.Data) != "RIFF-bytes" || files.in.Filename != "My Song.wav" || files.in.URL != "" || out.GetStatus() != biz.SunoFileReady {
		t.Fatalf("inline: %+v, %v, in %+v", out, err, files.in)
	}
	out, err = svc.V0CreateFile(ctx, &sunov0.V0CreateFileRequest{FileUrl: "  https://cdn.example.com/a.mp3?sig=1  "})
	if err != nil || files.in.URL != "https://cdn.example.com/a.mp3?sig=1" || out.GetStatus() != biz.SunoFileReady {
		t.Fatalf("link: %+v, %v, in %+v", out, err, files.in)
	}
	out, err = svc.V0CreateFile(ctx, &sunov0.V0CreateFileRequest{})
	if err != nil || out.GetStatus() != biz.SunoFileAwaitingUpload || out.GetUploadUrl() == "" || out.GetUploadExpiresAt() == "" {
		t.Fatalf("upload_url: %+v, %v", out, err)
	}
	failed, err := svc.V0GetFile(ctx, &sunov0.V0FileIDRequest{Id: "x"})
	if err != nil || failed.GetError().GetValue() != "source_not_found: the link was not found or has expired" || failed.UploadUrl != nil {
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

	if _, err := svc.V0UploadVoiceRecording(ctx, &sunov0.V0UploadVoiceRecordingRequest{FileId: "f-3"}); err != nil {
		t.Fatal(err)
	}
	if gw.last.Route.VoiceRecording.FileID != "f-3" || len(gw.last.Body) != 0 {
		t.Fatalf("voice recording = %+v body %d", gw.last.Route.VoiceRecording, len(gw.last.Body))
	}
}

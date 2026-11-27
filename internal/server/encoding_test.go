package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/service"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
)

func decodeErrorBody(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not an error body: %v", rec.Body, err)
	}
	return body
}

func TestEncodeErrorShapes(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"reason becomes snake_case code", kerrors.NotFound("TODO_NOT_FOUND", "todo not found"), 404, "todo_not_found", "todo not found"},
		{"kratos validator reason", kerrors.BadRequest("VALIDATOR", "title required"), 400, "validation_error", "title required"},
		{"no reason falls back to status", kerrors.Forbidden("", "nope"), 403, "forbidden", "nope"},
		{"plain error is hidden", errors.New("pq: password authentication failed"), 500, "internal_error", "Internal server error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			encodeError(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil), tc.err)
			body := decodeErrorBody(t, rec)
			if rec.Code != tc.wantStatus || body.Code != tc.wantCode || body.Message != tc.wantMsg {
				t.Fatalf("got %d %+v, want %d %s %q", rec.Code, body, tc.wantStatus, tc.wantCode, tc.wantMsg)
			}
		})
	}
}

func TestCSRFGuard(t *testing.T) {
	handler := csrfGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	cases := []struct {
		method, path, header, auth string
		want                       int
	}{
		{http.MethodPost, "/api/v1/todos/create", "", "", http.StatusForbidden},
		{http.MethodDelete, "/api/v1/todos/1", "", "", http.StatusForbidden},
		{http.MethodPost, "/api/v1/todos/create", "XMLHttpRequest", "", http.StatusNoContent},
		// Non-admin Bearer token must NOT bypass CSRF guard.
		{http.MethodPost, "/api/v1/todos/create", "", "Bearer arbitrary-token", http.StatusForbidden},
		{http.MethodPost, "/api/v1/todos/create", "", "Basic dXNlcjpwYXNz", http.StatusForbidden},
		// Personal admin API key Bearer token (sk-admin-...) bypasses CSRF.
		{http.MethodPost, "/api/v1/todos/create", "", "Bearer " + biz.AdminAPIKeyPrefix + "abc123", http.StatusNoContent},
		{http.MethodGet, "/api/v1/todos/list", "", "", http.StatusNoContent},
		// Only the API is guarded; gRPC and the SPA are not cookie-authenticated forms.
		{http.MethodPost, "/somewhere", "", "", http.StatusNoContent},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.header != "" {
			req.Header.Set("X-Requested-With", tc.header)
		}
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s (X-Requested-With=%q Auth=%q) = %d, want %d", tc.method, tc.path, tc.header, tc.auth, rec.Code, tc.want)
		}
		if tc.want == http.StatusForbidden && decodeErrorBody(t, rec).Code != "csrf_failed" {
			t.Errorf("%s %s: want code csrf_failed", tc.method, tc.path)
		}
	}
}

func TestDecodeRequestBindsBodyField(t *testing.T) {
	// Nested proto pointer fields start nil; decodeRequest allocates and unmarshals into them.
	var in sunov1.ImportSunoAccountRequest
	req := httptest.NewRequest(http.MethodPost, "/api/admin/suno/accounts/import", strings.NewReader(`{"authType":"oauth","unknown":1}`))
	if err := decodeRequest(req, &in.Credentials); err != nil {
		t.Fatal(err)
	}
	if in.GetCredentials().GetAuthType() != "oauth" {
		t.Fatalf("decoded %+v, want authType oauth", in.GetCredentials())
	}
}

func TestEncodeResponseUsesProtoJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	err := encodeResponse(rec, httptest.NewRequest(http.MethodGet, "/", nil), &sunov1.ListSunoGroupsReply{})
	if err != nil {
		t.Fatal(err)
	}
	// camelCase names and zero values present. protojson varies its
	// whitespace on purpose, so compare the decoded JSON.
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got["groups"].([]any)) != 0 {
		t.Fatalf("body = %s", rec.Body)
	}
}

func TestV0EncodingSnakeCaseAndErrorShape(t *testing.T) {
	// /v0/ response uses snake_case proto names and omits unset optional fields.
	createdAt := "2026-11-21T00:00:00Z"
	rec := httptest.NewRecorder()
	err := encodeResponse(rec, httptest.NewRequest(http.MethodPost, "/v0/audio", nil), &sunov0.V0SubmissionResponse{
		TaskId:    "task-1",
		Status:    "submitted",
		CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["created_at"] != "2026-11-21T00:00:00Z" || got["task_id"] != "task-1" {
		t.Fatalf("expected snake_case task_id & created_at, got %s", rec.Body)
	}
	if _, hasCamel := got["createdAt"]; hasCamel {
		t.Fatalf("unexpected camelCase field in /v0/ response: %s", rec.Body)
	}

	// /v0/ error uses {"error","code"} shape and maps VALIDATOR -> invalid_request.
	errRec := httptest.NewRecorder()
	encodeError(errRec, httptest.NewRequest(http.MethodPost, "/v0/sounds", nil), kerrors.BadRequest("VALIDATOR", "description required"))
	if errRec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", errRec.Code)
	}
	var v0Err v0ErrorBody
	if err := json.Unmarshal(errRec.Body.Bytes(), &v0Err); err != nil {
		t.Fatal(err)
	}
	if v0Err.Code != "invalid_request" || v0Err.Error != "description required" {
		t.Fatalf("got %+v want invalid_request", v0Err)
	}
}

func TestV0EncodingPreservesExplicitZeroScalarsAndEmptyArrays(t *testing.T) {
	// V0VoiceItem: required scalar fields serialize, unset optional fields (image_url) are omitted,
	// and unset StringValue wrappers (description, error) serialize as explicit null.
	voiceRec := httptest.NewRecorder()
	if err := encodeResponse(voiceRec, httptest.NewRequest(http.MethodGet, "/v0/voices/v1", nil), &sunov0.V0VoiceItem{
		Id:       "v1",
		Name:     "Voice",
		Source:   "recording",
		Status:   "ready",
		Language: "en",
	}); err != nil {
		t.Fatal(err)
	}
	var voiceGot map[string]any
	if err := json.Unmarshal(voiceRec.Body.Bytes(), &voiceGot); err != nil {
		t.Fatal(err)
	}
	if voiceGot["id"] != "v1" || voiceGot["status"] != "ready" {
		t.Fatalf("unexpected voice body: %s", voiceRec.Body)
	}
	if _, hasImage := voiceGot["image_url"]; hasImage {
		t.Fatalf("expected unset optional image_url to be omitted, got %s", voiceRec.Body)
	}

	// V0AudioDownloadResponse: populated optional fields are emitted while unset optional fields (url) are omitted.
	msg := "confirm download"
	dlRec := httptest.NewRecorder()
	if err := encodeResponse(dlRec, httptest.NewRequest(http.MethodPost, "/v0/audio/c1/download", nil), &sunov0.V0AudioDownloadResponse{
		Status:  "requires_credit",
		Format:  "mp3",
		Message: &msg,
	}); err != nil {
		t.Fatal(err)
	}
	var dlGot map[string]any
	if err := json.Unmarshal(dlRec.Body.Bytes(), &dlGot); err != nil {
		t.Fatal(err)
	}
	if val, ok := dlGot["message"]; !ok || val != msg {
		t.Fatalf("expected message=%q, got %s", msg, dlRec.Body)
	}
	if _, hasURL := dlGot["url"]; hasURL {
		t.Fatalf("expected unset optional url to be omitted, got %s", dlRec.Body)
	}

	// V0StemGroupResponse: empty repeated stems serializes as [].
	stemsRec := httptest.NewRecorder()
	if err := encodeResponse(stemsRec, httptest.NewRequest(http.MethodGet, "/v0/audio/c1/stems/g1", nil), &sunov0.V0StemGroupResponse{
		Id:            "g1",
		SourceAudioId: "c1",
		Mode:          "two",
		Status:        "pending",
	}); err != nil {
		t.Fatal(err)
	}
	var stemsGot map[string]any
	if err := json.Unmarshal(stemsRec.Body.Bytes(), &stemsGot); err != nil {
		t.Fatal(err)
	}
	stems, ok := stemsGot["stems"].([]any)
	if !ok || len(stems) != 0 {
		t.Fatalf("expected stems:[], got %s", stemsRec.Body)
	}

	// W11: unset wrapper fields (StringValue / DoubleValue) emit explicit null,
	// while an unset proto3 optional field (next_cursor above) is omitted.
	clipRec := httptest.NewRecorder()
	if err := encodeResponse(clipRec, httptest.NewRequest(http.MethodGet, "/v0/audio/c1", nil), &sunov0.V0AudioClipResponse{
		Id:        "c1",
		Title:     "Demo",
		Status:    "submitted",
		CreatedAt: "2026-11-25T00:00:00Z",
		Metadata:  &sunov0.V0AudioMetadata{Type: "generate"},
	}); err != nil {
		t.Fatal(err)
	}
	var clipGot map[string]any
	if err := json.Unmarshal(clipRec.Body.Bytes(), &clipGot); err != nil {
		t.Fatal(err)
	}
	for _, nullable := range []string{"audio_url", "cover_image_url", "cover_image_large_url", "error"} {
		val, exists := clipGot[nullable]
		if !exists || val != nil {
			t.Fatalf("expected %s to be explicit null, got exists=%v val=%v body=%s", nullable, exists, val, clipRec.Body)
		}
	}
	// What a clip is on suno.com is not the client's to see: who owns it, how
	// it stands there, its suno.com link and whether it is published are not part of the answer.
	for _, social := range []string{"song_url", "handle", "comment_count", "like_count", "liked", "play_count", "visibility"} {
		if _, has := clipGot[social]; has {
			t.Fatalf("a clip answer should say nothing about %s, got %s", social, clipRec.Body)
		}
	}
	metaGot, _ := clipGot["metadata"].(map[string]any)
	for _, nullable := range []string{"description", "duration", "lyrics", "style"} {
		val, exists := metaGot[nullable]
		if !exists || val != nil {
			t.Fatalf("expected metadata.%s to be explicit null, got exists=%v val=%v body=%s", nullable, exists, val, clipRec.Body)
		}
	}
	if _, hasModel := metaGot["model"]; hasModel {
		t.Fatalf("expected unset optional metadata.model to be omitted, got %s", clipRec.Body)
	}
}

func TestDecodeV0MultipartUpload(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "demo.mp3")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake-mp3-bytes"))
	_ = mw.WriteField("title", "My Demo")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v0/audio/uploads", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	var dst sunov0.V0UploadAudioRequest
	if err := decodeRequest(req, &dst); err != nil {
		t.Fatalf("decodeRequest multipart: %v", err)
	}
	if string(dst.GetFile()) != "fake-mp3-bytes" || dst.GetTitle() != "My Demo" || dst.GetFilename() != "demo.mp3" {
		t.Fatalf("unexpected multipart decoded msg: file=%q title=%q filename=%q", dst.GetFile(), dst.GetTitle(), dst.GetFilename())
	}
}

// voiceRecordingRequest builds POST /v0/voices/recordings as a client does.
func voiceRecordingRequest(t *testing.T, fields map[string]string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "my-voice.M4A")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake-m4a-bytes"))
	for name, value := range fields {
		if err := mw.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v0/voices/recordings", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// The recording's options are form fields next to the file; the ones left
// out stay unset, so that the gateway can tell "0" from "not given".
func TestDecodeV0MultipartVoiceRecording(t *testing.T) {
	req := voiceRecordingRequest(t, map[string]string{
		"recording_type": "verification", "voice_recording_id": "rec-1", "vocal_start_s": " 2.5 ", "vocal_end_s": "12",
	})
	var dst sunov0.V0UploadVoiceRecordingRequest
	if err := decodeRequest(req, &dst); err != nil {
		t.Fatalf("decodeRequest: %v", err)
	}
	if string(dst.GetFile()) != "fake-m4a-bytes" || dst.GetFilename() != "my-voice.M4A" ||
		dst.GetRecordingType() != "verification" || dst.GetVoiceRecordingId() != "rec-1" {
		t.Fatalf("unexpected decoded msg: %+v", &dst)
	}
	if dst.VocalStartS == nil || *dst.VocalStartS != 2.5 || dst.VocalEndS == nil || *dst.VocalEndS != 12 {
		t.Fatalf("vocal range = %v..%v; want 2.5..12", dst.VocalStartS, dst.VocalEndS)
	}

	// Without the range nothing is set, and a zero is kept as one.
	var bare sunov0.V0UploadVoiceRecordingRequest
	if err := decodeRequest(voiceRecordingRequest(t, nil), &bare); err != nil {
		t.Fatalf("decodeRequest: %v", err)
	}
	if bare.VocalStartS != nil || bare.VocalEndS != nil || bare.GetRecordingType() != "" {
		t.Fatalf("a bare upload decoded as %+v", &bare)
	}
	var zero sunov0.V0UploadVoiceRecordingRequest
	if err := decodeRequest(voiceRecordingRequest(t, map[string]string{"vocal_start_s": "0"}), &zero); err != nil {
		t.Fatalf("decodeRequest: %v", err)
	}
	if zero.VocalStartS == nil || *zero.VocalStartS != 0 || zero.VocalEndS != nil {
		t.Fatalf("vocal range = %v..%v; want 0..unset", zero.VocalStartS, zero.VocalEndS)
	}

	// A span that is not a number, a missing file and a missing form are
	// the client's mistakes to be told about.
	var bad sunov0.V0UploadVoiceRecordingRequest
	err := decodeRequest(voiceRecordingRequest(t, map[string]string{"vocal_end_s": "later"}), &bad)
	if ke, ok := err.(*kerrors.Error); !ok || ke.Code != http.StatusBadRequest || ke.Reason != "INVALID_REQUEST" ||
		!strings.Contains(ke.Message, "vocal_end_s") {
		t.Errorf("a span that is not a number: %v; want an INVALID_REQUEST naming the field", err)
	}
	if err := decodeRequest(httptest.NewRequest(http.MethodPost, "/v0/voices/recordboards", strings.NewReader("file=x")), &bad); err == nil {
		t.Error("a request without multipart was accepted")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("recording_type", "source")
	_ = mw.Close()
	noFile := httptest.NewRequest(http.MethodPost, "/v0/voices/recordings", &buf)
	noFile.Header.Set("Content-Type", mw.FormDataContentType())
	if err := decodeRequest(noFile, &bad); err == nil {
		t.Error("an upload without a file was accepted")
	}
}

func TestV0KratosHTTPServerBypassesSessionAndCSRF(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	metrics, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	srv := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, nil),
		Authenticator: service.NewAuthenticator(nil, nil),
	}, metrics)

	// POST /v0/audio without session cookie or X-Requested-With reaches SunoGatewayService -> 401 unauthorized (v0 shape).
	req := httptest.NewRequest(http.MethodPost, "/v0/audio", strings.NewReader(`{"description":"ambient"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401, body=%s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("expected X-Request-Id header")
	}
	if v, ok := rec.Header()["X-Suno-Credits-Used"]; ok {
		t.Fatalf("the gateway reports no credits, got X-Suno-Credits-Used=%q", v)
	}
	if !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) || !strings.Contains(rec.Body.String(), `"error":`) {
		t.Fatalf("unexpected v0 error body: %s", rec.Body)
	}

	// Blocked /v0/ paths and personal-library endpoints return 404 in /v0/ error shape.
	for _, personal := range []struct{ method, path string }{
		{http.MethodGet, "/v0/me"},
		{http.MethodGet, "/v0/library"},
		{http.MethodGet, "/v0/playlists"},
		{http.MethodGet, "/v0/workspaces"},
		{http.MethodPatch, "/v0/audio/abc/settings"},
		{http.MethodPost, "/v0/audio/abc/like"},
	} {
		req := httptest.NewRequest(personal.method, personal.path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
			t.Fatalf("%s %s: status=%d body=%s; want 404", personal.method, personal.path, rec.Code, rec.Body)
		}
	}

	// Wrong HTTP method on a valid /v0/ route (including removed list/patch routes) returns 405 in /v0/ error shape.
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/v0/audio/abc/download"},
		{http.MethodPatch, "/v0/audio/abc"},
		{http.MethodGet, "/v0/voices"},
	} {
		req405 := httptest.NewRequest(tc.method, tc.path, nil)
		rec405 := httptest.NewRecorder()
		srv.ServeHTTP(rec405, req405)
		if rec405.Code != http.StatusMethodNotAllowed || !strings.Contains(rec405.Body.String(), `"code":"method_not_allowed"`) {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, rec405.Code, rec405.Body)
		}
	}
}

type stubV0VoiceRouter struct {
	sunov0.UnimplementedSunoV0GatewayServiceServer
	called string
	gotID  string
}

func (s *stubV0VoiceRouter) V0GetVoicePhrase(_ context.Context, _ *sunov0.V0VoicePhraseRequest) (*sunov0.V0VoicePhraseResponse, error) {
	s.called = "phrase"
	return &sunov0.V0VoicePhraseResponse{PhraseId: "p-1", PhraseText: "hello"}, nil
}

func (s *stubV0VoiceRouter) V0GetVoice(_ context.Context, req *sunov0.V0VoiceIDRequest) (*sunov0.V0VoiceItem, error) {
	s.called = "get_voice"
	s.gotID = req.GetId()
	return &sunov0.V0VoiceItem{Id: req.GetId(), Name: "v", Source: "recording", Status: "ready", Language: "en"}, nil
}

func (s *stubV0VoiceRouter) V0GetVoiceVerification(_ context.Context, req *sunov0.V0VoiceVerificationIDRequest) (*sunov0.V0VoiceVerification, error) {
	s.called = "get_verification"
	s.gotID = req.GetId()
	return &sunov0.V0VoiceVerification{Id: req.GetId(), Status: "approved"}, nil
}

func TestV0VoiceStaticRouteMatchesBeforeIDParam(t *testing.T) {
	stub := &stubV0VoiceRouter{}
	srv := khttp.NewServer(
		khttp.RequestDecoder(decodeRequest),
		khttp.ResponseEncoder(encodeResponse),
		khttp.ErrorEncoder(encodeError),
	)
	sunov0.RegisterSunoV0GatewayServiceHTTPServer(srv, stub)

	// Static route GET /v0/voices/phrase must NOT be shadowed by GET /v0/voices/{id}.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v0/voices/phrase?language=zh", nil))
	if rec.Code != http.StatusOK || stub.called != "phrase" {
		t.Fatalf("GET /v0/voices/phrase: code=%d called=%q body=%s", rec.Code, stub.called, rec.Body)
	}

	// Single-item GET /v0/voices/{id} matches a voice ID.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v0/voices/voice-123", nil))
	if rec.Code != http.StatusOK || stub.called != "get_voice" || stub.gotID != "voice-123" {
		t.Fatalf("GET /v0/voices/voice-123: code=%d called=%q id=%q body=%s", rec.Code, stub.called, stub.gotID, rec.Body)
	}

	// Single-item GET /v0/voices/verifications/{id} matches a verification ID.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v0/voices/verifications/ver-456", nil))
	if rec.Code != http.StatusOK || stub.called != "get_verification" || stub.gotID != "ver-456" {
		t.Fatalf("GET /v0/voices/verifications/ver-456: code=%d called=%q id=%q body=%s", rec.Code, stub.called, stub.gotID, rec.Body)
	}
}

func TestControlPlaneBodySizeLimit413(t *testing.T) {
	oversized := bytes.Repeat([]byte("a"), maxControlPlaneBodyBytes+10)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/suno/groups", bytes.NewReader(oversized))
	var dst sunov1.CreateSunoGroupRequest
	err := decodeRequest(req, &dst)
	se := kerrors.FromError(err)
	if err == nil || se.Code != http.StatusRequestEntityTooLarge || se.Reason != "PAYLOAD_TOO_LARGE" {
		t.Fatalf("oversized /api/ body: err=%v (code=%d reason=%s), want 413 PAYLOAD_TOO_LARGE", err, se.Code, se.Reason)
	}
}

func TestDecodeV0MultipartVoiceRecordingRejectsNaNAndInf(t *testing.T) {
	for _, field := range []string{"vocal_start_s", "vocal_end_s"} {
		for _, val := range []string{"NaN", "nan", "Inf", "+Inf", "-Inf", "Infinity"} {
			var dst sunov0.V0UploadVoiceRecordingRequest
			err := decodeRequest(voiceRecordingRequest(t, map[string]string{field: val}), &dst)
			se := kerrors.FromError(err)
			if err == nil || se.Code != http.StatusBadRequest || se.Reason != "INVALID_REQUEST" {
				t.Errorf("%s=%q: err=%v, want 400 INVALID_REQUEST", field, val, err)
			}
		}
	}
}

type trackingReader struct {
	readCalled bool
	inner      io.Reader
}

func (tr *trackingReader) Read(p []byte) (int, error) {
	tr.readCalled = true
	return tr.inner.Read(p)
}

func TestV0PreDecodeBearerGuardRejectsBeforeReadingBody(t *testing.T) {
	dec := requestDecoder(func(_ context.Context, hdr string) (bool, error) {
		return hdr == "Bearer sk-suno-valid", nil
	})

	// Missing or invalid Bearer must fail with 401 WITHOUT reading a single byte of the body.
	for _, hdr := range []string{"", "Basic abc", "Bearer sk-suno-invalid"} {
		tr := &trackingReader{inner: strings.NewReader(`{"description":"big body"}`)}
		req := httptest.NewRequest(http.MethodPost, "/v0/audio", tr)
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		var dst sunov0.V0CreateAudioRequest
		err := dec(req, &dst)
		se := kerrors.FromError(err)
		if err == nil || se.Code != http.StatusUnauthorized {
			t.Fatalf("Authorization=%q: err=%v, want 401", hdr, err)
		}
		if tr.readCalled {
			t.Fatalf("Authorization=%q: request body was read before auth rejection", hdr)
		}
	}

	// Valid Bearer proceeds to decode body.
	tr := &trackingReader{inner: strings.NewReader(`{"description":"ok"}`)}
	req := httptest.NewRequest(http.MethodPost, "/v0/audio", tr)
	req.Header.Set("Authorization", "Bearer sk-suno-valid")
	var dst sunov0.V0CreateAudioRequest
	if err := dec(req, &dst); err != nil {
		t.Fatalf("valid Bearer decode failed: %v", err)
	}
	if !tr.readCalled || dst.GetDescription() != "ok" {
		t.Fatalf("expected body decoded, readCalled=%v desc=%q", tr.readCalled, dst.GetDescription())
	}
}

func TestSecurityHeadersCacheControlAndHTTPServerLimits(t *testing.T) {
	// encodeResponse sets Cache-Control: no-store on /api/ responses.
	rec := httptest.NewRecorder()
	if err := encodeResponse(rec, httptest.NewRequest(http.MethodGet, "/api/admin/suno/groups", nil), &sunov1.ListSunoGroupsReply{}); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("/api/ Cache-Control = %q, want no-store", got)
	}

	// securityHeaders filter sets security headers and conditional HSTS.
	for _, secure := range []bool{false, true} {
		h := securityHeaders(secure)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/me", nil))
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("X-Frame-Options") != "DENY" ||
			rec.Header().Get("Referrer-Policy") != "no-referrer" ||
			rec.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("missing security headers (secure=%v): %v", secure, rec.Header())
		}
		hasHSTS := rec.Header().Get("Strict-Transport-Security") != ""
		if hasHSTS != secure {
			t.Fatalf("secure=%v: Strict-Transport-Security present=%v, want %v", secure, hasHSTS, secure)
		}
	}

	// NewHTTPServer applies hardened server timeouts and header size limits.
	metrics, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	srv := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		Authenticator: service.NewAuthenticator(nil, service.NewCookies(&conf.Auth{CookieSecure: true}, biz.AuthOptions{})),
	}, metrics)
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 60*time.Second || srv.MaxHeaderBytes != 64<<10 {
		t.Fatalf("unexpected HTTP server limits: ReadHeaderTimeout=%v IdleTimeout=%v MaxHeaderBytes=%d",
			srv.ReadHeaderTimeout, srv.IdleTimeout, srv.MaxHeaderBytes)
	}
}

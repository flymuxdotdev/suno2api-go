package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/service"

	kerrors "github.com/go-kratos/kratos/v3/errors"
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
		method, path, header string
		want                 int
	}{
		{http.MethodPost, "/api/v1/todos/create", "", http.StatusForbidden},
		{http.MethodDelete, "/api/v1/todos/1", "", http.StatusForbidden},
		{http.MethodPost, "/api/v1/todos/create", "XMLHttpRequest", http.StatusNoContent},
		{http.MethodGet, "/api/v1/todos/list", "", http.StatusNoContent},
		// Only the API is guarded; gRPC and the SPA are not cookie-authenticated forms.
		{http.MethodPost, "/somewhere", "", http.StatusNoContent},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.header != "" {
			req.Header.Set("X-Requested-With", tc.header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s (X-Requested-With=%q) = %d, want %d", tc.method, tc.path, tc.header, rec.Code, tc.want)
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
		Id:        "clip-1",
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
	if got["created_at"] != "2026-11-21T00:00:00Z" || got["id"] != "clip-1" {
		t.Fatalf("expected snake_case created_at, got %s", rec.Body)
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
	// V0VoiceItem: is_public=false and is_owned=false must both be serialized.
	for _, tc := range []struct {
		name     string
		isPublic bool
		isOwned  bool
	}{
		{"private voice", false, true},
		{"public voice", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			err := encodeResponse(rec, httptest.NewRequest(http.MethodGet, "/v0/voices", nil), &sunov0.V0VoiceItem{
				Id:       "v1",
				Name:     "Voice",
				IsPublic: tc.isPublic,
				IsOwned:  tc.isOwned,
			})
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["is_public"] != tc.isPublic {
				t.Fatalf("is_public=%v (present=%v) want %v, body=%s", got["is_public"], got["is_public"] != nil, tc.isPublic, rec.Body)
			}
			if got["is_owned"] != tc.isOwned {
				t.Fatalf("is_owned=%v want %v, body=%s", got["is_owned"], tc.isOwned, rec.Body)
			}
		})
	}

	// V0AudioDownloadResponse: populated optional zero (credits_remaining=0) is emitted,
	// while unset optional fields (url, message) are omitted.
	zeroCredits := int32(0)
	dlRec := httptest.NewRecorder()
	if err := encodeResponse(dlRec, httptest.NewRequest(http.MethodPost, "/v0/audio/c1/download", nil), &sunov0.V0AudioDownloadResponse{
		Status:           "requires_credit",
		Format:           "mp3",
		CreditsRemaining: &zeroCredits,
	}); err != nil {
		t.Fatal(err)
	}
	var dlGot map[string]any
	if err := json.Unmarshal(dlRec.Body.Bytes(), &dlGot); err != nil {
		t.Fatal(err)
	}
	if val, ok := dlGot["credits_remaining"]; !ok || val != float64(0) {
		t.Fatalf("expected credits_remaining=0, got %s", dlRec.Body)
	}
	if _, hasURL := dlGot["url"]; hasURL {
		t.Fatalf("expected unset optional url to be omitted, got %s", dlRec.Body)
	}

	// V0VoicesListResponse: empty voices list serializes as [] and unset optional next_cursor is omitted.
	listRec := httptest.NewRecorder()
	if err := encodeResponse(listRec, httptest.NewRequest(http.MethodGet, "/v0/voices", nil), &sunov0.V0VoicesListResponse{}); err != nil {
		t.Fatal(err)
	}
	var listGot map[string]any
	if err := json.Unmarshal(listRec.Body.Bytes(), &listGot); err != nil {
		t.Fatal(err)
	}
	voices, ok := listGot["voices"].([]any)
	if !ok || len(voices) != 0 {
		t.Fatalf("expected voices:[], got %s", listRec.Body)
	}
	if _, hasCursor := listGot["next_cursor"]; hasCursor {
		t.Fatalf("expected unset optional next_cursor to be omitted, got %s", listRec.Body)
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
	for _, nullable := range []string{"song_url", "cover_image_url", "cover_image_large_url", "error"} {
		val, exists := clipGot[nullable]
		if !exists || val != nil {
			t.Fatalf("expected %s to be explicit null, got exists=%v val=%v body=%s", nullable, exists, val, clipRec.Body)
		}
	}
	// What a clip is on suno.com is not the client's to see: who owns it, how
	// it stands there and whether it is published are not part of the answer.
	for _, social := range []string{"handle", "comment_count", "like_count", "liked", "play_count", "visibility"} {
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
	if rec.Header().Get("X-Suno-Credits-Used") != "0" {
		t.Fatalf("expected X-Suno-Credits-Used=0, got %q", rec.Header().Get("X-Suno-Credits-Used"))
	}
	if !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) || !strings.Contains(rec.Body.String(), `"error":`) {
		t.Fatalf("unexpected v0 error body: %s", rec.Body)
	}

	// Blocked /v0/ paths return 404 in /v0/ error shape.
	req404 := httptest.NewRequest(http.MethodGet, "/v0/me", nil)
	rec404 := httptest.NewRecorder()
	srv.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound || !strings.Contains(rec404.Body.String(), `"code":"not_found"`) {
		t.Fatalf("GET /v0/me: status=%d body=%s", rec404.Code, rec404.Body)
	}

	// Wrong HTTP method on a valid /v0/ route returns 405 in /v0/ error shape.
	req405 := httptest.NewRequest(http.MethodGet, "/v0/audio/abc/download", nil)
	rec405 := httptest.NewRecorder()
	srv.ServeHTTP(rec405, req405)
	if rec405.Code != http.StatusMethodNotAllowed || !strings.Contains(rec405.Body.String(), `"code":"method_not_allowed"`) {
		t.Fatalf("GET /v0/audio/abc/download: status=%d body=%s", rec405.Code, rec405.Body)
	}

	// Editing a clip's title or lyrics only changes a suno.com library page, so
	// it is not served. The path still answers GET, so the method is refused.
	reqEdit := httptest.NewRequest(http.MethodPatch, "/v0/audio/abc", strings.NewReader(`{"title":"x"}`))
	reqEdit.Header.Set("Content-Type", "application/json")
	recEdit := httptest.NewRecorder()
	srv.ServeHTTP(recEdit, reqEdit)
	if recEdit.Code != http.StatusMethodNotAllowed || !strings.Contains(recEdit.Body.String(), `"code":"method_not_allowed"`) {
		t.Fatalf("PATCH /v0/audio/abc: status=%d body=%s; want 405", recEdit.Code, recEdit.Body)
	}
	// The rest of what only concerns a suno.com account's library is not a
	// route at all.
	for _, personal := range []struct{ method, path string }{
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
}

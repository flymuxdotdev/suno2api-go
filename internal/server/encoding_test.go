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
		CreatedAt: &createdAt,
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
	// V0VoiceStatusResponse: valid=false and requires_re_enrollment=false must both be serialized.
	for _, tc := range []struct {
		name     string
		valid    bool
		reEnroll bool
	}{
		{"unavailable voice", false, true},
		{"active voice", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			err := encodeResponse(rec, httptest.NewRequest(http.MethodGet, "/v0/voices/v1/status", nil), &sunov0.V0VoiceStatusResponse{
				VoiceId:              "v1",
				Valid:                tc.valid,
				Reason:               "active",
				RequiresReEnrollment: tc.reEnroll,
			})
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["valid"] != tc.valid {
				t.Fatalf("valid=%v (present=%v) want %v, body=%s", got["valid"], got["valid"] != nil, tc.valid, rec.Body)
			}
			if got["requires_re_enrollment"] != tc.reEnroll {
				t.Fatalf("requires_re_enrollment=%v want %v, body=%s", got["requires_re_enrollment"], tc.reEnroll, rec.Body)
			}
		})
	}

	// V0AudioDownloadResponse: populated optional zero (credits_remaining=0) is emitted,
	// while unset optional fields (url, message) are omitted.
	zeroCredits := int32(0)
	format := "mp3"
	dlRec := httptest.NewRecorder()
	if err := encodeResponse(dlRec, httptest.NewRequest(http.MethodPost, "/v0/audio/c1/download", nil), &sunov0.V0AudioDownloadResponse{
		Status:           "requires_credit",
		Format:           &format,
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
}

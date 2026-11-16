package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/aapeli/suno2api-go/api/todo/v1"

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
	// `body: "todo"` routes bind **Todo, which starts out nil.
	var in v1.CreateTodoRequest
	req := httptest.NewRequest(http.MethodPost, "/api/v1/todos/create", strings.NewReader(`{"title":"hi","unknown":1}`))
	if err := decodeRequest(req, &in.Todo); err != nil {
		t.Fatal(err)
	}
	if in.GetTodo().GetTitle() != "hi" {
		t.Fatalf("decoded %+v, want title hi", in.GetTodo())
	}
}

func TestEncodeResponseUsesProtoJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	err := encodeResponse(rec, httptest.NewRequest(http.MethodGet, "/", nil), &v1.TodoSet{})
	if err != nil {
		t.Fatal(err)
	}
	// camelCase names and zero values present. protojson varies its
	// whitespace on purpose, so compare the decoded JSON.
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["nextPageToken"] != "" || len(got["todos"].([]any)) != 0 {
		t.Fatalf("body = %s", rec.Body)
	}
}

package server

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/google/uuid"
)

// The /v0/files routes take no session or CSRF header, refuse a caller
// without an API key before anything runs, and take a file only as multipart.
func TestV0FileRoutes(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	metrics, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	srv := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, biz.NewSunoFileUsecase(nil, nil, nil, nil, keyUC, nil), nil),
		Authenticator: service.NewAuthenticator(nil, nil),
	}, metrics)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/v0/files", `{"file_url":"https://example.com/a.mp3"}`},
		{http.MethodGet, "/v0/files/" + uuid.NewString(), ""},
		{http.MethodDelete, "/v0/files/" + uuid.NewString(), ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
			t.Errorf("%s %s: status=%d body=%s; want 401 unauthorized", tc.method, tc.path, rec.Code, rec.Body)
		}
	}

	// With a key, a multipart file reaches the service through the form the
	// decoder parsed: an empty one is refused there.
	srv = NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, biz.NewSunoFileUsecase(nil, nil, nil, nil, biz.NewSunoAPIKeyUsecase(oneKeyRepo{}), nil), nil),
		Authenticator: service.NewAuthenticator(nil, nil),
	}, metrics)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if _, err := mw.CreateFormFile("file", "empty.wav"); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v0/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+routeTestKey)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "file is empty") {
		t.Errorf("empty multipart file: status=%d body=%s; want 400 file is empty", rec.Code, rec.Body)
	}

	// Base64 in JSON is not a way in.
	req = httptest.NewRequest(http.MethodPost, "/v0/files", strings.NewReader(`{"file":"aGVsbG8=","filename":"a.wav"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+routeTestKey)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `multipart/form-data part \"file\"`) {
		t.Errorf("JSON file: status=%d body=%s; want 400", rec.Code, rec.Body)
	}
}

const routeTestKey = "sk-route-test"

// oneKeyRepo knows one API key, routeTestKey.
type oneKeyRepo struct{ biz.SunoAPIKeyRepo }

func (oneKeyRepo) GetByHash(_ context.Context, hash string) (*biz.SunoAPIKey, error) {
	if hash != secure.HashToken(routeTestKey) {
		return nil, biz.ErrSunoAPIKeyNotFound
	}
	return &biz.SunoAPIKey{ID: uuid.New(), Name: "route test"}, nil
}

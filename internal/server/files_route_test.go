package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/google/uuid"
)

// The /v0/files routes take no session or CSRF header, and without an API
// key they are refused before anything runs.
func TestV0FileRoutesNeedAnAPIKey(t *testing.T) {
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
}

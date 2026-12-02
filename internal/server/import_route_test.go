package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/service"
)

// POST /v0/audio/imports is a /v0/ route of its own: it takes no session or
// CSRF header, and without an API key it is refused before anything runs.
func TestV0ImportRouteNeedsAnAPIKey(t *testing.T) {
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

	req := httptest.NewRequest(http.MethodPost, "/v0/audio/imports", strings.NewReader(`{"url":"https://example.com/a.mp3"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
		t.Fatalf("status=%d body=%s; want 401 unauthorized", rec.Code, rec.Body)
	}

	get := httptest.NewRequest(http.MethodGet, "/v0/audio/imports", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, get)
	if rec.Code == http.StatusOK {
		t.Fatalf("GET /v0/audio/imports answered 200: %s", rec.Body)
	}
}

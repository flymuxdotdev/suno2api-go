package service

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
)

func TestSunoGatewayServiceNoSessionOrCSRFRequired(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil)
	svc := NewSunoGatewayService(gwUC, nil)

	// No session cookie, no X-Requested-With, missing Authorization -> 401 v0 JSON with X-Request-Id.
	req := httptest.NewRequest(http.MethodPost, "/v0/audio", bytes.NewBufferString(`{"prompt":"hello"}`))
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rec.Code)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("expected X-Request-Id header")
	}
	if !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

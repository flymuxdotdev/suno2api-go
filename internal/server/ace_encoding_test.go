package server

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

func TestAceV0PathClassificationAndErrorShape(t *testing.T) {
	if !isV0Path("/ace/v0/audio") || !isDataPlanePath("/ace/v0/audio") {
		t.Fatalf("expected /ace/v0/audio to be classified as V0 data-plane path")
	}
	if isControlPlaneOperation(context.Background(), "/ace.v0.AceV0GatewayService/AceV0CreateAudio") {
		t.Fatalf("expected AceV0GatewayService to bypass control-plane session auth")
	}
	if !isControlPlaneOperation(context.Background(), "/ace.v1.AceAccountService/ListAceAccounts") {
		t.Fatalf("expected AceAccountService to require control-plane session auth")
	}

	req := httptest.NewRequest(stdhttp.MethodPost, "/ace/v0/audio", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	encodeError(rec, req, kerrors.Unauthorized("UNAUTHORIZED", "Missing or invalid API key"))

	if rec.Code != stdhttp.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode v0 error: %v", err)
	}
	if body.Code != "unauthorized" || body.Error == "" {
		t.Fatalf("unexpected v0 error body: %+v", body)
	}
}

package service

import (
	"context"
	"testing"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

func TestSunoGatewayServiceUnauthorizedAndValidation(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc := NewSunoGatewayService(gwUC, nil)

	// Missing Authorization -> 401 unauthorized Kratos error.
	_, err := svc.V0CreateAudio(context.Background(), &sunov0.V0CreateAudioRequest{Description: "hello"})
	if err == nil {
		t.Fatal("expected error for missing API key")
	}
	se := kerrors.FromError(err)
	if se.Code != 401 || se.Reason != "UNAUTHORIZED" {
		t.Fatalf("got code=%d reason=%s want 401 UNAUTHORIZED", se.Code, se.Reason)
	}

	// Non-positive duration fails fast at the service boundary before touching auth/upstream.
	zero := int32(0)
	_, err = svc.V0CreateAudio(context.Background(), &sunov0.V0CreateAudioRequest{Duration: &zero})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for duration=0, got %v", err)
	}

	// Invalid stems mode fails fast.
	_, err = svc.V0CreateStems(context.Background(), &sunov0.V0CreateStemsRequest{Id: "c1", Mode: "four"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for stems mode=four, got %v", err)
	}

	// Missing continue_at fails fast.
	_, err = svc.V0CreateExtension(context.Background(), &sunov0.V0ExtendAudioRequest{Id: "c1"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for missing continue_at, got %v", err)
	}

	// Invalid download format fails fast.
	_, err = svc.V0DownloadAudio(context.Background(), &sunov0.V0DownloadAudioRequest{Id: "c1", Format: "flac"})
	if err == nil || kerrors.FromError(err).Code != 400 || kerrors.FromError(err).Reason != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST for format=flac, got %v", err)
	}
}

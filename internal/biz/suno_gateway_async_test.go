package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAsyncSubmitClipFailoverRecordsAttempts(t *testing.T) {
	f := newGatewayFixture()
	acc1 := f.addAccount(t, "acc-1", 0, "tok1")
	acc2 := f.addAccount(t, "acc-2", 1, "tok2")
	rawKey, _ := f.addKey(t, "client-key", SunoKeyBillingCalls, nil)

	clipRepo := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	f.uc.pipeline = pipeline

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusTooManyRequests,
				ContentType: "application/json",
				Body:        []byte(`{"error":"rate limited"}`),
			}, nil
		}
		if req.Account.ID == acc2.ID {
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
			}, nil
		}
		t.Fatalf("unexpected account %s", req.Account.ID)
		return nil, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"synthwave night"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("unexpected async handle resp=%+v submits=%d", resp, len(queue.submits))
	}

	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}

	// Verify failover attempt history is recorded in suno_usage_logs.
	failoverLogs, total, err := f.logRepo.List(context.Background(), SunoUsageFilter{FailoverOnly: true})
	if err != nil || total != 1 || len(failoverLogs) != 1 {
		t.Fatalf("expected 1 failover log, got total=%d logs=%+v err=%v", total, failoverLogs, err)
	}
	entry := failoverLogs[0]
	if entry.Status != UsageStatusSuccess || len(entry.Attempts) != 2 {
		t.Fatalf("expected success with 2 attempts, got status=%s attempts=%+v", entry.Status, entry.Attempts)
	}
	if entry.Attempts[0].AccountID != acc1.ID.String() || entry.Attempts[0].Outcome != UsageErrRateLimited {
		t.Fatalf("unexpected attempt 1: %+v", entry.Attempts[0])
	}
	if entry.Attempts[1].AccountID != acc2.ID.String() || entry.Attempts[1].Outcome != UsageStatusSuccess {
		t.Fatalf("unexpected attempt 2: %+v", entry.Attempts[1])
	}

	// Verify both local clip IDs bound to upstream IDs and queued for polling.
	if len(queue.polls) != 2 {
		t.Fatalf("expected 2 poll tasks, got %d", len(queue.polls))
	}
	c0, _ := clipRepo.GetByClipID(context.Background(), queue.submits[0].ClipIDs[0])
	c1, _ := clipRepo.GetByClipID(context.Background(), queue.submits[0].ClipIDs[1])
	if c0.UpstreamClipID != "up-1" || c1.UpstreamClipID != "up-2" {
		t.Fatalf("unexpected upstream bindings: c0=%s c1=%s", c0.UpstreamClipID, c1.UpstreamClipID)
	}
}

func TestStreamAccountTestGenerateRecordsAuditLog(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "test-acc", 0, "tok1")

	f.driver.fn = func(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Method == http.MethodPost && req.Path == "/v0/audio" {
			NotifyDriverStage(ctx, "captcha", "Solving turnstile challenge")
			NotifyDriverStage(ctx, "submitting", "Submitting generation request")
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        []byte(`{"id":"test-clip-1","status":"submitted","clip_ids":["test-clip-1","test-clip-2"]}`),
			}, nil
		}
		if req.Method == http.MethodGet && (req.Path == "/v0/audio/test-clip-1" || req.Path == "/v0/audio/test-clip-2") {
			cid := "test-clip-1"
			if req.Path == "/v0/audio/test-clip-2" {
				cid = "test-clip-2"
			}
			body, _ := json.Marshal(map[string]any{
				"id":              cid,
				"status":          "complete",
				"title":           "Test Song " + cid,
				"song_url":        "https://cdn.suno.com/" + cid + ".mp3",
				"cover_image_url": "https://cdn.suno.com/" + cid + ".jpg",
				"metadata":        map[string]any{"duration": 42.5},
			})
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        body,
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusNotFound}, nil
	}

	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Email: "admin@example.com"},
		Access: &Access{IsSuper: true},
	})
	var stages []string
	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err := f.uc.StreamAccountTestGenerate(testCtx, acc.ID, SunoAccountTestGenerateInput{
		Description:  "lo-fi beat",
		Model:        "v6-mini",
		Instrumental: true,
	}, "127.0.0.1", "TestUA", func(ev SunoAccountTestEvent) error {
		stages = append(stages, ev.Stage)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamAccountTestGenerate: %v", err)
	}
	wantStages := []string{"auth", "captcha", "submitting", "polling", "complete"}
	if len(stages) != len(wantStages) {
		t.Fatalf("stages=%v want %v", stages, wantStages)
	}
	for i := range wantStages {
		if stages[i] != wantStages[i] {
			t.Fatalf("stage[%d]=%s want %s (all=%v)", i, stages[i], wantStages[i], stages)
		}
	}

	// Verify audit trail recorded in suno_usage_logs.
	logs, total, err := f.logRepo.List(context.Background(), SunoUsageFilter{})
	if err != nil || total != 1 || len(logs) != 1 {
		t.Fatalf("expected 1 test audit log, got total=%d err=%v", total, err)
	}
	entry := logs[0]
	if entry.Operation != "test_generate" || entry.Status != UsageStatusSuccess || entry.KeyName != "Admin Test (admin@example.com)" {
		t.Fatalf("unexpected audit log: %+v", entry)
	}
	if len(entry.Attempts) != 1 || len(entry.Clips) != 2 || entry.Clips[0].ID != "test-clip-1" || entry.Clips[1].ID != "test-clip-2" {
		t.Fatalf("unexpected audit log attempts/clips: attempts=%+v clips=%+v", entry.Attempts, entry.Clips)
	}
}

package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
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

	// Verify both real Suno clip IDs were recorded under the task and queued for polling.
	if len(queue.polls) != 2 || queue.polls[0].ClipID != "up-1" || queue.polls[1].ClipID != "up-2" {
		t.Fatalf("expected 2 poll tasks for up-1 and up-2, got %+v", queue.polls)
	}
	byTask, err := clipRepo.ListByTaskID(context.Background(), queue.submits[0].TaskID)
	if err != nil || len(byTask) != 2 || byTask[0].ClipID != "up-1" || byTask[1].ClipID != "up-2" {
		t.Fatalf("unexpected task clips: %+v err=%v", byTask, err)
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

type failMarkSubmittedTaskRepo struct {
	SunoTaskRepo
	fail bool
}

func (r *failMarkSubmittedTaskRepo) MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*SunoTask, bool, error) {
	if r.fail {
		return nil, false, errors.New("simulated MarkSubmitted failure")
	}
	return r.SunoTaskRepo.MarkSubmitted(ctx, id, accountID, creditsUsed)
}

func TestSubmitClipIdempotencyRepairsMarkSubmittedWithoutReCallingDriver(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "acc-1", 0, "tok1")
	rawKey, _ := f.addKey(t, "client-key", SunoKeyBillingCredits, nil)

	clipRepo := newMemSunoClipRepo()
	baseTasks := newMemSunoTaskRepo()
	taskRepo := &failMarkSubmittedTaskRepo{SunoTaskRepo: baseTasks, fail: true}
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	driverCalls := 0
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		driverCalls++
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
		}, nil
	}

	ctx := context.Background()
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"synthwave"}`),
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
		t.Fatalf("handle resp=%+v submits=%d", resp, len(queue.submits))
	}
	payload := queue.submits[0]

	// First delivery: MarkSubmitted fails, clips still persist, SubmitClip
	// returns error so Asynq redelivers.
	if err := f.uc.SubmitClip(ctx, payload); err == nil {
		t.Fatal("expected SubmitClip to return MarkSubmitted error for retry")
	}
	if driverCalls != 1 {
		t.Fatalf("driverCalls = %d; want 1", driverCalls)
	}
	taskBefore, err := baseTasks.Get(ctx, payload.TaskID)
	if err != nil || taskBefore.IsSubmitted() {
		t.Fatalf("expected task unsubmitted after MarkSubmitted failure, got %+v err=%v", taskBefore, err)
	}

	// Second delivery: MarkSubmitted now succeeds. Entry guard sees persisted
	// clips and repairs task state WITHOUT calling Suno again.
	taskRepo.fail = false
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip redelivery: %v", err)
	}
	if driverCalls != 1 {
		t.Fatalf("driverCalls after redelivery = %d; want 1 (must not re-submit to Suno)", driverCalls)
	}
	taskAfter, err := baseTasks.Get(ctx, payload.TaskID)
	if err != nil || !taskAfter.IsSubmitted() || *taskAfter.AccountID != acc.ID || taskAfter.Status != ClipUpstreamQueued || taskAfter.CreditsUsed != 10 {
		t.Fatalf("repaired task = %+v, err=%v", taskAfter, err)
	}
}

type failOneClipRepo struct {
	SunoClipRepo
	failID string
}

func (r *failOneClipRepo) UpsertSubmitted(ctx context.Context, clip *SunoClip) error {
	if clip != nil && clip.ClipID == r.failID {
		return errors.New("simulated clip persistence error")
	}
	return r.SunoClipRepo.UpsertSubmitted(ctx, clip)
}

func TestSubmitClipPartialClipPersistenceSettlesOnlyPersistedCredits(t *testing.T) {
	f := newGatewayFixture()
	f.addAccount(t, "acc-1", 0, "tok1")
	quota := int64(100)
	rawKey, key := f.addKey(t, "client-key", SunoKeyBillingCredits, &quota)

	baseClips := newMemSunoClipRepo()
	clipRepo := &failOneClipRepo{SunoClipRepo: baseClips, failID: "up-2"}
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
		}, nil
	}

	ctx := context.Background()
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"ambient"}`),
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
		t.Fatalf("handle resp=%+v submits=%d", resp, len(queue.submits))
	}
	payload := queue.submits[0]
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}

	// Only up-1 (5 credits) was persisted; up-2 (5 credits) failed.
	clips, _ := baseClips.ListByTaskID(ctx, payload.TaskID)
	if len(clips) != 1 || clips[0].ClipID != "up-1" {
		t.Fatalf("persisted clips = %+v; want only up-1", clips)
	}
	task, err := taskRepo.Get(ctx, payload.TaskID)
	if err != nil || task.CreditsUsed != 5 {
		t.Fatalf("task.CreditsUsed = %d, err=%v; want 5", task.CreditsUsed, err)
	}
	updatedKey, err := f.keyRepo.Get(ctx, key.ID)
	if err != nil || updatedKey.Credits != 5 {
		t.Fatalf("key.Credits = %d, err=%v; want 5 (unused 5 refunded)", updatedKey.Credits, err)
	}
	entry, err := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if err != nil || entry.Credits != 5 {
		t.Fatalf("usage log credits = %d, err=%v; want 5", entry.Credits, err)
	}
}

func TestSweepStaleRepairsUnsubmittedTaskWithExistingClipsAndCleansPendingObjects(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	now := baseTime

	clipRepo := newMemSunoClipRepo()
	clipRepo.now = func() time.Time { return now }
	taskRepo := newMemSunoTaskRepo()
	taskRepo.now = func() time.Time { return now }
	store := newMemObjectStore()
	queue := &memSunoClipQueue{}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, newMemSunoAccountRepo(), &fakeTokenProvider{}, nil, nil)
	pipeline.now = func() time.Time { return now }

	accID := uuid.New()
	keyID := uuid.New()

	// 1. Stale unsubmitted task that ALREADY has a persisted clip -> repaired, not given up.
	repairTaskID := uuid.New()
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        repairTaskID,
		RequestID: "req-repair",
		APIKeyID:  keyID,
		Operation: "generate",
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatal(err)
	}
	if err := clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         "clip-existing",
		TaskID:         &repairTaskID,
		AccountID:      accID,
		APIKeyID:       keyID,
		RequestID:      "req-repair",
		Operation:      "generate",
		UpstreamStatus: ClipUpstreamSubmitted,
		MediaStatus:    ClipMediaPending,
		CreditsUsed:    5,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Stale voice_recording task with pending audio blobs -> given up + pending objects deleted.
	voiceTaskID := uuid.New()
	uploadKey := VoicePendingUploadKey(voiceTaskID, "mp3")
	sampleKey := VoicePendingSampleKey(voiceTaskID)
	_, _ = store.Put(ctx, uploadKey, bytes.NewReader([]byte("upload")), 6, "application/octet-stream")
	_, _ = store.Put(ctx, sampleKey, bytes.NewReader([]byte("sample")), 6, "audio/wav")
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        voiceTaskID,
		RequestID: "req-voice-stale",
		APIKeyID:  keyID,
		Operation: VoiceOperationRecording,
		Status:    ClipUpstreamSubmitted,
		Result:    &SunoTaskResult{PendingObjectKeys: []string{uploadKey, sampleKey}},
	}); err != nil {
		t.Fatal(err)
	}

	// Advance past SubmitTimeout + StaleAfter (5m + 5m = 10m).
	now = baseTime.Add(11 * time.Minute)
	res, err := pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if res.GivenUp != 1 {
		t.Fatalf("res.GivenUp = %d; want 1 (voice task only)", res.GivenUp)
	}

	repaired, _ := taskRepo.Get(ctx, repairTaskID)
	if !repaired.IsSubmitted() || *repaired.AccountID != accID || repaired.Status != ClipUpstreamQueued || repaired.CreditsUsed != 5 {
		t.Fatalf("repaired task = %+v; want submitted/queued with accID and 5 credits", repaired)
	}

	abandoned, _ := taskRepo.Get(ctx, voiceTaskID)
	if abandoned.Status != ClipUpstreamUnknown || abandoned.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("abandoned voice task = %+v; want unknown/submit_timeout", abandoned)
	}
	if _, err := store.Stat(ctx, uploadKey); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("pending uploadKey %s was not deleted: %v", uploadKey, err)
	}
	if _, err := store.Stat(ctx, sampleKey); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("pending sampleKey %s was not deleted: %v", sampleKey, err)
	}
}

package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAsyncSubmitClipFailoverRecordsAttempts(t *testing.T) {
	f := newGatewayFixture()
	acc1 := f.addAccount(t, "acc-1", 0, "tok1")
	acc2 := f.addAccount(t, "acc-2", 1, "tok2")
	rawKey, _ := f.addKey(t, "client-key")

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
	if entry.Status != UsageStatusRunning || len(entry.Attempts) != 2 {
		t.Fatalf("expected running with 2 attempts until clips finish, got status=%s attempts=%+v", entry.Status, entry.Attempts)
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
	rawKey, _ := f.addKey(t, "client-key")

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
	rawKey, key := f.addKey(t, "client-key")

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
	if err != nil || updatedKey.Songs != 1 || updatedKey.SuccessfulCalls != 1 {
		t.Fatalf("key = %+v, err=%v; want one call and the one song recorded", updatedKey, err)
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

	// 2. Stale voice_create task and stale streaming midi_upload task -> both given up with operation-specific messages.
	voiceTaskID := uuid.New()
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        voiceTaskID,
		RequestID: "req-voice-stale",
		APIKeyID:  keyID,
		Operation: VoiceOperationCreate,
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatal(err)
	}
	midiUploadTaskID := uuid.New()
	if err := taskRepo.Create(ctx, &SunoTask{
		ID:        midiUploadTaskID,
		RequestID: "req-midi-upload-stale",
		APIKeyID:  keyID,
		Operation: SunoOperationMIDIUpload,
		Status:    ClipUpstreamStreaming,
	}); err != nil {
		t.Fatal(err)
	}

	// Advance past SubmitTimeout + StaleAfter (5m + 5m = 10m).
	now = baseTime.Add(11 * time.Minute)
	res, err := pipeline.SweepStale(ctx)
	if err != nil {
		t.Fatalf("SweepStale: %v", err)
	}
	if res.GivenUp != 2 {
		t.Fatalf("res.GivenUp = %d; want 2 (voice + streaming midi_upload)", res.GivenUp)
	}

	repaired, _ := taskRepo.Get(ctx, repairTaskID)
	if !repaired.IsSubmitted() || *repaired.AccountID != accID || repaired.Status != ClipUpstreamQueued || repaired.CreditsUsed != 5 {
		t.Fatalf("repaired task = %+v; want submitted/queued with accID and 5 credits", repaired)
	}

	abandoned, _ := taskRepo.Get(ctx, voiceTaskID)
	if abandoned.Status != ClipUpstreamUnknown || abandoned.ErrorStage != ClipErrStageSubmitTimeout || !strings.Contains(abandoned.ErrorMessage, "voice creation") {
		t.Fatalf("abandoned voice task = %+v; want unknown/submit_timeout mentioning voice creation", abandoned)
	}
	abandonedMIDI, _ := taskRepo.Get(ctx, midiUploadTaskID)
	if abandonedMIDI.Status != ClipUpstreamUnknown || abandonedMIDI.ErrorStage != ClipErrStageSubmitTimeout || !strings.Contains(abandonedMIDI.ErrorMessage, "MIDI upload") {
		t.Fatalf("abandoned streaming midi_upload task = %+v; want unknown/submit_timeout mentioning MIDI upload", abandonedMIDI)
	}
}

func TestSubmitClipPreservesAcceptedGenerationOnCanceledContext(t *testing.T) {
	f, rawKey, _, clipRepo, taskRepo, queue := asyncFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		// Worker context cancels right as Suno accepts the generation.
		cancel()
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"id":"up-canceled","status":"submitted","clip_ids":["up-canceled"]}`),
		}, nil
	}

	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d %s", resp.StatusCode, resp.Body)
	}
	payload := queue.submits[0]

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip must settle accepted generation even when ctx canceled: %v", err)
	}
	task, err := taskRepo.Get(context.Background(), payload.TaskID)
	if err != nil || !task.IsSubmitted() || task.Status != ClipUpstreamQueued {
		t.Fatalf("task = %+v, err=%v; want submitted/queued", task, err)
	}
	if clip, err := clipRepo.GetByClipID(context.Background(), "up-canceled"); err != nil || clip.TaskID == nil || *clip.TaskID != payload.TaskID {
		t.Fatalf("clip = %+v, err=%v; want persisted clip", clip, err)
	}
}

type raceMarkSubmittedTaskRepo struct {
	SunoTaskRepo
	applied bool
}

func (r *raceMarkSubmittedTaskRepo) MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*SunoTask, bool, error) {
	t, _, err := r.SunoTaskRepo.MarkSubmitted(ctx, id, accountID, creditsUsed)
	return t, r.applied, err
}

func TestSubmitClipDuplicateMarkSubmittedSkipsWrites(t *testing.T) {
	f := newGatewayFixture()
	f.addAccount(t, "acc-1", 0, "tok1")
	rawKey, key := f.addKey(t, "client-key")

	clipRepo := newMemSunoClipRepo()
	baseTasks := newMemSunoTaskRepo()
	taskRepo := &raceMarkSubmittedTaskRepo{SunoTaskRepo: baseTasks, applied: false}
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"id":"dup-1","status":"submitted","clip_ids":["dup-1"]}`),
		}, nil
	}

	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	payload := queue.submits[0]

	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip duplicate: %v", err)
	}
	clips, _ := clipRepo.ListByTaskID(ctx, payload.TaskID)
	if len(clips) != 0 || len(queue.polls) != 0 {
		t.Fatalf("duplicate delivery must not persist clips or enqueue polls: clips=%d polls=%d", len(clips), len(queue.polls))
	}
	k, _ := f.keyRepo.Get(ctx, key.ID)
	if k.TotalCalls != 0 {
		t.Fatalf("duplicate delivery must not count key usage: %+v", k)
	}
}

func TestSubmitClipDelayedFailureCannotOverwriteSubmittedTask(t *testing.T) {
	f, rawKey, acc, _, taskRepo, queue := asyncFixture(t)
	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	payload := queue.submits[0]

	// Another replica already marked the task submitted/queued.
	if _, applied, err := taskRepo.MarkSubmitted(ctx, payload.TaskID, acc.ID, 10); err != nil || !applied {
		t.Fatalf("MarkSubmitted: applied=%v err=%v", applied, err)
	}

	// Delayed second replica tries to fail it: must be rejected by AccountIDIsNil guard.
	f.uc.failSubmittedTask(ctx, payload, nil, acc, UsageErrUpstreamError, "delayed failure", ClipErrStageUpstream, SunoCodePoolUnavailable)
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamQueued {
		t.Fatalf("task status = %s; delayed failure must not overwrite queued task", task.Status)
	}
	k, _ := f.keyRepo.Get(ctx, payload.APIKeyID)
	if k.TotalCalls != 0 {
		t.Fatalf("key calls = %d; rejected failSubmittedTask must not count key usage", k.TotalCalls)
	}
	entry, _ := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if entry.Status != UsageStatusRunning {
		t.Fatalf("usage log status = %s; rejected failSubmittedTask must not overwrite log", entry.Status)
	}
}

func TestSubmitClipOrphanSubmittedZeroClipsFinalizesAfterGrace(t *testing.T) {
	f, rawKey, acc, _, taskRepo, queue := asyncFixture(t)
	base := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	now := base
	f.uc.now = func() time.Time { return now }
	taskRepo.now = func() time.Time { return now }

	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	payload := queue.submits[0]
	// Simulate crash right after MarkSubmitted (0 clips persisted).
	if _, applied, err := taskRepo.MarkSubmitted(ctx, payload.TaskID, acc.ID, 10); err != nil || !applied {
		t.Fatalf("MarkSubmitted: applied=%v err=%v", applied, err)
	}

	// Within grace window (10s): must leave task alone.
	now = base.Add(10 * time.Second)
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip within grace: %v", err)
	}
	if task, _ := taskRepo.Get(ctx, payload.TaskID); task.Status != ClipUpstreamQueued {
		t.Fatalf("task = %s; want queued within grace window", task.Status)
	}

	// Past grace window (45s): finalizes as submit_unknown and closes usage log.
	now = base.Add(45 * time.Second)
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip after grace: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitUnknown {
		t.Fatalf("task = %+v; want unknown/submit_unknown", task)
	}
	entry, _ := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if entry.Status != UsageStatusFailed {
		t.Fatalf("usage log = %+v; want failed after orphan finalization", entry)
	}
}

func TestSubmitClipEmptyUpstreamClipsClosesUsageLog(t *testing.T) {
	f, rawKey, _, _, taskRepo, queue := asyncFixture(t)
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"status":"submitted"}`)}, nil
	}
	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	payload := queue.submits[0]
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip empty clips: %v", err)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitUnknown {
		t.Fatalf("task = %+v; want unknown/submit_unknown", task)
	}
	entry, _ := f.logRepo.GetByRequestID(ctx, payload.RequestID)
	if entry.Status != UsageStatusFailed {
		t.Fatalf("usage log = %+v; want failed on empty upstream clips", entry)
	}
}

func TestSubmitClipAllTransientFailoversRouteThroughWaitForSubmit(t *testing.T) {
	f := newGatewayFixture()
	f.addAccount(t, "acc-1", 0, "tok1")
	f.addAccount(t, "acc-2", 1, "tok2")
	rawKey, _ := f.addKey(t, "client-key")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, Body: []byte(`{"error":"upstream 503"}`)}, nil
	}

	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	payload := queue.submits[0]

	// All failover accounts returned 503 -> must re-enqueue via waitForSubmit (return nil, not raw error).
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip expected waitForSubmit to return nil, got %v", err)
	}
	if len(queue.submits) != 2 || queue.submits[1].Attempt != payload.Attempt+1 {
		t.Fatalf("submits = %+v; want next attempt scheduled via waitForSubmit", queue.submits)
	}
	task, _ := taskRepo.Get(ctx, payload.TaskID)
	if task.Status != ClipUpstreamSubmitted {
		t.Fatalf("task = %+v; want still submitted while waiting", task)
	}
}

type stubMIDIDriver struct {
	*fakeSunoDriver
	fn func(ctx context.Context, clipID string) (*SunoMIDITranscriptionResult, error)
}

func (d *stubMIDIDriver) TranscribeMIDI(ctx context.Context, _ SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
	return d.fn(ctx, clipID)
}

func TestProcessMIDIAndAbandonMIDIGateSideEffectsOnApplied(t *testing.T) {
	f := newGatewayFixture()
	midiDrv := &stubMIDIDriver{
		fakeSunoDriver: f.driver,
		fn: func(_ context.Context, _ string) (*SunoMIDITranscriptionResult, error) {
			return &SunoMIDITranscriptionResult{Status: "ok", ObjectKey: "clips/c1/midi.mid"}, nil
		},
	}
	f.uc.drivers[midiDrv.AuthType()] = midiDrv
	acc := f.addAccount(t, "acc-1", 0, "tok1")
	_, key := f.addKey(t, "k1")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{midiDrv})

	ctx := context.Background()
	taskID := uuid.New()
	reqID := "req-midi-race"
	accID := acc.ID
	_ = taskRepo.Create(ctx, &SunoTask{
		ID: taskID, RequestID: reqID, APIKeyID: key.ID, AccountID: &accID, Operation: "midi", Status: ClipUpstreamSubmitted,
	})
	_ = f.logRepo.Create(ctx, &SunoUsageLog{
		ID: reqID, TaskID: taskID.String(), KeyID: key.ID, Operation: "midi", Status: UsageStatusRunning,
	})

	payload := SunoMIDIPayload{
		RequestID:  reqID,
		TaskID:     taskID,
		ClipID:     "c1",
		AccountID:  acc.ID,
		APIKeyID:   key.ID,
		StartedAt:  time.Now().UTC(),
		Attempt:    1,
		DeadlineAt: time.Now().UTC().Add(5 * time.Minute),
	}
	if err := f.uc.ProcessMIDI(ctx, payload); err != nil {
		t.Fatalf("ProcessMIDI: %v", err)
	}
	// Duplicate AbandonMIDI after completion must be a no-op (applied=false).
	f.uc.AbandonMIDI(ctx, payload, errors.New("late abandon"))

	k, _ := f.keyRepo.Get(ctx, key.ID)
	if k.TotalCalls != 1 || k.SuccessfulCalls != 1 {
		t.Fatalf("key = %+v; want exactly 1 successful call (no double-count)", k)
	}
	entry, _ := f.logRepo.GetByRequestID(ctx, reqID)
	if entry.Status != UsageStatusSuccess {
		t.Fatalf("usage log = %+v; late AbandonMIDI must not overwrite completed MIDI log", entry)
	}
}

func TestAsyncSubmitClipPreservesAttemptsAcrossDeliveries(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }

	acc1 := f.addAccount(t, "acc-1", 0, "tok1")
	acc2 := f.addAccount(t, "acc-2", 1, "tok2")
	rawKey, _ := f.addKey(t, "client-key")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	delivery := 1
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case delivery == 1 && req.Account.ID == acc1.ID:
			return &SunoUpstreamResponse{StatusCode: http.StatusServiceUnavailable, ContentType: "application/json", Body: []byte(`{"error":"upstream 503"}`)}, nil
		case delivery == 1 && req.Account.ID == acc2.ID:
			return &SunoUpstreamResponse{StatusCode: http.StatusTooManyRequests, ContentType: "application/json", Body: []byte(`{"error":"rate limited"}`)}, nil
		case delivery == 2 && req.Account.ID == acc1.ID:
			return &SunoUpstreamResponse{StatusCode: http.StatusBadGateway, ContentType: "application/json", Body: []byte(`{"error":"bad gateway"}`)}, nil
		case delivery == 2 && req.Account.ID == acc2.ID:
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`)}, nil
		default:
			t.Fatalf("unexpected call delivery=%d account=%s", delivery, req.Account.ID)
			return nil, nil
		}
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"cross delivery failover"}`),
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
	payload := queue.submits[0]
	payload.DeadlineAt = now.Add(30 * time.Minute)

	// Delivery 1: both accounts fail transiently -> waitForSubmit enqueues a delayed retry.
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("delivery 1 SubmitClip: %v", err)
	}
	if len(queue.submits) != 2 {
		t.Fatalf("expected waitForSubmit to enqueue retry payload, got %d submits", len(queue.submits))
	}
	entry1, err := f.logRepo.GetByRequestID(context.Background(), payload.RequestID)
	if err != nil || entry1 == nil || len(entry1.Attempts) != 2 {
		t.Fatalf("after delivery 1 expected 2 attempts, got %+v err=%v", entry1, err)
	}
	if entry1.Attempts[0].N != 1 || entry1.Attempts[1].N != 2 {
		t.Fatalf("after delivery 1 expected N=[1,2], got %+v", entry1.Attempts)
	}

	// Advance clock past both cooldowns and run delivery 2 using the requeued payload.
	now = now.Add(15 * time.Minute)
	delivery = 2
	if err := f.uc.SubmitClip(context.Background(), queue.submits[1]); err != nil {
		t.Fatalf("delivery 2 SubmitClip: %v", err)
	}

	entry2, err := f.logRepo.GetByRequestID(context.Background(), payload.RequestID)
	if err != nil || entry2 == nil {
		t.Fatalf("GetByRequestID after delivery 2: %v", err)
	}
	if len(entry2.Attempts) != 4 {
		t.Fatalf("expected 4 cumulative attempts across 2 deliveries, got %d: %+v", len(entry2.Attempts), entry2.Attempts)
	}
	wantAcc := []string{acc1.ID.String(), acc2.ID.String(), acc1.ID.String(), acc2.ID.String()}
	wantOut := []string{UsageErrUpstreamError, UsageErrRateLimited, UsageErrUpstreamError, UsageStatusSuccess}
	for i, a := range entry2.Attempts {
		if a.N != i+1 || a.AccountID != wantAcc[i] || a.Outcome != wantOut[i] {
			t.Fatalf("attempt[%d] = %+v; want N=%d acc=%s outcome=%s", i, a, i+1, wantAcc[i], wantOut[i])
		}
	}
}

func TestProcessMIDICoolsDownAndRequeuesOnWAFChallenge(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }

	midiDrv := &stubMIDIDriver{
		fakeSunoDriver: f.driver,
		fn: func(_ context.Context, _ string) (*SunoMIDITranscriptionResult, error) {
			return nil, &SunoUpstreamError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       SunoCodeWAFChallenge,
				Message:    "Cloudflare WAF challenge",
			}
		},
	}
	f.uc.drivers[midiDrv.AuthType()] = midiDrv
	acc := f.addAccount(t, "acc-midi-waf", 0, "tok1")
	_, key := f.addKey(t, "k-midi")

	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{midiDrv})
	f.uc.pipeline.now = func() time.Time { return now }

	ctx := context.Background()
	taskID := uuid.New()
	reqID := "req-midi-waf"
	accID := acc.ID
	_ = taskRepo.Create(ctx, &SunoTask{
		ID: taskID, RequestID: reqID, APIKeyID: key.ID, AccountID: &accID, Operation: "midi", Status: ClipUpstreamSubmitted,
	})
	_ = f.logRepo.Create(ctx, &SunoUsageLog{
		ID: reqID, TaskID: taskID.String(), KeyID: key.ID, Operation: "midi", Status: UsageStatusRunning,
	})

	err := f.uc.ProcessMIDI(ctx, SunoMIDIPayload{
		RequestID: reqID, TaskID: taskID, ClipID: "c-waf",
		AccountID: acc.ID, APIKeyID: key.ID, StartedAt: now, Attempt: 1, DeadlineAt: now.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ProcessMIDI WAF: %v", err)
	}
	if len(queue.midis) != 1 || queue.midis[0].Attempt != 2 {
		t.Fatalf("expected MIDI task requeued as attempt 2, got %+v", queue.midis)
	}
	storedAcc, _ := f.accRepo.Get(ctx, acc.ID)
	if storedAcc.CooldownUntil == nil || storedAcc.CooldownReason != cooldownUpstream {
		t.Fatalf("account cooldown = (%v, %q); want upstream_error cooldown after WAF", storedAcc.CooldownUntil, storedAcc.CooldownReason)
	}
}

// A network fault the driver marks ErrSunoTransport (an HTTP/2 stream reset
// while reading the body) cools the account down and requeues; an error
// nobody recognises requeues without touching the account. Neither fails the
// task outright.
func TestProcessMIDIRequeuesTransportAndUnknownErrors(t *testing.T) {
	cases := []struct {
		name         string
		err          error
		wantCooldown bool
	}{
		{"http2 reset mid-body", fmt.Errorf("%w: read response body: %w", ErrSunoTransport, errors.New("stream error: stream ID 3; INTERNAL_ERROR")), true},
		{"unrecognised", errors.New("decode studio /api/midi: unexpected end of JSON input"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
			f.uc.now = func() time.Time { return now }
			midiDrv := &stubMIDIDriver{
				fakeSunoDriver: f.driver,
				fn: func(_ context.Context, _ string) (*SunoMIDITranscriptionResult, error) {
					return nil, tc.err
				},
			}
			f.uc.drivers[midiDrv.AuthType()] = midiDrv
			acc := f.addAccount(t, "acc-midi", 0, "tok1")
			_, key := f.addKey(t, "k-midi")
			taskRepo := newMemSunoTaskRepo()
			queue := &memSunoClipQueue{}
			f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{midiDrv})
			f.uc.pipeline.now = func() time.Time { return now }

			ctx := context.Background()
			taskID := uuid.New()
			accID := acc.ID
			_ = taskRepo.Create(ctx, &SunoTask{
				ID: taskID, RequestID: "req-midi", APIKeyID: key.ID, AccountID: &accID, Operation: "midi", Status: ClipUpstreamSubmitted,
			})
			if err := f.uc.ProcessMIDI(ctx, SunoMIDIPayload{
				RequestID: "req-midi", TaskID: taskID, ClipID: "c-midi",
				AccountID: acc.ID, APIKeyID: key.ID, StartedAt: now, Attempt: 1, DeadlineAt: now.Add(10 * time.Minute),
			}); err != nil {
				t.Fatalf("ProcessMIDI: %v", err)
			}
			if len(queue.midis) != 1 || queue.midis[0].Attempt != 2 {
				t.Fatalf("expected MIDI task requeued as attempt 2, got %+v", queue.midis)
			}
			if task, _ := taskRepo.Get(ctx, taskID); task.IsTerminal() {
				t.Fatalf("task = %+v; want it still open", task)
			}
			stored, _ := f.accRepo.Get(ctx, acc.ID)
			if cooled := stored.CooldownUntil != nil; cooled != tc.wantCooldown {
				t.Fatalf("account cooldown = %v (%q); want cooled=%v", stored.CooldownUntil, stored.CooldownReason, tc.wantCooldown)
			}
		})
	}
}

func TestAsyncSubmitPreviewUnresolvedWith503DoesNotRequeue(t *testing.T) {
	f := newGatewayFixture()
	clips := newMemSunoClipRepo()
	tasks := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	rawKey, _ := f.addKey(t, "k-preview-no-requeue")
	acc1 := f.addAccount(t, "acc-preview", 1, "tok-1")
	acc2 := f.addAccount(t, "acc-503", 2, "tok-2")

	// acc1 already generated clips on Suno (preview_unresolved); acc2 returns 503.
	// The mixed round must NOT schedule a delayed requeue that could re-charge acc1.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusBadGateway,
				Body:       []byte(`{"error":"could not tell samples apart","code":"` + SunoCodePreviewUnresolved + `"}`),
			}, nil
		}
		return &SunoUpstreamResponse{
			StatusCode: http.StatusServiceUnavailable,
			Body:       []byte(`{"error":"upstream overloaded","code":"upstream_error"}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"test song","model":"v6-mini"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "v6-mini",
			RequiredModel:   StudioModelV6Mini,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("enqueue = %d submits=%d; want 200 with 1 submit", resp.StatusCode, len(queue.submits))
	}

	payload := queue.submits[0]
	payload.DeadlineAt = time.Now().Add(30 * time.Minute)
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 1 {
		t.Fatalf("expected NO delayed requeue when preview_unresolved occurred in round, got %d submits", len(queue.submits))
	}
	task, err := tasks.Get(context.Background(), payload.TaskID)
	if err != nil || task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v err=%v; want terminal error without requeue", task, err)
	}
	_ = acc2
}

func TestAsyncSubmitPreviewUnresolvedWithActionRequeueDoesNotRequeue(t *testing.T) {
	f := newGatewayFixture()
	clips := newMemSunoClipRepo()
	tasks := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	rawKey, _ := f.addKey(t, "k-preview-no-requeue-storage")
	acc1 := f.addAccount(t, "acc-preview", 1, "tok-1")
	acc2 := f.addAccount(t, "acc-storage-requeue", 2, "tok-2")

	// acc1 already generated clips on Suno (preview_unresolved); acc2 hits
	// storage_unavailable (ActionRequeue). Must still NOT requeue the task.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusBadGateway,
				Body:       []byte(`{"error":"could not tell samples apart","code":"` + SunoCodePreviewUnresolved + `"}`),
			}, nil
		}
		return &SunoUpstreamResponse{
			StatusCode: http.StatusServiceUnavailable,
			Body:       []byte(`{"error":"storage unavailable","code":"storage_unavailable"}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"test song","model":"v6-mini"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "v6-mini",
			RequiredModel:   StudioModelV6Mini,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("enqueue = %d submits=%d; want 200 with 1 submit", resp.StatusCode, len(queue.submits))
	}

	payload := queue.submits[0]
	payload.DeadlineAt = time.Now().Add(30 * time.Minute)
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 1 {
		t.Fatalf("expected NO delayed requeue on preview_unresolved + storage_unavailable, got %d submits", len(queue.submits))
	}
	task, err := tasks.Get(context.Background(), payload.TaskID)
	if err != nil || task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v err=%v; want terminal error without requeue", task, err)
	}
	_ = acc2
}

func TestAsyncSubmitClipStopsImmediatelyWhenFailoverHits422After429(t *testing.T) {
	f := newGatewayFixture()
	clips := newMemSunoClipRepo()
	tasks := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	rawKey, _ := f.addKey(t, "k-429-then-422")
	acc1 := f.addAccount(t, "acc-429", 1, "tok-1")
	acc2 := f.addAccount(t, "acc-422", 2, "tok-2")

	// acc1 returns 429 (RetryableLater=true); failover to acc2 returns 422 moderation rejection (ActionStop).
	// The worker must terminate immediately with content_rejected instead of requeuing until submit_timeout.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusTooManyRequests,
				Body:       []byte(`{"error":"rate limited","code":"rate_limited"}`),
			}, nil
		}
		return &SunoUpstreamResponse{
			StatusCode: http.StatusUnprocessableEntity,
			Body:       []byte(`{"error":"Content moderation rejected prompt","code":"moderation_rejected"}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"blocked prompt","model":"v6-mini"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "v6-mini",
			RequiredModel:   StudioModelV6Mini,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("enqueue = %d submits=%d; want 200 with 1 submit", resp.StatusCode, len(queue.submits))
	}

	payload := queue.submits[0]
	payload.DeadlineAt = time.Now().Add(30 * time.Minute)
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 1 {
		t.Fatalf("expected NO delayed requeue after 429->422 ActionStop, got %d submits", len(queue.submits))
	}
	task, err := tasks.Get(context.Background(), payload.TaskID)
	if err != nil || task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v err=%v; want terminal error", task, err)
	}
	logRow, _ := f.logRepo.GetByRequestID(context.Background(), payload.RequestID)
	if logRow == nil || logRow.ErrorType != UsageErrContentRejected {
		t.Fatalf("usage log = %+v; want error_type=%q", logRow, UsageErrContentRejected)
	}
	_ = acc2
}

func TestAsyncSubmitClipStillWaitsWhenFailoverHitsModelDeniedAfter429(t *testing.T) {
	f := newGatewayFixture()
	clips := newMemSunoClipRepo()
	tasks := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	rawKey, _ := f.addKey(t, "k-429-then-model-denied")
	acc1 := f.addAccount(t, "acc-429", 1, "tok-1")
	acc2 := f.addAccount(t, "acc-model-denied", 2, "tok-2")

	// acc1 returns 429 (RetryableLater=true); acc2 returns 403 model denied (ActionFailover, RetryableLater=false).
	// AnyRetryable must stay true so the task waits for acc1's cooldown to clear.
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusTooManyRequests,
				Body:       []byte(`{"error":"rate limited"}`),
			}, nil
		}
		return &SunoUpstreamResponse{
			StatusCode: http.StatusForbidden,
			Body:       []byte(`{"error":"You don't have access to this model"}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"valid prompt","model":"v6"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			Model:           "v6",
			RequiredModel:   StudioModelV6,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("enqueue = %d submits=%d; want 200 with 1 submit", resp.StatusCode, len(queue.submits))
	}

	payload := queue.submits[0]
	payload.DeadlineAt = time.Now().Add(30 * time.Minute)
	if err := f.uc.SubmitClip(context.Background(), payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.submits) != 2 {
		t.Fatalf("expected delayed requeue after 429->model_denied, got %d submits", len(queue.submits))
	}
	_ = acc2
}

func TestSubmitClipGatewayRequeueStopsAfterCap(t *testing.T) {
	f := newGatewayFixture()
	acc := f.addAccount(t, "acc-1", 0, "tok1")
	rawKey, _ := f.addKey(t, "client-key")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	calls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		return &SunoUpstreamResponse{
			StatusCode: http.StatusServiceUnavailable,
			Body:       []byte(`{"error":"Could not open the file","code":"storage_error"}`),
		}, nil
	}

	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	for i := 0; i < maxSubmitGatewayFailures; i++ {
		if err := f.uc.SubmitClip(ctx, queue.submits[len(queue.submits)-1]); err != nil {
			t.Fatalf("delivery %d SubmitClip: %v", i+1, err)
		}
	}
	if calls != maxSubmitGatewayFailures {
		t.Fatalf("calls = %d, want %d", calls, maxSubmitGatewayFailures)
	}
	if len(queue.submits) != maxSubmitGatewayFailures {
		t.Fatalf("submits = %d, want no further requeue after %d gateway failures", len(queue.submits), maxSubmitGatewayFailures)
	}
	task, _ := taskRepo.Get(ctx, queue.submits[0].TaskID)
	if !task.IsTerminal() || task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v; want terminal error after gateway requeue cap", task)
	}
	if got, _ := f.accRepo.Get(ctx, acc.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("account = %+v; gateway errors must never penalize account", got)
	}
}

func TestSubmitClipSingleAccountCumulativeFailoverStopsAtLimit(t *testing.T) {
	f := newGatewayFixture()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	f.uc.now = func() time.Time { return now }
	tuning := DefaultSunoTuning()
	tuning.FailoverAttempts = 2
	tuning.CooldownUpstream = time.Minute
	f.uc.UseTuning(tuning)

	acc := f.addAccount(t, "solo-acc", 0, "tok1")
	rawKey, _ := f.addKey(t, "client-key")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	calls := 0
	f.driver.fn = func(context.Context, SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		calls++
		return &SunoUpstreamResponse{
			StatusCode: http.StatusServiceUnavailable,
			Body:       []byte(`{"error":"upstream 503"}`),
		}, nil
	}

	ctx := context.Background()
	if resp := enqueueAsync(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueueAsync: %d", resp.StatusCode)
	}
	p0 := queue.submits[0]
	p0.DeadlineAt = now.Add(15 * time.Minute)

	// Delivery 1: solo account fails (AccountFailures = 1 < 2) -> enters cooldown & requeues.
	if err := f.uc.SubmitClip(ctx, p0); err != nil {
		t.Fatalf("delivery 1: %v", err)
	}
	if calls != 1 || len(queue.submits) != 2 || queue.submits[1].AccountFailures != 1 {
		t.Fatalf("after delivery 1: calls=%d submits=%+v", calls, queue.submits)
	}

	// Delivery while solo account is still cooling: zero attempts made, AccountFailures stays 1, still waits.
	now = now.Add(20 * time.Second)
	if err := f.uc.SubmitClip(ctx, queue.submits[1]); err != nil {
		t.Fatalf("cooldown wait delivery: %v", err)
	}
	if calls != 1 || len(queue.submits) != 3 || queue.submits[2].AccountFailures != 1 {
		t.Fatalf("during cooldown wait: calls=%d submits=%+v", calls, queue.submits)
	}

	// Delivery after cooldown expires: solo account fails again (AccountFailures = 2 >= 2) -> stops immediately.
	now = now.Add(2 * time.Minute)
	if err := f.uc.SubmitClip(ctx, queue.submits[2]); err != nil {
		t.Fatalf("delivery 2: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if len(queue.submits) != 3 {
		t.Fatalf("submits = %d; expected task to fail immediately at FailoverAttempts=%d without requeuing", len(queue.submits), tuning.FailoverAttempts)
	}
	task, _ := taskRepo.Get(ctx, p0.TaskID)
	if !task.IsTerminal() || task.Status != ClipUpstreamError {
		t.Fatalf("task = %+v; want terminal error after cumulative FailoverAttempts exhausted", task)
	}
	_ = acc
}

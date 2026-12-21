package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

// The voice tasks are thin: without voice cloning there is nothing for them
// to do, and a payload that cannot be read never will be.
func TestTaskServiceVoiceTasks(t *testing.T) {
	ctx := context.Background()

	bare := NewTaskService(nil, nil, nil, nil, nil, nil, nil, nil)
	if err := bare.rebuildSunoVoice(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{}`))); err != nil {
		t.Errorf("a rebuild without voice cloning: %v", err)
	}
	if err := bare.processSunoVoiceCreate(ctx, asynq.NewTask(biz.TaskSunoVoiceCreate, []byte(`{}`))); err != nil {
		t.Errorf("a voice create without voice cloning: %v", err)
	}
	if err := bare.processSunoMIDI(ctx, asynq.NewTask(biz.TaskSunoMIDI, []byte(`{}`))); err != nil {
		t.Errorf("a midi task without gateway: %v", err)
	}
	if err := bare.pruneVoiceEnrolment(ctx, asynq.NewTask(biz.TaskSunoPruneVoiceRecordings, nil)); err != nil {
		t.Errorf("a prune without voice cloning: %v", err)
	}
	bare.FinalizeExhausted(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{"voice_id":"00000000-0000-0000-0000-000000000001"}`)), errors.New("gave up"))
	bare.FinalizeExhausted(ctx, asynq.NewTask(biz.TaskSunoVoiceCreate, []byte(`{"task_id":"00000000-0000-0000-0000-000000000001"}`)), errors.New("gave up"))
	bare.FinalizeExhausted(ctx, asynq.NewTask(biz.TaskSunoMIDI, []byte(`{"task_id":"00000000-0000-0000-0000-000000000001"}`)), errors.New("gave up"))

	wired := NewTaskService(nil, nil, nil, nil, nil, nil, biz.NewSunoVoiceUsecase(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil), nil)
	err := wired.rebuildSunoVoice(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{"voice_id":"not-a-uuid"}`)))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Errorf("a rebuild whose payload cannot be read: %v; want it not retried", err)
	}
	err = wired.processSunoVoiceCreate(ctx, asynq.NewTask(biz.TaskSunoVoiceCreate, []byte(`{"task_id":"not-a-uuid"}`)))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Errorf("a voice create whose payload cannot be read: %v; want it not retried", err)
	}
}

type fakeServiceClipRepo struct {
	clips       map[string]*biz.SunoClip
	lastCtxErr  error
	updateCalls int
}

func (r *fakeServiceClipRepo) UpsertSubmitted(_ context.Context, c *biz.SunoClip) error {
	r.clips[c.ClipID] = c
	return nil
}
func (r *fakeServiceClipRepo) GetByClipID(_ context.Context, clipID string) (*biz.SunoClip, error) {
	c, ok := r.clips[clipID]
	if !ok {
		return nil, biz.ErrSunoClipNotFound
	}
	cp := *c
	return &cp, nil
}
func (r *fakeServiceClipRepo) ListByTaskID(_ context.Context, _ uuid.UUID) ([]*biz.SunoClip, error) {
	return nil, nil
}
func (r *fakeServiceClipRepo) SetShadowClipID(_ context.Context, clipID, shadowClipID string) error {
	if c, ok := r.clips[clipID]; ok {
		c.ShadowClipID = shadowClipID
	}
	return nil
}
func (r *fakeServiceClipRepo) UpdateUpstream(ctx context.Context, clipID string, upd biz.SunoClipUpstreamUpdate) (*biz.SunoClip, bool, error) {
	r.lastCtxErr = ctx.Err()
	r.updateCalls++
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, biz.ErrSunoClipNotFound
	}
	c.UpstreamStatus = upd.UpstreamStatus
	if upd.ErrorStage != nil {
		c.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		c.ErrorMessage = *upd.ErrorMessage
	}
	cp := *c
	return &cp, true, nil
}
func (r *fakeServiceClipRepo) UpdateMedia(ctx context.Context, clipID string, upd biz.SunoClipMediaUpdate) (*biz.SunoClip, bool, error) {
	r.lastCtxErr = ctx.Err()
	r.updateCalls++
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, biz.ErrSunoClipNotFound
	}
	if upd.MediaStatus != nil {
		c.MediaStatus = *upd.MediaStatus
	}
	if upd.ErrorStage != nil {
		c.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		c.ErrorMessage = *upd.ErrorMessage
	}
	cp := *c
	return &cp, true, nil
}
func (r *fakeServiceClipRepo) ListStale(_ context.Context, _ time.Time, _ int) ([]*biz.SunoClip, error) {
	return nil, nil
}

func TestFinalizeExhaustedDetachedContextAndDeadlineGuards(t *testing.T) {
	repo := &fakeServiceClipRepo{
		clips: map[string]*biz.SunoClip{
			"poll-future":   {ClipID: "poll-future", UpstreamStatus: biz.ClipUpstreamQueued, MediaStatus: biz.ClipMediaPending},
			"poll-past":     {ClipID: "poll-past", UpstreamStatus: biz.ClipUpstreamQueued, MediaStatus: biz.ClipMediaPending},
			"ingest-future": {ClipID: "ingest-future", UpstreamStatus: biz.ClipUpstreamComplete, MediaStatus: biz.ClipMediaProcessing},
			"ingest-past":   {ClipID: "ingest-past", UpstreamStatus: biz.ClipUpstreamComplete, MediaStatus: biz.ClipMediaProcessing},
		},
	}
	pipeline := biz.NewSunoClipPipelineUsecase(repo, nil, nil, nil, nil, nil, nil, nil)
	svc := NewTaskService(nil, nil, nil, nil, pipeline, nil, nil, nil)

	// Cancelled worker context must not prevent post-deadline finalization.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// 1. Poll with future deadline: must NOT terminalize (left for SweepStale).
	pFuture, _ := json.Marshal(biz.SunoPollClipPayload{
		ClipID:     "poll-future",
		DeadlineAt: time.Now().Add(5 * time.Minute),
	})
	svc.FinalizeExhausted(canceledCtx, asynq.NewTask(biz.TaskSunoPollClip, pFuture), errors.New("db hiccup"))
	if repo.clips["poll-future"].UpstreamStatus != biz.ClipUpstreamQueued || repo.updateCalls != 0 {
		t.Fatalf("poll-future was prematurely terminalized: %+v calls=%d", repo.clips["poll-future"], repo.updateCalls)
	}

	// 2. Media ingest with future deadline: must NOT terminalize (left for SweepStale).
	mFuture, _ := json.Marshal(biz.SunoMediaIngestPayload{
		ClipID:     "ingest-future",
		DeadlineAt: time.Now().Add(5 * time.Minute),
	})
	svc.FinalizeExhausted(canceledCtx, asynq.NewTask(biz.TaskSunoMediaIngest, mFuture), errors.New("s3 hiccup"))
	if repo.clips["ingest-future"].MediaStatus != biz.ClipMediaProcessing || repo.updateCalls != 0 {
		t.Fatalf("ingest-future was prematurely terminalized: %+v calls=%d", repo.clips["ingest-future"], repo.updateCalls)
	}

	// 3. Poll past deadline with cancelled ctx: finalizes using detached ctx.
	pPast, _ := json.Marshal(biz.SunoPollClipPayload{
		ClipID:     "poll-past",
		DeadlineAt: time.Now().Add(-time.Minute),
	})
	svc.FinalizeExhausted(canceledCtx, asynq.NewTask(biz.TaskSunoPollClip, pPast), errors.New("upstream 503"))
	if repo.clips["poll-past"].UpstreamStatus != biz.ClipUpstreamUnknown || repo.clips["poll-past"].ErrorStage != biz.ClipErrStagePollTimeout {
		t.Fatalf("poll-past not finalized: %+v", repo.clips["poll-past"])
	}
	if repo.lastCtxErr != nil {
		t.Fatalf("FinalizeExhausted passed cancelled context to MarkPollTimedOut: %v", repo.lastCtxErr)
	}

	// 4. Media ingest past deadline with cancelled ctx: finalizes using detached ctx.
	mPast, _ := json.Marshal(biz.SunoMediaIngestPayload{
		ClipID:     "ingest-past",
		DeadlineAt: time.Now().Add(-time.Minute),
	})
	svc.FinalizeExhausted(canceledCtx, asynq.NewTask(biz.TaskSunoMediaIngest, mPast), errors.New("download failed"))
	if repo.clips["ingest-past"].MediaStatus != biz.ClipMediaFailed || repo.clips["ingest-past"].ErrorStage != biz.ClipErrStageMediaIngest {
		t.Fatalf("ingest-past not finalized: %+v", repo.clips["ingest-past"])
	}
	if repo.lastCtxErr != nil {
		t.Fatalf("FinalizeExhausted passed cancelled context to MarkMediaIngestFailed: %v", repo.lastCtxErr)
	}
}

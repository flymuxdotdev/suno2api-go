package service

import (
	"context"
	"errors"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/hibiken/asynq"
)

// The voice tasks are thin: without voice cloning there is nothing for them
// to do, and a payload that cannot be read never will be.
func TestTaskServiceVoiceTasks(t *testing.T) {
	ctx := context.Background()

	bare := NewTaskService(nil, nil, nil, nil, nil, nil, nil)
	if err := bare.rebuildSunoVoice(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{}`))); err != nil {
		t.Errorf("a rebuild without voice cloning: %v", err)
	}
	if err := bare.pruneVoiceEnrolment(ctx, asynq.NewTask(biz.TaskSunoPruneVoiceRecordings, nil)); err != nil {
		t.Errorf("a prune without voice cloning: %v", err)
	}
	// Exhaustion closes clip records only.
	bare.FinalizeExhausted(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{"voice_id":"00000000-0000-0000-0000-000000000001"}`)), errors.New("gave up"))

	wired := NewTaskService(nil, nil, nil, nil, nil, nil, biz.NewSunoVoiceUsecase(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	err := wired.rebuildSunoVoice(ctx, asynq.NewTask(biz.TaskSunoVoiceBind, []byte(`{"voice_id":"not-a-uuid"}`)))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Errorf("a rebuild whose payload cannot be read: %v; want it not retried", err)
	}
}

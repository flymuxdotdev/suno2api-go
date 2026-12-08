package data

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoclip"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunotask"

	"github.com/google/uuid"
)

// The sweep asks for the clips still being made that nothing has been
// written to for a while, the oldest first, and for nothing else.
func TestSunoClipRepoListStaleIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoClipRepo(d)
	now := time.Now().UTC()

	add := func(t *testing.T, id, upstream, media string, lastWritten time.Duration) {
		t.Helper()
		if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
			ClipID: id, UpstreamStatus: upstream, MediaStatus: media, Operation: "generate",
		}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if err := d.db.SunoClip.Update().Where(sunoclip.ClipIDEQ(id)).SetUpdatedAt(now.Add(-lastWritten)).Exec(ctx); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	add(t, "waiting-long", biz.ClipUpstreamQueued, biz.ClipMediaPending, 20*time.Minute)
	add(t, "waiting", biz.ClipUpstreamStreaming, biz.ClipMediaPending, 8*time.Minute)
	add(t, "ingesting", biz.ClipUpstreamComplete, biz.ClipMediaProcessing, 8*time.Minute)
	add(t, "unrecorded", biz.ClipUpstreamSubmitted, biz.ClipMediaPending, 8*time.Minute)
	// Not stale, or not in the making any more.
	add(t, "fresh", biz.ClipUpstreamQueued, biz.ClipMediaPending, time.Minute)
	add(t, "ready", biz.ClipUpstreamComplete, biz.ClipMediaReady, 24*time.Hour)
	add(t, "media-failed", biz.ClipUpstreamComplete, biz.ClipMediaFailed, 24*time.Hour)
	add(t, "failed", biz.ClipUpstreamError, biz.ClipMediaPending, 24*time.Hour)
	add(t, "unknown", biz.ClipUpstreamUnknown, biz.ClipMediaPending, 24*time.Hour)

	stale, err := repo.ListStale(ctx, now.Add(-5*time.Minute), 100)
	if err != nil {
		t.Fatalf("ListStale: %v", err)
	}
	var ids []string
	for _, c := range stale {
		ids = append(ids, c.ClipID)
	}
	// The three written to at the same moment come in any order among
	// themselves, after the one left waiting the longest.
	if len(ids) != 4 || ids[0] != "waiting-long" {
		t.Fatalf("stale = %v; want the four still being made, the longest left first", ids)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"ingesting", "unrecorded", "waiting", "waiting-long"}) {
		t.Fatalf("stale = %v; a clip that is done, failed or fresh was asked for", ids)
	}

	// A limit leaves the rest for the next sweep.
	limited, err := repo.ListStale(ctx, now.Add(-5*time.Minute), 2)
	if err != nil || len(limited) != 2 || limited[0].ClipID != "waiting-long" {
		t.Fatalf("ListStale limited = %d clips, %v; want the two oldest", len(limited), err)
	}
}

// What the pipeline leans on: a clip that has ended is not written over by
// an answer that comes late, and media once ready stays ready.
func TestSunoClipRepoGuardsIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoClipRepo(d)
	add := func(t *testing.T, id, upstream, media string) *biz.SunoClip {
		t.Helper()
		if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
			ClipID: id, UpstreamStatus: upstream, MediaStatus: media, Operation: "generate", CreditsUsed: 5,
		}); err != nil {
			t.Fatal(err)
		}
		c, err := repo.GetByClipID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	failed := add(t, "failed", biz.ClipUpstreamError, biz.ClipMediaPending)
	unknown := add(t, "unknown", biz.ClipUpstreamUnknown, biz.ClipMediaPending)
	ready := add(t, "ready", biz.ClipUpstreamComplete, biz.ClipMediaReady)

	for _, c := range []*biz.SunoClip{failed, unknown} {
		complete := biz.ClipUpstreamComplete
		if updated, applied, err := repo.UpdateUpstream(ctx, c.ClipID, biz.SunoClipUpstreamUpdate{UpstreamStatus: complete}); err != nil || applied || updated.UpstreamStatus != c.UpstreamStatus {
			t.Fatalf("UpdateUpstream on a clip in %s = %v, %v; a late answer must not write over the end", c.UpstreamStatus, applied, err)
		}
	}
	processing := biz.ClipMediaProcessing
	if updated, applied, err := repo.UpdateMedia(ctx, ready.ClipID, biz.SunoClipMediaUpdate{MediaStatus: &processing}); err != nil || applied || updated.MediaStatus != biz.ClipMediaReady {
		t.Fatalf("UpdateMedia on ready media = %v, %v; it must stay ready", applied, err)
	}
	mediaFailed := add(t, "media-failed-guard", biz.ClipUpstreamComplete, biz.ClipMediaFailed)
	if updated, applied, err := repo.UpdateMedia(ctx, mediaFailed.ClipID, biz.SunoClipMediaUpdate{MediaStatus: &processing}); err != nil || applied || updated.MediaStatus != biz.ClipMediaFailed {
		t.Fatalf("UpdateMedia on failed media without AllowFromFailed = %v, %v; it must stay failed", applied, err)
	}
	if updated, applied, err := repo.UpdateMedia(ctx, mediaFailed.ClipID, biz.SunoClipMediaUpdate{MediaStatus: &processing, AllowFromFailed: true}); err != nil || !applied || updated.MediaStatus != biz.ClipMediaProcessing {
		t.Fatalf("UpdateMedia on failed media with AllowFromFailed = %v, %v; want applied", applied, err)
	}

	// A task accepts upstream submission once and links its real clips by task_id.
	tasks := NewSunoTaskRepo(d)
	taskID, keyID, accID := uuid.New(), uuid.New(), uuid.New()
	if err := tasks.Create(ctx, &biz.SunoTask{
		ID: taskID, RequestID: "req-task-1", APIKeyID: keyID, Operation: "generate", Status: biz.ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if updated, applied, err := tasks.MarkSubmitted(ctx, taskID, accID, 10); err != nil || !applied || updated.Status != biz.ClipUpstreamQueued || updated.AccountID == nil || *updated.AccountID != accID {
		t.Fatalf("MarkSubmitted = %+v, %v, %v", updated, applied, err)
	}
	if _, applied, err := tasks.UpdateStatus(ctx, taskID, biz.SunoTaskUpdate{
		Status: biz.ClipUpstreamError, OnlyUnsubmitted: true,
	}); err != nil || applied {
		t.Fatalf("UpdateStatus(OnlyUnsubmitted) on queued task = applied=%v err=%v; want false", applied, err)
	}
	if _, applied, err := tasks.MarkSubmitted(ctx, taskID, uuid.New(), 20); err != nil || applied {
		t.Fatalf("MarkSubmitted twice = %v, %v; want idempotent no-op", applied, err)
	}
	if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
		ClipID: "real-clip-1", TaskID: &taskID, AccountID: accID, APIKeyID: keyID,
		UpstreamStatus: biz.ClipUpstreamSubmitted, MediaStatus: biz.ClipMediaPending,
	}); err != nil {
		t.Fatalf("upsert task clip: %v", err)
	}
	if byTask, err := repo.ListByTaskID(ctx, taskID); err != nil || len(byTask) != 1 || byTask[0].ClipID != "real-clip-1" {
		t.Fatalf("ListByTaskID = %+v, %v", byTask, err)
	}

	// Voice recording task persists structured Result JSONB.
	vrTaskID := uuid.New()
	if err := tasks.Create(ctx, &biz.SunoTask{
		ID: vrTaskID, RequestID: "req-vr-1", APIKeyID: keyID, Operation: biz.VoiceOperationRecording, Status: biz.ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create voice recording task: %v", err)
	}
	vrResult := &biz.SunoTaskResult{
		VoiceRecording: &biz.SunoTaskVoiceRecordingResult{
			ID:               "vox-clip-1",
			Status:           biz.ClipUpstreamComplete,
			SourceClipID:     "src-clip-1",
			VoiceRecordingID: "rec-vr-1",
			VocalStartS:      1.5,
			VocalEndS:        15.0,
		},
	}
	updatedVR, applied, err := tasks.UpdateStatus(ctx, vrTaskID, biz.SunoTaskUpdate{
		Status:    biz.ClipUpstreamComplete,
		AccountID: &accID,
		Result:    vrResult,
	})
	if err != nil || !applied || updatedVR.Status != biz.ClipUpstreamComplete ||
		updatedVR.Result == nil || updatedVR.Result.VoiceRecording == nil ||
		updatedVR.Result.VoiceRecording.VoiceRecordingID != "rec-vr-1" ||
		updatedVR.Result.VoiceRecording.VocalStartS != 1.5 || updatedVR.Result.VoiceRecording.VocalEndS != 15.0 {
		t.Fatalf("UpdateStatus voice recording result = %+v, applied=%v, err=%v", updatedVR, applied, err)
	}

	// Stems and MIDI task results persist via JSONB.
	stemsTaskID := uuid.New()
	if err := tasks.Create(ctx, &biz.SunoTask{
		ID: stemsTaskID, RequestID: "req-stems-1", APIKeyID: keyID, Operation: "stems", Status: biz.ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create stems task: %v", err)
	}
	updatedStems, applied, err := tasks.UpdateStatus(ctx, stemsTaskID, biz.SunoTaskUpdate{
		Status: biz.ClipUpstreamQueued,
		Result: &biz.SunoTaskResult{
			Stems: &biz.SunoTaskStemsResult{
				SourceAudioID: "src-1",
				Mode:          "two",
				Entries: []biz.SunoTaskStemEntry{
					{AudioID: "st-1", Name: "vocals", Take: 1},
					{AudioID: "st-2", Name: "instrumental", Take: 1},
				},
			},
		},
	})
	if err != nil || !applied || updatedStems.Result == nil || updatedStems.Result.Stems == nil ||
		len(updatedStems.Result.Stems.Entries) != 2 || updatedStems.Result.Stems.Entries[0].Name != "vocals" {
		t.Fatalf("UpdateStatus stems result = %+v, applied=%v, err=%v", updatedStems, applied, err)
	}

	midiTaskID := uuid.New()
	if err := tasks.Create(ctx, &biz.SunoTask{
		ID: midiTaskID, RequestID: "req-midi-1", APIKeyID: keyID, Operation: "midi", Status: biz.ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatalf("create midi task: %v", err)
	}
	updatedMIDI, applied, err := tasks.UpdateStatus(ctx, midiTaskID, biz.SunoTaskUpdate{
		Status: biz.ClipUpstreamComplete,
		Result: &biz.SunoTaskResult{
			MIDI: &biz.SunoTaskMIDIResult{
				ClipID:    "src-1",
				ObjectKey: "clips/src-1/transcription.mid",
				Instruments: []biz.SunoMIDIInstrument{
					{Name: "Piano", Program: 0, IsDrum: false, NoteCount: 42},
				},
			},
		},
	})
	if err != nil || !applied || updatedMIDI.Result == nil || updatedMIDI.Result.MIDI == nil ||
		updatedMIDI.Result.MIDI.ObjectKey != "clips/src-1/transcription.mid" ||
		len(updatedMIDI.Result.MIDI.Instruments) != 1 || updatedMIDI.Result.MIDI.Instruments[0].NoteCount != 42 {
		t.Fatalf("UpdateStatus midi result = %+v, applied=%v, err=%v", updatedMIDI, applied, err)
	}
}

// A request whose every clip has ended does not stay running, whatever
// became of the task that was to close it.
func TestUsageLogEndsOnceEveryClipHasEndedIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	logs := NewSunoUsageLogRepo(d)
	if err := logs.Create(ctx, &biz.SunoUsageLog{
		ID: "req-1", Operation: "generate", Status: biz.UsageStatusRunning,
		Clips: []biz.SunoUsageClip{{ID: "clip-1", Status: biz.ClipUpstreamSubmitted}, {ID: "clip-2", Status: biz.ClipUpstreamSubmitted}},
	}); err != nil {
		t.Fatal(err)
	}
	ended := biz.SunoUsageClip{ID: "clip-1", Status: biz.ClipUpstreamError, ErrorStage: biz.ClipErrStageSubmitTimeout}
	if err := logs.SyncClipByRequestID(ctx, "req-1", ended, "", 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := logs.GetByRequestID(ctx, "req-1"); got.Status != biz.UsageStatusRunning {
		t.Fatalf("status = %s; a clip is still being made", got.Status)
	}
	ended.ID = "clip-2"
	if err := logs.SyncClipByRequestID(ctx, "req-1", ended, "", 0); err != nil {
		t.Fatal(err)
	}
	got, err := logs.GetByRequestID(ctx, "req-1")
	if err != nil || got.Status != biz.UsageStatusFailed {
		t.Fatalf("log = %s, %v; want the request closed as failed", got.Status, err)
	}
}

func TestSunoTaskRepoListStaleSubmittedIncludesQueuedZeroClipAndMIDIIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	tasks := NewSunoTaskRepo(d)
	clips := NewSunoClipRepo(d)
	now := time.Now().UTC()
	old := now.Add(-20 * time.Minute)
	keyID, accID := uuid.New(), uuid.New()

	makeTask := func(id uuid.UUID, reqID, op, status string, acc *uuid.UUID) {
		t.Helper()
		if err := tasks.Create(ctx, &biz.SunoTask{
			ID: id, RequestID: reqID, APIKeyID: keyID, AccountID: acc, Operation: op, Status: status,
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.db.SunoTask.Update().Where(sunotask.IDEQ(id)).SetUpdatedAt(old).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}

	unsubID := uuid.New()
	makeTask(unsubID, "req-unsub", "generate", biz.ClipUpstreamSubmitted, nil)
	queuedEmptyID := uuid.New()
	makeTask(queuedEmptyID, "req-q-empty", "generate", biz.ClipUpstreamQueued, &accID)
	queuedWithClipID := uuid.New()
	makeTask(queuedWithClipID, "req-q-clip", "generate", biz.ClipUpstreamQueued, &accID)
	if err := clips.UpsertSubmitted(ctx, &biz.SunoClip{
		ClipID: "clip-attached", TaskID: &queuedWithClipID, AccountID: accID, APIKeyID: keyID,
		UpstreamStatus: biz.ClipUpstreamQueued, MediaStatus: biz.ClipMediaPending,
	}); err != nil {
		t.Fatal(err)
	}
	midiID := uuid.New()
	makeTask(midiID, "req-midi-stale", "midi", biz.ClipUpstreamQueued, &accID)

	stale, err := tasks.ListStaleSubmitted(ctx, now.Add(-10*time.Minute), now.Add(-10*time.Minute), 100)
	if err != nil {
		t.Fatalf("ListStaleSubmitted: %v", err)
	}
	gotIDs := make(map[uuid.UUID]bool, len(stale))
	for _, st := range stale {
		gotIDs[st.ID] = true
	}
	if !gotIDs[unsubID] || !gotIDs[queuedEmptyID] || !gotIDs[midiID] || gotIDs[queuedWithClipID] {
		t.Fatalf("stale task IDs = %v; want unsub+queuedEmpty+midi and NOT queuedWithClip", gotIDs)
	}
}

// An unsubmitted task with a submission deadline of its own (a generation
// waiting for its voice) is stale only past that deadline, however long ago
// it was last written.
func TestSunoTaskRepoListStaleSubmittedHonoursTheTaskDeadlineIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	tasks := NewSunoTaskRepo(d)
	now := time.Now().UTC()
	old := now.Add(-20 * time.Minute)
	keyID := uuid.New()

	makeTask := func(reqID string, deadline time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := tasks.Create(ctx, &biz.SunoTask{
			ID: id, RequestID: reqID, APIKeyID: keyID, Operation: "generate", Status: biz.ClipUpstreamSubmitted, SubmitDeadlineAt: &deadline,
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.db.SunoTask.Update().Where(sunotask.IDEQ(id)).SetUpdatedAt(old).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	waiting := makeTask("req-voice-waiting", now.Add(5*time.Minute))
	overdue := makeTask("req-voice-overdue", now.Add(-10*time.Minute))

	stale, err := tasks.ListStaleSubmitted(ctx, now.Add(-10*time.Minute), now.Add(-5*time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]bool{}
	for _, st := range stale {
		got[st.ID] = true
		if st.ID == overdue && (st.SubmitDeadlineAt == nil || st.SubmitDeadlineAt.IsZero()) {
			t.Errorf("task = %+v; want its deadline read back", st)
		}
	}
	if got[waiting] || !got[overdue] {
		t.Fatalf("stale = %v; want only the task past its own deadline", got)
	}
}

func TestSunoTaskRepoListUnsettledIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	tasks := NewSunoTaskRepo(d)
	clips := NewSunoClipRepo(d)
	now := time.Now().UTC()
	keyID, accID := uuid.New(), uuid.New()
	mk := func(clipStatuses ...string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := tasks.Create(ctx, &biz.SunoTask{
			ID: id, RequestID: "req-" + id.String(), APIKeyID: keyID, AccountID: &accID,
			Operation: "generate", Status: biz.ClipUpstreamQueued,
		}); err != nil {
			t.Fatal(err)
		}
		for i, st := range clipStatuses {
			if err := clips.UpsertSubmitted(ctx, &biz.SunoClip{
				ClipID: id.String() + "-" + string(rune('a'+i)), TaskID: &id, AccountID: accID, APIKeyID: keyID,
				UpstreamStatus: st, MediaStatus: biz.ClipMediaPending,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.db.SunoTask.Update().Where(sunotask.IDEQ(id)).SetUpdatedAt(now.Add(-time.Hour)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ended := mk(biz.ClipUpstreamComplete, biz.ClipUpstreamError)
	open := mk(biz.ClipUpstreamComplete, biz.ClipUpstreamStreaming)
	empty := mk()

	// Also create a task whose upstream status is already complete and whose
	// clip media is ready, yet its usage log is still stuck in "running".
	stuckLogTaskID := uuid.New()
	stuckReqID := "req-" + stuckLogTaskID.String()
	if err := tasks.Create(ctx, &biz.SunoTask{
		ID: stuckLogTaskID, RequestID: stuckReqID, APIKeyID: keyID, AccountID: &accID,
		Operation: "generate", Status: biz.ClipUpstreamComplete,
	}); err != nil {
		t.Fatal(err)
	}
	if err := clips.UpsertSubmitted(ctx, &biz.SunoClip{
		ClipID: stuckLogTaskID.String() + "-a", TaskID: &stuckLogTaskID, AccountID: accID, APIKeyID: keyID,
		UpstreamStatus: biz.ClipUpstreamComplete, MediaStatus: biz.ClipMediaReady,
	}); err != nil {
		t.Fatal(err)
	}
	usageLogs := NewSunoUsageLogRepo(d)
	if err := usageLogs.Create(ctx, &biz.SunoUsageLog{
		ID: stuckReqID, TaskID: stuckLogTaskID.String(), At: now.Add(-time.Hour),
		KeyID: keyID, KeyName: "k1", Operation: "generate", Endpoint: "POST /v0/audio",
		Status: biz.UsageStatusRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.db.SunoTask.Update().Where(sunotask.IDEQ(stuckLogTaskID)).SetUpdatedAt(now.Add(-time.Hour)).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := tasks.ListUnsettled(ctx, now.Add(-time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, task := range got {
		ids[task.ID] = true
	}
	if !ids[ended] || !ids[stuckLogTaskID] || ids[open] || ids[empty] {
		t.Fatalf("unsettled = %v; want ended + stuckLogTaskID only", ids)
	}
}

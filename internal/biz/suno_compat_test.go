package biz

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

type stubCompatObjectStore struct {
	ObjectStore
}

func (stubCompatObjectStore) PresignGet(_ context.Context, key string, _ time.Duration, _ string) (string, error) {
	return "https://s3.example.test/" + key, nil
}

func TestBuildSunoCompatTaskGatesOnMediaReadiness(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000100, 0).UTC()
	pipeline := &SunoClipPipelineUsecase{
		store: stubCompatObjectStore{},
		now:   func() time.Time { return now },
	}
	task := &SunoTask{
		ID:        uuid.New(),
		Operation: "generate",
		Status:    ClipUpstreamComplete,
		CreatedAt: now.Add(-30 * time.Second),
		UpdatedAt: now,
	}

	t.Run("upstream complete but media still ingesting stays IN_PROGRESS", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:           "clip-1",
				Title:            "Song A",
				UpstreamStatus:   ClipUpstreamComplete,
				MediaStatus:      ClipMediaProcessing,
				UpstreamAudioURL: "https://cdn.suno.ai/clip-1.mp3",
			},
			{
				ClipID:         "clip-2",
				Title:          "Song B",
				UpstreamStatus: ClipUpstreamComplete,
				MediaStatus:    ClipMediaReady,
				AudioObjectKey: "clips/clip-2/audio.m4a",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "IN_PROGRESS" || got.Progress != "50%" || got.FinishTime != 0 {
			t.Fatalf("ingesting task = status:%q progress:%q finish:%d; want IN_PROGRESS / 50%% / 0", got.Status, got.Progress, got.FinishTime)
		}
		if len(got.Clips) != 2 || got.Clips[0].Status != ClipUpstreamStreaming || got.Clips[0].AudioURL != nil {
			t.Fatalf("clip[0] should remain gated streaming without audio_url, got %+v", got.Clips[0])
		}
	})

	t.Run("all clips media ready transitions to SUCCESS with audio_url", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:         "clip-1",
				Title:          "Song A",
				UpstreamStatus: ClipUpstreamComplete,
				MediaStatus:    ClipMediaReady,
				AudioObjectKey: "clips/clip-1/audio.m4a",
				CoverObjectKey: "clips/clip-1/cover.jpg",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "SUCCESS" || got.Progress != "100%" || got.FinishTime != now.Unix() {
			t.Fatalf("ready task = status:%q progress:%q finish:%d; want SUCCESS / 100%% / %d", got.Status, got.Progress, got.FinishTime, now.Unix())
		}
		if len(got.Clips) != 1 || got.Clips[0].AudioURL == nil || *got.Clips[0].AudioURL == "" {
			t.Fatalf("clip[0] missing presigned audio_url: %+v", got.Clips)
		}
	})

	t.Run("all clips failed transitions to FAILURE with error message", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:         "clip-err",
				Title:          "Song Err",
				UpstreamStatus: ClipUpstreamError,
				MediaStatus:    ClipMediaFailed,
				ErrorMessage:   "moderation rejected",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "FAILURE" || got.FailReason != "moderation rejected" || got.FinishTime == 0 {
			t.Fatalf("failed task = %+v; want FAILURE with fail_reason", got)
		}
	})
}

func TestGatewayUsageLogRecordsClientPathAndModelMapping(t *testing.T) {
	f := newGatewayFixture()
	f.uc.UseModelMappingSource(StaticSunoModelMapping{
		Mapping: map[string]string{
			"chirp-v3-0": "v6-mini",
		},
	})
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc-1", 10, "tok-1")
	if _, err := f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name:         acc.Name,
		Priority:     acc.Priority,
		Weight:       acc.Weight,
		ModelMapping: map[string]string{"v6-mini": "v6"},
	}); err != nil {
		t.Fatalf("update account model mapping: %v", err)
	}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Path != "/v0/audio" {
			t.Fatalf("driver received path=%q; want /v0/audio", req.Path)
		}
		if req.ResolvedModel != StudioModelV6 {
			t.Fatalf("driver ResolvedModel=%q; want %q", req.ResolvedModel, StudioModelV6)
		}
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"clips":[{"id":"clip-1","title":"Mapped Song"}]}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ClientPath:  "/suno/submit/MUSIC",
		ContentType: "application/json",
		Body:        []byte(`{"description":"mapped test"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "chirp-v3-0",
			RequiredModel: StudioModelFor("chirp-v3-0"),
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Handle status=%d body=%s", resp.StatusCode, resp.Body)
	}

	logged, err := f.logRepo.GetByRequestID(context.Background(), resp.RequestID)
	if err != nil || logged == nil {
		t.Fatalf("usage log missing: %v", err)
	}
	if logged.Endpoint != "POST /suno/submit/MUSIC" {
		t.Fatalf("Endpoint = %q; want %q", logged.Endpoint, "POST /suno/submit/MUSIC")
	}
	if logged.RequestedModel != "chirp-v3-0" {
		t.Fatalf("RequestedModel = %q; want %q", logged.RequestedModel, "chirp-v3-0")
	}
	if logged.Model != "v6" {
		t.Fatalf("Model = %q; want %q", logged.Model, "v6")
	}
}

// A mapping of the default model rewrites a generation that names none, but a
// mapping that names a fixed model never rewrites an operation Suno serves
// with that model only.
func TestGlobalModelMappingSkipsFixedModelRoutes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route SunoGatewayRoute
		want  string
	}{
		{"generation without a model", SunoGatewayRoute{
			Operation: "generate", Capability: SunoCapAudio, RequiredModel: StudioModelFor(""),
		}, StudioModelV6Mini},
		{"MIDI transcription", SunoGatewayRoute{
			Operation: "export", Capability: SunoCapUpload, RequiredModel: StudioModelV6Wild, FixedModel: true,
		}, StudioModelV6Wild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			f.uc.UseModelMappingSource(StaticSunoModelMapping{Mapping: map[string]string{
				"v6":      "v6-mini",
				"v6-wild": "v6-mini",
			}})
			rawKey, _ := f.addKey(t, "k1")
			f.addAccount(t, "acc-1", 10, "tok-1")
			var got string
			f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
				got = req.ResolvedModel
				return &SunoUpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{}`)}, nil
			}
			route := tc.route
			resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
				Method: http.MethodPost, Path: "/v0/x", ContentType: "application/json",
				Body: []byte(`{}`), BearerToken: rawKey, Route: &route,
			})
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("Handle status=%d body=%s", resp.StatusCode, resp.Body)
			}
			if got != tc.want {
				t.Fatalf("driver ResolvedModel = %q; want %q", got, tc.want)
			}
		})
	}
}

func newAsyncCompatFixture(t *testing.T) (*gatewayFixture, *memSunoTaskRepo, *memSunoClipQueue) {
	t.Helper()
	f := newGatewayFixture()
	taskRepo := newMemSunoTaskRepo()
	clipRepo := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, stubCompatObjectStore{}, nil, nil, nil, nil)
	f.uc.pipeline = pipeline
	return f, taskRepo, queue
}

func TestSubmitCompatLyricsAsyncAndProcess(t *testing.T) {
	ctx := context.Background()
	f, taskRepo, queue := newAsyncCompatFixture(t)
	rawKey, key := f.addKey(t, "k-lyrics")
	acc := f.addAccount(t, "acc-lyrics", 10, "tok-lyrics")

	driverCalls := 0
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		driverCalls++
		if req.Method != http.MethodPost || req.Path != "/v0/lyrics" {
			t.Fatalf("driver received %s %s; want POST /v0/lyrics", req.Method, req.Path)
		}
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"title":"Autumn Rain","text":"[Verse 1]\nSoft rain falls in Kyoto"}`),
		}, nil
	}

	reqID := "req-compat-lyrics-1"
	taskIDStr, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
		RequestID:   reqID,
		Method:      http.MethodPost,
		Path:        "/v0/lyrics",
		ClientPath:  "/suno/submit/LYRICS",
		ContentType: "application/json",
		Body:        []byte(`{"prompt":"autumn rain in Kyoto"}`),
		BearerToken: rawKey,
		ClientIP:    "127.0.0.1",
		UserAgent:   "test-agent",
		Route: &SunoGatewayRoute{
			Operation:    "lyrics",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityNone,
			FreeCredits:  true,
		},
	})
	if errResp != nil {
		t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
	}
	taskID, err := uuid.Parse(taskIDStr)
	if err != nil {
		t.Fatalf("invalid task_id %q: %v", taskIDStr, err)
	}
	if driverCalls != 0 {
		t.Fatalf("SubmitCompatLyrics called upstream synchronously (%d calls); want 0", driverCalls)
	}
	if len(queue.compatLyrics) != 1 {
		t.Fatalf("enqueued compat lyrics tasks = %d; want 1", len(queue.compatLyrics))
	}
	payload := queue.compatLyrics[0]
	if payload.TaskID != taskID || payload.RequestID != reqID || payload.APIKeyID != key.ID {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	// Fetch before worker executes: must be SUBMITTED with no lyrics yet.
	pendingItems, ferr := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
	if ferr != nil || len(pendingItems) != 1 {
		t.Fatalf("FetchCompatTasks pending: items=%d err=%+v", len(pendingItems), ferr)
	}
	if pendingItems[0].Action != "LYRICS" || pendingItems[0].Status != "SUBMITTED" || pendingItems[0].Progress != "0%" || pendingItems[0].Lyrics != nil {
		t.Fatalf("unexpected pending task view: %+v", pendingItems[0])
	}

	// Initial usage log records the Suno-API path and running status.
	runningLog, err := f.logRepo.GetByRequestID(ctx, reqID)
	if err != nil || runningLog == nil {
		t.Fatalf("initial usage log missing: %v", err)
	}
	if runningLog.Endpoint != "POST /suno/submit/LYRICS" || runningLog.Status != UsageStatusRunning || runningLog.TaskID != taskIDStr {
		t.Fatalf("unexpected initial usage log: %+v", runningLog)
	}

	// Execute background worker task.
	if err := f.uc.ProcessCompatLyrics(ctx, payload); err != nil {
		t.Fatalf("ProcessCompatLyrics failed: %v", err)
	}
	if driverCalls != 1 {
		t.Fatalf("driverCalls = %d; want 1", driverCalls)
	}

	// Fetch after worker executes: must be SUCCESS with title + text.
	doneItems, ferr := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
	if ferr != nil || len(doneItems) != 1 {
		t.Fatalf("FetchCompatTasks done: items=%d err=%+v", len(doneItems), ferr)
	}
	got := doneItems[0]
	if got.Action != "LYRICS" || got.Status != "SUCCESS" || got.Progress != "100%" || got.FinishTime == 0 {
		t.Fatalf("unexpected completed task view: %+v", got)
	}
	if got.Lyrics == nil || got.Lyrics.Title != "Autumn Rain" || got.Lyrics.Text != "[Verse 1]\nSoft rain falls in Kyoto" || got.Lyrics.Status != "complete" {
		t.Fatalf("unexpected lyrics payload: %+v", got.Lyrics)
	}

	// Stored task has AccountID and complete status.
	stored, err := taskRepo.Get(ctx, taskID)
	if err != nil || stored.AccountID == nil || *stored.AccountID != acc.ID {
		t.Fatalf("stored task missing account attribution: task=%+v err=%v", stored, err)
	}

	// Usage log settled as success with account attribution.
	settledLog, err := f.logRepo.GetByRequestID(ctx, reqID)
	if err != nil || settledLog == nil {
		t.Fatalf("settled usage log missing: %v", err)
	}
	if settledLog.Status != UsageStatusSuccess || settledLog.AccountID == nil || *settledLog.AccountID != acc.ID || len(settledLog.Attempts) != 1 {
		t.Fatalf("unexpected settled usage log: %+v", settledLog)
	}

	// Duplicate delivery is a no-op and does not invoke upstream again.
	if err := f.uc.ProcessCompatLyrics(ctx, payload); err != nil {
		t.Fatalf("duplicate ProcessCompatLyrics failed: %v", err)
	}
	if driverCalls != 1 {
		t.Fatalf("duplicate delivery triggered upstream again: driverCalls=%d", driverCalls)
	}
}

func TestSubmitCompatLyricsFailureAbandonAndEnqueueError(t *testing.T) {
	ctx := context.Background()

	t.Run("a refused request marks task FAILURE and settles usage log", func(t *testing.T) {
		f, _, queue := newAsyncCompatFixture(t)
		rawKey, _ := f.addKey(t, "k-fail")
		f.addAccount(t, "acc-fail", 10, "tok-fail")
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusBadRequest,
				ContentType: "application/json",
				Body:        []byte(`{"error":"prompt rejected","code":"invalid_request"}`),
			}, nil
		}

		reqID := "req-compat-lyrics-fail"
		taskIDStr, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID:   reqID,
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			ContentType: "application/json",
			Body:        []byte(`{"prompt":"fail test"}`),
			BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}
		if err := f.uc.ProcessCompatLyrics(ctx, queue.compatLyrics[0]); err != nil {
			t.Fatalf("ProcessCompatLyrics returned err: %v", err)
		}

		items, ferr := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
		if ferr != nil || len(items) != 1 {
			t.Fatalf("FetchCompatTasks failed: items=%d err=%+v", len(items), ferr)
		}
		if items[0].Status != "FAILURE" || items[0].FailReason == "" || items[0].FinishTime == 0 {
			t.Fatalf("expected FAILURE with fail_reason, got %+v", items[0])
		}
		logged, err := f.logRepo.GetByRequestID(ctx, reqID)
		if err != nil || logged == nil || logged.Status != UsageStatusFailed {
			t.Fatalf("expected failed usage log, got %+v err=%v", logged, err)
		}
	})

	t.Run("a failure for the moment leaves the task open for asynq", func(t *testing.T) {
		f, _, queue := newAsyncCompatFixture(t)
		rawKey, _ := f.addKey(t, "k-later")
		f.addAccount(t, "acc-later", 10, "tok-later")
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusBadGateway,
				ContentType: "application/json",
				Body:        []byte(`{"error":"upstream lyrics down","code":"upstream_error"}`),
			}, nil
		}
		reqID := "req-compat-lyrics-later"
		taskIDStr, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID: reqID, Method: http.MethodPost, Path: "/v0/lyrics", ClientPath: "/suno/submit/LYRICS",
			ContentType: "application/json", Body: []byte(`{"prompt":"later test"}`), BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}
		err := f.uc.ProcessCompatLyrics(ctx, queue.compatLyrics[0])
		var retry *compatLyricsRetryError
		if !errors.As(err, &retry) {
			t.Fatalf("ProcessCompatLyrics err = %v; want a retry for asynq", err)
		}
		items, _ := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
		if len(items) != 1 || items[0].Status == "FAILURE" || items[0].Status == "SUCCESS" {
			t.Fatalf("task = %+v; want it still open", items)
		}

		// Once asynq runs out of attempts the task is failed with that cause.
		f.uc.AbandonCompatLyrics(ctx, queue.compatLyrics[0], err)
		items, _ = f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
		if len(items) != 1 || items[0].Status != "FAILURE" || items[0].FailReason == "" {
			t.Fatalf("task = %+v; want FAILURE after the last attempt", items)
		}
		logged, lerr := f.logRepo.GetByRequestID(ctx, reqID)
		if lerr != nil || logged == nil || logged.Status != UsageStatusFailed || logged.ErrorType != retry.ErrType {
			t.Fatalf("usage log = %+v, %v; want failed as %q", logged, lerr, retry.ErrType)
		}
	})

	t.Run("no account free for the moment leaves the task open for asynq", func(t *testing.T) {
		f, _, queue := newAsyncCompatFixture(t)
		rawKey, _ := f.addKey(t, "k-cool")
		acc := f.addAccount(t, "acc-cool", 10, "tok-cool")
		taskIDStr, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID: "req-compat-lyrics-cool", Method: http.MethodPost, Path: "/v0/lyrics", ClientPath: "/suno/submit/LYRICS",
			ContentType: "application/json", Body: []byte(`{"prompt":"cool test"}`), BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}
		_ = f.accRepo.SetCooldown(ctx, acc.ID, time.Now().Add(time.Hour), cooldownRateLimited)
		var retry *compatLyricsRetryError
		if err := f.uc.ProcessCompatLyrics(ctx, queue.compatLyrics[0]); !errors.As(err, &retry) {
			t.Fatalf("ProcessCompatLyrics err = %v; want a retry for asynq", err)
		}
		items, _ := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
		if len(items) != 1 || items[0].Status == "FAILURE" {
			t.Fatalf("task = %+v; want it still open", items)
		}
	})

	t.Run("a task settled meanwhile is not counted as a success", func(t *testing.T) {
		f, taskRepo, queue := newAsyncCompatFixture(t)
		rawKey, key := f.addKey(t, "k-settled")
		f.addAccount(t, "acc-settled", 10, "tok-settled")
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			// The sweep gives the task up while Suno answers.
			stage, msg := ClipErrStagePollTimeout, "Lyrics generation timed out"
			_, _, _ = taskRepo.UpdateStatus(ctx, queue.compatLyrics[0].TaskID, SunoTaskUpdate{Status: ClipUpstreamUnknown, ErrorStage: &stage, ErrorMessage: &msg})
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"title":"t","text":"x"}`)}, nil
		}
		_, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID: "req-compat-lyrics-settled", Method: http.MethodPost, Path: "/v0/lyrics", ClientPath: "/suno/submit/LYRICS",
			ContentType: "application/json", Body: []byte(`{"prompt":"settled test"}`), BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}
		if err := f.uc.ProcessCompatLyrics(ctx, queue.compatLyrics[0]); err != nil {
			t.Fatalf("ProcessCompatLyrics: %v", err)
		}
		if k, _ := f.keyRepo.Get(ctx, key.ID); k != nil && k.SuccessfulCalls != 0 {
			t.Fatalf("key successes = %d; want none for a task already given up", k.SuccessfulCalls)
		}
		if logged, _ := f.logRepo.GetByRequestID(ctx, "req-compat-lyrics-settled"); logged != nil && logged.Status == UsageStatusSuccess {
			t.Fatalf("usage log = %+v; want it not marked a success", logged)
		}
	})

	t.Run("AbandonCompatLyrics marks exhausted task FAILURE", func(t *testing.T) {
		f, _, queue := newAsyncCompatFixture(t)
		rawKey, _ := f.addKey(t, "k-abandon")
		f.addAccount(t, "acc-abandon", 10, "tok-abandon")

		reqID := "req-compat-lyrics-abandon"
		taskIDStr, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID:   reqID,
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			ContentType: "application/json",
			Body:        []byte(`{"prompt":"abandon test"}`),
			BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}
		f.uc.AbandonCompatLyrics(ctx, queue.compatLyrics[0], errors.New("worker retries exhausted"))

		items, ferr := f.uc.FetchCompatTasks(ctx, rawKey, []string{taskIDStr}, true)
		if ferr != nil || len(items) != 1 {
			t.Fatalf("FetchCompatTasks failed: items=%d err=%+v", len(items), ferr)
		}
		if items[0].Status != "FAILURE" || items[0].FailReason == "" {
			t.Fatalf("expected FAILURE after abandon, got %+v", items[0])
		}
		logged, err := f.logRepo.GetByRequestID(ctx, reqID)
		if err != nil || logged == nil || logged.Status != UsageStatusFailed {
			t.Fatalf("expected failed usage log after abandon, got %+v err=%v", logged, err)
		}
	})

	t.Run("enqueue failure rolls back task and returns 500", func(t *testing.T) {
		f, taskRepo, queue := newAsyncCompatFixture(t)
		queue.compatLyricsErr = errors.New("redis unavailable")
		rawKey, _ := f.addKey(t, "k-qerr")
		f.addAccount(t, "acc-qerr", 10, "tok-qerr")

		reqID := "req-compat-lyrics-qerr"
		_, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID:   reqID,
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			ContentType: "application/json",
			Body:        []byte(`{"prompt":"qerr test"}`),
			BearerToken: rawKey,
		})
		if errResp == nil || errResp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("expected 500 on enqueue error, got %+v", errResp)
		}
		logged, err := f.logRepo.GetByRequestID(ctx, reqID)
		if err != nil || logged == nil || logged.Status != UsageStatusFailed {
			t.Fatalf("expected failed usage log on enqueue error, got %+v err=%v", logged, err)
		}
		taskID, err := uuid.Parse(logged.TaskID)
		if err != nil {
			t.Fatalf("logged TaskID invalid: %q (%v)", logged.TaskID, err)
		}
		stored, err := taskRepo.Get(ctx, taskID)
		if err != nil || stored.Status != ClipUpstreamError {
			t.Fatalf("expected rolled-back task in error status, got %+v err=%v", stored, err)
		}
	})

	t.Run("failure status write error propagates to asynq for retry", func(t *testing.T) {
		f, taskRepo, queue := newAsyncCompatFixture(t)
		rawKey, _ := f.addKey(t, "k-write-err")
		f.addAccount(t, "acc-write-err", 10, "tok-write-err")
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			return &SunoUpstreamResponse{
				StatusCode:  http.StatusBadRequest,
				ContentType: "application/json",
				Body:        []byte(`{"error":"prompt rejected","code":"invalid_request"}`),
			}, nil
		}

		reqID := "req-compat-lyrics-write-err"
		_, errResp := f.uc.SubmitCompatLyrics(ctx, SunoGatewayRequest{
			RequestID:   reqID,
			Method:      http.MethodPost,
			Path:        "/v0/lyrics",
			ClientPath:  "/suno/submit/LYRICS",
			ContentType: "application/json",
			Body:        []byte(`{"prompt":"write err test"}`),
			BearerToken: rawKey,
		})
		if errResp != nil {
			t.Fatalf("SubmitCompatLyrics returned error: %+v", errResp)
		}

		dbErr := errors.New("postgres write failed")
		f.uc.pipeline.tasks = &failErrorStatusTaskRepo{SunoTaskRepo: taskRepo, err: dbErr}
		if err := f.uc.ProcessCompatLyrics(ctx, queue.compatLyrics[0]); !errors.Is(err, dbErr) {
			t.Fatalf("ProcessCompatLyrics err = %v; want %v so asynq retries", err, dbErr)
		}
	})
}

type failErrorStatusTaskRepo struct {
	SunoTaskRepo
	err error
}

func (r *failErrorStatusTaskRepo) UpdateStatus(ctx context.Context, id uuid.UUID, upd SunoTaskUpdate) (*SunoTask, bool, error) {
	if upd.Status == ClipUpstreamError {
		return nil, false, r.err
	}
	return r.SunoTaskRepo.UpdateStatus(ctx, id, upd)
}

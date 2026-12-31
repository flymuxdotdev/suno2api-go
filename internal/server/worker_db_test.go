package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/hibiken/asynq"
)

func testDatabaseWorker(t *testing.T) (*Worker, *data.Data) {
	t.Helper()
	d, cleanup, err := data.NewData(&conf.Data{Database: &conf.Data_Database{Driver: "sqlite", Source: ":memory:", AutoMigrate: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	box, err := biz.NewMailBox(&conf.Auth{SecretKey: strings.Repeat("s", 32)})
	if err != nil {
		t.Fatal(err)
	}
	settings := data.NewSettingRepo(d)
	store := data.NewObjectStore(settings, box, data.LocalStorageOptions{
		LocalDir: t.TempDir(), SigningKey: []byte(strings.Repeat("k", 32)), Settings: settings,
	})
	proxies := biz.NewSunoProxyUsecaseWithBox(data.NewSunoProxyRepo(d), nil, nil)
	tasks := data.NewSunoTaskRepo(d)
	accounts := data.NewSunoAccountRepo(d)
	state := data.NewSunoAccountStateRepo(d)
	keys := data.NewSunoAPIKeyRepo(d)
	logs := data.NewSunoUsageLogRepo(d)
	clips := biz.NewSunoClipPipelineUsecase(data.NewSunoClipRepo(d), tasks, data.NewSunoClipQueue(d, nil), store, accounts, nil, proxies, nil)
	gateway := biz.NewSunoGatewayUsecase(nil, keys, accounts, state, data.NewSunoResourceRepo(d), logs, nil, proxies, clips, nil)
	voices := biz.NewSunoVoiceUsecase(data.NewSunoVoiceRepo(d), data.NewSunoVoiceEnrolmentRepo(d), tasks, keys, accounts, state, nil, proxies, store, nil, nil, nil, data.NewSunoVoiceQueue(d, nil), logs)
	files := biz.NewSunoFileUsecase(data.NewSunoFileRepo(d), store, data.NewSunoFileQueue(d), nil, nil, nil)
	svc := service.NewTaskService(biz.NewMailUsecase(nil, box), biz.NewMaintenanceUsecase(data.NewAuthStateRepo(d)), proxies, clips, gateway, voices, files)
	worker, err := NewWorker(&conf.Server{Worker: &conf.Server_Worker{Enabled: true}}, nil, d.Jobs(), svc, nil)
	if err != nil {
		t.Fatal(err)
	}
	return worker, d
}

func TestDBWorkerHandlersAndTuning(t *testing.T) {
	worker, d := testDatabaseWorker(t)
	ctx := t.Context()
	w := worker.local
	w.work = ctx
	w.polling = ctx
	tuning := biz.DefaultSunoTuning()
	tuning.VoiceDormantSweepInterval = time.Hour
	w.tuning = stubTuningSource{fn: func() biz.SunoTuning { return tuning }}
	if err := w.syncSchedules(); err != nil || len(w.entries) != len(schedule)+2 {
		t.Fatal(err, w.entries)
	}
	if w.pools["default"] != 10 || w.pools[biz.SunoFileQueueName] != 4 {
		t.Fatal(w.pools)
	}
	// Exercise the real decoder for every active task with invalid input.
	active := []string{biz.TaskSendEmail, biz.TaskSunoSubmitClip, biz.TaskSunoPollClip, biz.TaskSunoMediaIngest, biz.TaskSunoMIDI, biz.TaskSunoExportWAV, biz.TaskSunoExportMP3, biz.TaskSunoCompatLyrics, biz.TaskSunoVoiceBind, biz.TaskSunoVoiceAccountCheck, biz.TaskSunoVoiceCreate, biz.TaskSunoVoiceFromAudio, biz.TaskSunoMIDIUpload, biz.TaskSunoFileFetch}
	for _, kind := range active {
		task := asynq.NewTask(kind, []byte("{"))
		if _, pattern := worker.mux.Handler(task); pattern != kind {
			t.Fatalf("unregistered %s", kind)
		}
		if err := worker.mux.ProcessTask(ctx, task); !errors.Is(err, asynq.SkipRetry) {
			t.Fatal(kind, err)
		}
	}
	// Run scheduled handlers against the same SQLite database as the queue.
	for s, id := range w.entries {
		w.cron.Entry(id).Job.Run()
		j, err := d.Jobs().Claim(ctx, "default", jobLease)
		if err != nil || j == nil || j.Type != s.task {
			t.Fatal(j, err)
		}
		if _, pattern := worker.mux.Handler(asynq.NewTask(j.Type, nil)); pattern != j.Type {
			t.Fatal(j.Type)
		}
		if err := w.execute(j); err != nil {
			t.Fatal(err)
		}
	}
	keep := w.entries[schedule[0]]
	tuning.VoiceDormantSweepInterval = 0
	tuning.ClipSweepInterval = 3 * time.Minute
	if err := w.syncSchedules(); err != nil || len(w.entries) != len(schedule)+1 || w.entries[schedule[0]] != keep || w.entries[sunoSchedules(tuning)[0]] == 0 {
		t.Fatal(w.entries, err)
	}
}

func TestDBWorkerRetryAndFinalize(t *testing.T) {
	worker, d := testDatabaseWorker(t)
	w := worker.local
	ctx := t.Context()
	w.work = ctx
	q := data.NewSunoClipQueue(d, nil)
	if err := q.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: "test"}); err != nil {
		t.Fatal(err)
	}
	j, err := d.Jobs().Claim(ctx, "default", jobLease)
	if err != nil || j == nil {
		t.Fatal(err)
	}
	finalized := 0
	w.finalize = func(ctx context.Context, task *asynq.Task, err error) { finalized++ }
	w.handler = asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
		if n, maxRetry := service.TaskRetries(ctx); n != 0 || maxRetry != 8 {
			t.Fatal(n, maxRetry)
		}
		return errors.New("retry")
	})
	if err := w.execute(j); err != nil || finalized != 0 {
		t.Fatal(err, finalized)
	}
	if again, err := d.Jobs().Claim(ctx, "default", jobLease); again != nil || err != nil {
		t.Fatal(again, err)
	}
	for _, cause := range []error{asynq.SkipRetry, errors.New("exhausted")} {
		if err := q.EnqueueExportMP3(ctx, biz.SunoExportMP3Payload{ClipID: "a"}); err != nil {
			t.Fatal(err)
		}
		j, err := d.Jobs().Claim(ctx, "default", jobLease)
		if err != nil || j == nil {
			t.Fatal(j, err)
		}
		if cause != asynq.SkipRetry {
			j.Attempts = j.MaxRetries + 1
		}
		w.handler = asynq.HandlerFunc(func(context.Context, *asynq.Task) error { return cause })
		if err := w.execute(j); err != nil {
			t.Fatal(err)
		}
	}
	if finalized != 2 {
		t.Fatal(finalized)
	}
	for i, want := range wavExportRetryBackoff {
		if got := retryDelay(i+1, nil, asynq.NewTask(biz.TaskSunoExportWAV, nil)); got != want {
			t.Fatal(got)
		}
	}
}

func TestDBWorkerDrain(t *testing.T) {
	worker, d := testDatabaseWorker(t)
	started := make(chan struct{})
	release := make(chan struct{})
	worker.local.handler = asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
		if task.Type() != "drain" {
			return nil
		}
		close(started)
		select {
		case <-ctx.Done():
			t.Error("cancelled before drain")
		case <-release:
		}
		return nil
	})
	if err := d.Jobs().Schedule(t.Context(), "drain", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("did not start")
	}
	done := make(chan error, 1)
	go func() { done <- worker.Stop(context.Background()) }()
	<-worker.local.polling.Done()
	select {
	case <-done:
		t.Fatal("did not drain")
	default:
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("drain timed out")
	}
}

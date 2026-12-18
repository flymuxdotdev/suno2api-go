package data

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	j "github.com/flymuxdotdev/suno2api-go/internal/data/ent/backgroundjob"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

func TestDBQueueActiveTypes(t *testing.T) {
	d, _ := localTestData(t, ":memory:")
	ctx := t.Context()
	box, err := biz.NewMailBox(&conf.Auth{SecretKey: strings.Repeat("s", 32)})
	if err != nil {
		t.Fatal(err)
	}
	clips := NewSunoClipQueue(d, nil)
	voices := NewSunoVoiceQueue(d, nil)
	files := NewSunoFileQueue(d)
	mail := NewMailQueue(d, box)
	expected := map[string]error{
		biz.TaskSendEmail:             mail.EnqueueEmail(ctx, &biz.Email{Text: "private-link"}),
		biz.TaskSunoSubmitClip:        clips.EnqueueSubmit(ctx, biz.SunoSubmitClipPayload{RequestID: "song", Attempt: 1}, 0),
		biz.TaskSunoPollClip:          clips.EnqueuePoll(ctx, biz.SunoPollClipPayload{ClipID: "clip"}, 0),
		biz.TaskSunoMediaIngest:       clips.EnqueueMediaIngest(ctx, biz.SunoMediaIngestPayload{ClipID: "clip"}, 0),
		biz.TaskSunoMIDI:              clips.EnqueueMIDI(ctx, biz.SunoMIDIPayload{}, 0),
		biz.TaskSunoMIDIUpload:        clips.EnqueueMIDIUpload(ctx, biz.SunoMIDIUploadPayload{}, 0),
		biz.TaskSunoExportWAV:         clips.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: "clip"}),
		biz.TaskSunoExportMP3:         clips.EnqueueExportMP3(ctx, biz.SunoExportMP3Payload{ClipID: "clip"}),
		biz.TaskSunoCompatLyrics:      clips.EnqueueCompatLyrics(ctx, biz.SunoCompatLyricsPayload{}),
		biz.TaskSunoVoiceAccountCheck: voices.EnqueueVoiceAccountCheck(ctx, biz.SunoVoiceAccountCheckPayload{}),
		biz.TaskSunoVoiceBind:         voices.EnqueueVoiceBind(ctx, biz.SunoVoiceBindPayload{}, 0),
		biz.TaskSunoVoiceCreate:       voices.EnqueueVoiceCreate(ctx, biz.SunoVoiceCreatePayload{}, 0),
		biz.TaskSunoVoiceFromAudio:    voices.EnqueueVoiceFromAudio(ctx, biz.SunoVoiceFromAudioPayload{}, 0),
		biz.TaskSunoFileFetch:         files.EnqueueFileFetch(ctx, biz.SunoFileFetchPayload{FileID: uuid.New()}),
	}
	for kind, err := range expected {
		if err != nil {
			t.Fatal(kind, err)
		}
	}
	for _, queue := range []string{"default", biz.SunoFileQueueName} {
		select {
		case <-d.jobs.Wake(queue):
		default:
			t.Fatal("no wakeup", queue)
		}
		for {
			job, err := d.jobs.Claim(ctx, queue, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if job == nil {
				break
			}
			if _, ok := expected[job.Type]; !ok || job.Timeout <= 0 || job.MaxRetries <= 0 || len(job.Payload) == 0 {
				t.Fatal(job.Type)
			}
			if (job.Type == biz.TaskSunoFileFetch) != (queue == biz.SunoFileQueueName) {
				t.Fatal(queue, job.Type)
			}
			if bytes.Contains(job.Payload, []byte("private-link")) {
				t.Fatal("plaintext mail")
			}
			delete(expected, job.Type)
			if err := d.jobs.Complete(ctx, job); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(expected) > 0 {
		t.Fatal(expected)
	}
}

func TestDBQueuePostgres(t *testing.T) {
	d := integrationDataWithRedis(t, nil)
	exerciseAuthState(t, NewAuthStateRepo(d))
	exerciseJobs(t, d, newDBQueue(d))
}

func TestDBQueueSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	d, _ := localTestData(t, path)
	other, _ := localTestData(t, path)
	exerciseJobs(t, d, other.jobs)
}

func exerciseJobs(t *testing.T, d *Data, other *DBQueue) {
	ctx := t.Context()
	q := d.jobs
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := q.Schedule(ctx, "periodic", time.Hour); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, err := d.db.BackgroundJob.Query().Count(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	var claims atomic.Int32
	for _, client := range []*DBQueue{q, other} {
		wg.Go(func() {
			job, err := client.Claim(ctx, "default", time.Minute)
			if err != nil {
				t.Error(err)
			}
			if job != nil {
				claims.Add(1)
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatal(claims.Load())
	}
	expire := func() {
		t.Helper()
		if err := d.db.BackgroundJob.Update().Where(j.LeaseUntilGT(0)).SetLeaseUntil(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := q.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() *biz.BackgroundJob {
		t.Helper()
		job, err := q.Claim(ctx, "default", time.Minute)
		if err != nil || job == nil {
			t.Fatal(job, err)
		}
		return job
	}
	expire()
	job := claim()
	if !job.Finalizing || job.Attempts != 1 {
		t.Fatal(job)
	}
	expire()
	again := claim()
	if !again.Finalizing || again.Token == job.Token {
		t.Fatal(again)
	}
	if ok, err := q.Renew(ctx, job, time.Minute); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := q.Complete(ctx, again); err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{biz.TaskSunoExportWAV, biz.TaskSunoExportMP3} {
		clip := NewSunoClipQueue(d, nil)
		enqueue := func() {
			t.Helper()
			var err error
			if kind == biz.TaskSunoExportWAV {
				err = clip.EnqueueExportWAV(ctx, biz.SunoExportWAVPayload{ClipID: "clip"})
			} else {
				err = clip.EnqueueExportMP3(ctx, biz.SunoExportMP3Payload{ClipID: "clip"})
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		enqueue()
		enqueue()
		first := claim()
		if first.Type != kind || first.Attempts != 1 {
			t.Fatal(first)
		}
		if ok, err := q.Renew(ctx, first, time.Minute); !ok || err != nil {
			t.Fatal(ok, err)
		}
		expire()
		retry := claim()
		if retry.ID != first.ID || retry.Attempts != 2 || retry.Finalizing {
			t.Fatal(retry)
		}
		if ok, err := q.Finalize(ctx, retry, "failed"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		retry.Finalizing = true
		if err := q.Complete(ctx, retry); err != nil {
			t.Fatal(err)
		}
		enqueue()
		fresh := claim()
		if fresh.ID == retry.ID {
			t.Fatal("archived job reused")
		}
		if err := q.Complete(ctx, fresh); err != nil {
			t.Fatal(err)
		}
		enqueue()
		active := claim()
		child, cancel := context.WithCancel(ctx)
		remove, err := q.Track(child, active, cancel)
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Cancel(ctx, active.ID); err != nil {
			t.Fatal(err)
		}
		remove()
		if child.Err() == nil {
			t.Fatal("not cancelled")
		}
	}
	if _, err := q.EnqueueContext(ctx, asynq.NewTask("later", nil), asynq.ProcessIn(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if job, err := q.Claim(ctx, "default", time.Minute); job != nil || err != nil {
		t.Fatal(job, err)
	}
}

func TestDBQueueAtomicSubmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "atomic.db")
	d, stop := localTestData(t, path)
	tasks := NewSunoTaskRepo(d)
	queue := NewSunoClipQueue(d, biz.NewSunoTuningStore(NewSettingRepo(d)))
	id := uuid.New()
	sentinel := errors.New("rollback")
	save := func(errAfter error) error {
		return queue.(biz.JobTransaction).WithJobTransaction(ctx, func(ctx context.Context) error {
			if err := tasks.Create(ctx, &biz.SunoTask{ID: id, RequestID: "req", APIKeyID: uuid.New()}); err != nil {
				return err
			}
			if err := queue.EnqueueSubmit(ctx, biz.SunoSubmitClipPayload{TaskID: id, Attempt: 1, RequestID: "req"}, 0); err != nil {
				return err
			}
			return errAfter
		})
	}
	if err := save(sentinel); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if _, err := tasks.Get(ctx, id); !errors.Is(err, biz.ErrSunoTaskNotFound) {
		t.Fatal(err)
	}
	if n, err := d.db.BackgroundJob.Query().Count(ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if err := save(nil); err != nil {
		t.Fatal(err)
	}
	job, err := d.jobs.Claim(ctx, "default", time.Minute)
	if err != nil || job == nil {
		t.Fatal(err)
	}
	stale := *job
	stale.Token = "stale"
	if ok, err := tasks.BeginSubmission(biz.WithDeliveryLease(ctx, &stale), id, 1); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := tasks.BeginSubmission(biz.WithDeliveryLease(ctx, job), id, 1); !ok || err != nil {
		t.Fatal(ok, err)
	}
	stop()
	d, _ = localTestData(t, path)
	tasks = NewSunoTaskRepo(d)
	if ok, err := tasks.BeginSubmission(ctx, id, 2); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := tasks.ReleaseSubmission(ctx, id, 2); err == nil {
		t.Fatal("wrong attempt released")
	}
	if err := tasks.ReleaseSubmission(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	if ok, err := tasks.BeginSubmission(ctx, id, 2); !ok || err != nil {
		t.Fatal(ok, err)
	}
	task, ok, err := tasks.MarkSubmitted(ctx, id, uuid.New(), 10)
	if !ok || err != nil || task.SubmittingAttempt != nil {
		t.Fatal(task, ok, err)
	}
	if ok, err := tasks.BeginSubmission(ctx, id, 3); ok || err != nil {
		t.Fatal(ok, err)
	}
}

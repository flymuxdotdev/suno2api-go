package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/hibiken/asynq"
)

// retryMetadata supplies the same zero-based retry counts as Asynq.
type retryMetadata struct{ retried, max int }

func WithTaskRetries(ctx context.Context, retried, maxRetry int) context.Context {
	return context.WithValue(ctx, retryMetadata{}, retryMetadata{retried, maxRetry})
}
func TaskRetries(ctx context.Context) (int, int) {
	if m, ok := ctx.Value(retryMetadata{}).(retryMetadata); ok {
		return m.retried, m.max
	}
	n, _ := asynq.GetRetryCount(ctx)
	maxRetry, _ := asynq.GetMaxRetry(ctx)
	return n, maxRetry
}

// TaskService adapts background tasks from either queue.
type TaskService struct {
	mail        *biz.MailUsecase
	maintenance *biz.MaintenanceUsecase
	proxies     *biz.SunoProxyUsecase
	accounts    *biz.SunoAccountUsecase
	clips       *biz.SunoClipPipelineUsecase
	gateway     *biz.SunoGatewayUsecase
	voices      *biz.SunoVoiceUsecase
	files       *biz.SunoFileUsecase
}

func NewTaskService(mail *biz.MailUsecase, maintenance *biz.MaintenanceUsecase, proxies *biz.SunoProxyUsecase, accounts *biz.SunoAccountUsecase, clips *biz.SunoClipPipelineUsecase, gateway *biz.SunoGatewayUsecase, voices *biz.SunoVoiceUsecase, files *biz.SunoFileUsecase) *TaskService {
	return &TaskService{mail: mail, maintenance: maintenance, proxies: proxies, accounts: accounts, clips: clips, gateway: gateway, voices: voices, files: files}
}

// Register adds every task handler to the worker's mux.
func (s *TaskService) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(biz.TaskSendEmail, s.sendEmail)
	mux.HandleFunc(biz.TaskPruneSessionIndexes, s.pruneSessionIndexes)
	mux.HandleFunc(biz.TaskSweepExpiredProxies, s.sweepExpiredProxies)
	mux.HandleFunc(biz.TaskSunoSubmitClip, s.submitSunoClip)
	mux.HandleFunc(biz.TaskSunoPollClip, s.pollSunoClip)
	mux.HandleFunc(biz.TaskSunoMediaIngest, s.ingestSunoMedia)
	mux.HandleFunc(biz.TaskSunoMIDI, s.processSunoMIDI)
	mux.HandleFunc(biz.TaskSunoExportWAV, s.exportSunoWAV)
	mux.HandleFunc(biz.TaskSunoExportMP3, s.exportSunoMP3)
	mux.HandleFunc(biz.TaskSunoCompatLyrics, s.processSunoCompatLyrics)
	mux.HandleFunc(biz.TaskSunoVoiceBind, s.rebuildSunoVoice)
	mux.HandleFunc(biz.TaskSunoVoiceAccountCheck, s.checkSunoAccountVoices)
	mux.HandleFunc(biz.TaskSunoVoiceDormantSweep, s.sweepDormantSunoVoices)
	mux.HandleFunc(biz.TaskSunoVoiceCreate, s.processSunoVoiceCreate)
	mux.HandleFunc(biz.TaskSunoVoiceFromAudio, s.processSunoVoiceFromAudio)
	mux.HandleFunc(biz.TaskSunoSweepClips, s.sweepSunoClips)
	mux.HandleFunc(biz.TaskSunoPruneVoiceRecordings, s.pruneVoiceEnrolment)
	mux.HandleFunc(biz.TaskSunoMIDIUpload, s.processSunoMIDIUpload)
	mux.HandleFunc(biz.TaskSunoFileFetch, s.fetchSunoFile)
	mux.HandleFunc(biz.TaskSunoFilePurge, s.purgeSunoFiles)
}

func (s *TaskService) processSunoMIDIUpload(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoMIDIUploadPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.gateway.ProcessMIDIUpload(ctx, p)
}

func (s *TaskService) fetchSunoFile(ctx context.Context, t *asynq.Task) error {
	if s.files == nil {
		return nil
	}
	var p biz.SunoFileFetchPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.files.ProcessFetch(ctx, p)
}

func (s *TaskService) purgeSunoFiles(ctx context.Context, _ *asynq.Task) error {
	if s.files == nil {
		return nil
	}
	n, err := s.files.PurgeExpired(ctx)
	if n > 0 {
		log.Info("suno files purged", "count", n)
	}
	return err
}

func (s *TaskService) sendEmail(ctx context.Context, t *asynq.Task) error {
	err := s.mail.SendQueued(ctx, t.Payload())
	if errors.Is(err, biz.ErrMailPayloadUnreadable) {
		// A payload that cannot be read never will be: do not retry.
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return err
}

func (s *TaskService) pruneSessionIndexes(ctx context.Context, _ *asynq.Task) error {
	n, err := s.maintenance.PruneSessionIndexes(ctx)
	if err != nil {
		return err
	}
	log.Info("pruned stale session index entries", "removed", n)
	return nil
}

func (s *TaskService) sweepExpiredProxies(ctx context.Context, _ *asynq.Task) error {
	n, err := s.proxies.SweepExpired(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		log.Info("swept expired outbound proxies", "expired", n)
	}
	return nil
}

func (s *TaskService) submitSunoClip(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoSubmitClipPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.gateway.SubmitClip(ctx, p)
}

func (s *TaskService) pollSunoClip(ctx context.Context, t *asynq.Task) error {
	var p biz.SunoPollClipPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.clips.PollClip(ctx, p)
}

func (s *TaskService) ingestSunoMedia(ctx context.Context, t *asynq.Task) error {
	var p biz.SunoMediaIngestPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.clips.IngestMedia(ctx, p)
}

func (s *TaskService) processSunoMIDI(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoMIDIPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.gateway.ProcessMIDI(ctx, p)
}

func (s *TaskService) exportSunoWAV(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoExportWAVPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	retried, maxRetry := TaskRetries(ctx)
	return s.gateway.ProcessExportWAV(ctx, p, retried, maxRetry)
}

func (s *TaskService) exportSunoMP3(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoExportMP3Payload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	retried, maxRetry := TaskRetries(ctx)
	return s.gateway.ProcessExportMP3(ctx, p, retried, maxRetry)
}

func (s *TaskService) processSunoCompatLyrics(ctx context.Context, t *asynq.Task) error {
	if s.gateway == nil {
		return nil
	}
	var p biz.SunoCompatLyricsPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.gateway.ProcessCompatLyrics(ctx, p)
}

func (s *TaskService) sweepSunoClips(ctx context.Context, _ *asynq.Task) error {
	if s.clips == nil {
		return nil
	}
	res, err := s.clips.SweepStale(ctx)
	if err != nil {
		return err
	}
	if res.Repolled+res.Reingesting+res.GivenUp+res.Settled > 0 {
		log.Warn("gave back to clips what lost tasks left waiting",
			"repolled", res.Repolled, "reingesting", res.Reingesting, "given_up", res.GivenUp, "settled", res.Settled)
	}
	return nil
}

func (s *TaskService) rebuildSunoVoice(ctx context.Context, t *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	var p biz.SunoVoiceBindPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	err := s.voices.Rebuild(ctx, p)
	if errors.Is(err, biz.ErrVoiceBindBackingOff) {
		// The lease is held as the back-off; the next generation that
		// waits for the voice queues the next rebuild after it.
		return nil
	}
	return err
}

func (s *TaskService) checkSunoAccountVoices(ctx context.Context, t *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	var p biz.SunoVoiceAccountCheckPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.voices.CheckAccountVoices(ctx, p)
}

func (s *TaskService) sweepDormantSunoVoices(ctx context.Context, _ *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	n, err := s.voices.SweepDormantVoices(ctx)
	if n > 0 {
		log.Info("freed the voice slots of dormant voices", "evicted", n)
	}
	return err
}

func (s *TaskService) processSunoVoiceCreate(ctx context.Context, t *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	var p biz.SunoVoiceCreatePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.voices.ProcessVoiceCreate(ctx, p)
}

func (s *TaskService) processSunoVoiceFromAudio(ctx context.Context, t *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	var p biz.SunoVoiceFromAudioPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.voices.ProcessVoiceFromAudio(ctx, p)
}

func (s *TaskService) pruneVoiceEnrolment(ctx context.Context, _ *asynq.Task) error {
	if s.voices == nil {
		return nil
	}
	recordings, phrases, err := s.voices.PruneVoiceEnrolment(ctx, time.Now().Add(-biz.VoiceOrphanAge))
	if err != nil {
		return err
	}
	if recordings+phrases > 0 {
		log.Info("pruned abandoned voice enrolment records", "recordings", recordings, "phrases", phrases)
	}
	return nil
}

// FinalizeExhausted is called by the worker ErrorHandler when a retryable
// Suno clip task exhausts its final attempt so clips never stay stuck.
func (s *TaskService) FinalizeExhausted(ctx context.Context, t *asynq.Task, err error) {
	if t == nil {
		return
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}

	switch t.Type() {
	case biz.TaskSunoSubmitClip:
		if s.gateway == nil {
			return
		}
		var p biz.SunoSubmitClipPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonSubmission(fctx, p, err)
		}
	case biz.TaskSunoPollClip:
		if s.clips == nil {
			return
		}
		var p biz.SunoPollClipPayload
		if json.Unmarshal(t.Payload(), &p) == nil && p.ClipID != "" {
			if !p.DeadlineAt.IsZero() && time.Now().Before(p.DeadlineAt) {
				log.Warn("suno poll retries exhausted before deadline; deferring recovery to sweep",
					"clip_id", p.ClipID, "deadline_at", p.DeadlineAt, "err", err)
				return
			}
			s.clips.MarkPollTimedOut(fctx, p.ClipID, errMsg)
		}
	case biz.TaskSunoMediaIngest:
		if s.clips == nil {
			return
		}
		var p biz.SunoMediaIngestPayload
		if json.Unmarshal(t.Payload(), &p) == nil && p.ClipID != "" {
			if !p.DeadlineAt.IsZero() && time.Now().Before(p.DeadlineAt) {
				log.Warn("suno media ingest retries exhausted before deadline; deferring recovery to sweep",
					"clip_id", p.ClipID, "deadline_at", p.DeadlineAt, "err", err)
				return
			}
			s.clips.MarkMediaIngestFailed(fctx, p.ClipID, errMsg)
		}
	case biz.TaskSunoMIDI:
		if s.gateway == nil {
			return
		}
		var p biz.SunoMIDIPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonMIDI(fctx, p, err)
		}
	case biz.TaskSunoExportWAV:
		if s.gateway == nil {
			return
		}
		var p biz.SunoExportWAVPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonExportWAV(fctx, p, err)
		}
	case biz.TaskSunoExportMP3:
		if s.gateway == nil {
			return
		}
		var p biz.SunoExportMP3Payload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonExportMP3(fctx, p, err)
		}
	case biz.TaskSunoMIDIUpload:
		if s.gateway == nil {
			return
		}
		var p biz.SunoMIDIUploadPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonMIDIUpload(fctx, p, err)
		}
	case biz.TaskSunoFileFetch:
		if s.files == nil {
			return
		}
		var p biz.SunoFileFetchPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.files.AbandonFetch(fctx, p, err)
		}
	case biz.TaskSunoCompatLyrics:
		if s.gateway == nil {
			return
		}
		var p biz.SunoCompatLyricsPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.gateway.AbandonCompatLyrics(fctx, p, err)
		}
	case biz.TaskSunoVoiceCreate:
		if s.voices == nil {
			return
		}
		var p biz.SunoVoiceCreatePayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.voices.AbandonVoiceCreate(fctx, p, err)
		}
	case biz.TaskSunoVoiceFromAudio:
		if s.voices == nil {
			return
		}
		var p biz.SunoVoiceFromAudioPayload
		if json.Unmarshal(t.Payload(), &p) == nil {
			s.voices.FailVoiceFromAudioTask(fctx, p, err)
		}
	}
}

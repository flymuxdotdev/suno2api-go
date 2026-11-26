package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// Clip lifecycle status constants across two decoupled dimensions.
const (
	ClipUpstreamSubmitted = "submitted"
	ClipUpstreamQueued    = "queued"
	ClipUpstreamStreaming = "streaming"
	ClipUpstreamComplete  = "complete"
	ClipUpstreamError     = "error"
	ClipUpstreamUnknown   = "unknown"

	ClipMediaPending    = "pending"
	ClipMediaProcessing = "processing"
	ClipMediaReady      = "ready"
	ClipMediaFailed     = "failed"

	ClipErrStageSubmitTimeout = "submit_timeout"
	ClipErrStageSubmitUnknown = "submit_unknown"
	ClipErrStageUpstream      = "upstream_error"
	ClipErrStagePollTimeout   = "poll_timeout"
	ClipErrStageMediaIngest   = "media_ingest_failed"

	TaskSunoSubmitClip  = "suno:submit_clip"
	TaskSunoPollClip    = "suno:poll_clip"
	TaskSunoMediaIngest = "suno:media_ingest"
	TaskSunoSweepClips  = "suno:sweep_clips"

	// How soon a clip is first asked about. How long it is asked for, and
	// everything else an operator may change, is the tuning's.
	sunoPollInitialDelay   = 5 * time.Second
	sunoSweepBatch         = 200
	sunoPresignTTL         = time.Hour
	sunoMediaDownloadLimit = 80 << 20 // 80 MiB
)

// ErrSunoClipNotFound is returned when a clip ID has no local record.
var ErrSunoClipNotFound = errors.New("suno clip not found")

// errSunoClipOwnerUnavailable says the account a clip was made on cannot be
// used just now. No other account stands in for it: Suno answers a clip it
// did not make with 404, which says nothing about the generation.
var errSunoClipOwnerUnavailable = errors.New("the account that owns the clip cannot be used")

// SunoClip is the domain model for a tracked asynchronous audio clip.
type SunoClip struct {
	ID                    uuid.UUID
	ClipID                string
	UpstreamClipID        string
	AccountID             uuid.UUID
	APIKeyID              uuid.UUID
	RequestID             string
	Operation             string
	UpstreamStatus        string
	MediaStatus           string
	ErrorStage            string
	ErrorMessage          string
	Title                 string
	Model                 string
	Style                 string
	Lyrics                string
	Description           string
	ClipType              string
	Duration              *float64
	SongURL               string
	UpstreamCreatedAt     string
	UpstreamAudioURL      string
	UpstreamCoverURL      string
	UpstreamCoverLargeURL string
	AudioObjectKey        string
	CoverObjectKey        string
	CoverLargeObjectKey   string
	CreditsUsed           int
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// EffectiveUpstreamClipID returns the Suno upstream clip ID, falling back to
// ClipID for legacy clips where gateway ID == upstream ID.
func (c *SunoClip) EffectiveUpstreamClipID() string {
	if c == nil {
		return ""
	}
	if strings.TrimSpace(c.UpstreamClipID) != "" {
		return c.UpstreamClipID
	}
	return c.ClipID
}

// IsUpstreamTerminal reports whether upstream_status has reached a final state.
func (c *SunoClip) IsUpstreamTerminal() bool {
	if c == nil {
		return false
	}
	return c.UpstreamStatus == ClipUpstreamComplete ||
		c.UpstreamStatus == ClipUpstreamError ||
		c.UpstreamStatus == ClipUpstreamUnknown
}

// ClientVisibleStatus gates "complete" until both upstream generation and S3
// media ingestion have finished.
func (c *SunoClip) ClientVisibleStatus() string {
	if c == nil {
		return ClipUpstreamSubmitted
	}
	switch c.UpstreamStatus {
	case ClipUpstreamComplete:
		if c.MediaStatus == ClipMediaReady {
			return ClipUpstreamComplete
		}
		if c.MediaStatus == ClipMediaFailed {
			return ClipUpstreamError
		}
		return ClipUpstreamStreaming
	case ClipUpstreamError:
		return ClipUpstreamError
	case ClipUpstreamUnknown:
		return ClipUpstreamError
	case ClipUpstreamStreaming, ClipUpstreamQueued, ClipUpstreamSubmitted:
		return c.UpstreamStatus
	default:
		return ClipUpstreamSubmitted
	}
}

// SunoClipUpstreamUpdate updates upstream polling fields under a terminal-state guard.
type SunoClipUpstreamUpdate struct {
	UpstreamStatus        string
	ErrorStage            *string
	ErrorMessage          *string
	Title                 *string
	Model                 *string
	Style                 *string
	Lyrics                *string
	Description           *string
	ClipType              *string
	Duration              *float64
	SongURL               *string
	UpstreamCreatedAt     *string
	UpstreamAudioURL      *string
	UpstreamCoverURL      *string
	UpstreamCoverLargeURL *string
	CreditsUsed           *int
}

// SunoClipMediaUpdate updates S3 media ingestion fields under a terminal-state guard.
type SunoClipMediaUpdate struct {
	MediaStatus         *string
	ErrorStage          *string
	ErrorMessage        *string
	AudioObjectKey      *string
	CoverObjectKey      *string
	CoverLargeObjectKey *string
}

// SunoClipRepo persists SunoClip state in Postgres with guarded transitions.
type SunoClipRepo interface {
	UpsertSubmitted(ctx context.Context, clip *SunoClip) error
	BindUpstream(ctx context.Context, clipID string, accountID uuid.UUID, upstreamClipID string) error
	GetByClipID(ctx context.Context, clipID string) (*SunoClip, error)
	// UpdateUpstream updates a non-terminal clip; returns applied=false if the
	// clip was already in a terminal upstream_status (complete/error/unknown).
	UpdateUpstream(ctx context.Context, clipID string, upd SunoClipUpstreamUpdate) (*SunoClip, bool, error)
	// UpdateMedia updates media ingestion progress; returns applied=false if
	// media_status is already ready.
	UpdateMedia(ctx context.Context, clipID string, upd SunoClipMediaUpdate) (*SunoClip, bool, error)
	// ListStale returns the clips still in the making that were last written
	// to before the given time, the oldest first, up to limit.
	ListStale(ctx context.Context, before time.Time, limit int) ([]*SunoClip, error)
}

// SunoSubmitClipPayload is the Asynq payload for TaskSunoSubmitClip.
type SunoSubmitClipPayload struct {
	RequestID       string           `json:"request_id"`
	ClipIDs         []string         `json:"clip_ids"`
	APIKeyID        uuid.UUID        `json:"api_key_id"`
	APIKeyName      string           `json:"api_key_name"`
	GroupID         *uuid.UUID       `json:"group_id,omitempty"`
	Route           SunoGatewayRoute `json:"route"`
	Method          string           `json:"method"`
	Path            string           `json:"path"`
	RawQuery        string           `json:"raw_query,omitempty"`
	ContentType     string           `json:"content_type"`
	Body            []byte           `json:"body"`
	StartedAt       time.Time        `json:"started_at"`
	Attempt         int              `json:"attempt"`
	DeadlineAt      time.Time        `json:"deadline_at"`
	ReservedCredits int64            `json:"reserved_credits,omitempty"`
	BillingMode     string           `json:"billing_mode,omitempty"`
	QuotaReserved   bool             `json:"quota_reserved,omitempty"`
}

// SunoPollClipPayload is the Asynq payload for TaskSunoPollClip.
type SunoPollClipPayload struct {
	ClipID     string    `json:"clip_id"`
	Attempt    int       `json:"attempt"`
	DeadlineAt time.Time `json:"deadline_at"`
}

// SunoMediaIngestPayload is the Asynq payload for TaskSunoMediaIngest.
type SunoMediaIngestPayload struct {
	ClipID     string    `json:"clip_id"`
	Attempt    int       `json:"attempt"`
	DeadlineAt time.Time `json:"deadline_at"`
}

// SunoClipQueue enqueues asynchronous clip submission, polling, and media ingestion tasks.
type SunoClipQueue interface {
	EnqueueSubmit(ctx context.Context, payload SunoSubmitClipPayload, delay time.Duration) error
	EnqueuePoll(ctx context.Context, payload SunoPollClipPayload, delay time.Duration) error
	EnqueueMediaIngest(ctx context.Context, payload SunoMediaIngestPayload, delay time.Duration) error
}

// SunoClipMediaFetcher is an optional interface that a SunoDriver may implement
// when media download requires driver-specific transport/TLS fingerprinting or
// decryption (e.g. Studio mango/rights).
type SunoClipMediaFetcher interface {
	FetchClipAudio(ctx context.Context, req SunoUpstreamRequest, clipID, audioURL string) (data []byte, contentType string, err error)
	FetchMedia(ctx context.Context, req SunoUpstreamRequest, mediaURL string) (data []byte, contentType string, err error)
}

// ClipEventType enumerates state transitions published to ClipObservers.
type ClipEventType string

const (
	ClipEventSubmitted         ClipEventType = "clip.submitted"
	ClipEventUpstreamCompleted ClipEventType = "clip.upstream_completed"
	ClipEventUpstreamFailed    ClipEventType = "clip.upstream_failed"
	ClipEventPollTimedOut      ClipEventType = "clip.poll_timed_out"
	ClipEventSubmitUnknown     ClipEventType = "clip.submit_unknown"
	ClipEventMediaReady        ClipEventType = "clip.media_ready"
	ClipEventMediaFailed       ClipEventType = "clip.media_failed"
)

// ClipEvent carries a clip state transition to registered observers.
type ClipEvent struct {
	Type          ClipEventType
	Clip          *SunoClip
	RefundCredits int
}

// ClipObserver decouples clip state-machine transitions from side effects
// (enqueueing media_ingest, usage log updates, metrics, future webhooks).
type ClipObserver interface {
	OnClipEvent(ctx context.Context, ev ClipEvent)
}

// SunoClipPipelineUsecase orchestrates the two-stage async clip pipeline
// (poll_clip -> media_ingest) and local-read clip/download responses.
type SunoClipPipelineUsecase struct {
	clips     SunoClipRepo
	queue     SunoClipQueue
	store     ObjectStore
	accounts  SunoAccountRepo
	tokens    SunoTokenProvider
	proxies   SunoProxyResolver
	drivers   map[string]SunoDriver
	observers []ClipObserver
	httpGet   func(ctx context.Context, rawURL string) ([]byte, string, error)
	tuning    SunoTuning
	now       func() time.Time
}

// NewSunoClipPipelineUsecase constructs the async clip pipeline with built-in
// observers (media_ingest enqueue on upstream completion).
func NewSunoClipPipelineUsecase(
	clips SunoClipRepo,
	queue SunoClipQueue,
	store ObjectStore,
	accounts SunoAccountRepo,
	tokens SunoTokenProvider,
	proxies SunoProxyResolver,
	drivers []SunoDriver,
) *SunoClipPipelineUsecase {
	dm := make(map[string]SunoDriver, len(drivers))
	for _, d := range drivers {
		if d != nil {
			dm[d.AuthType()] = d
		}
	}
	uc := &SunoClipPipelineUsecase{
		clips:    clips,
		queue:    queue,
		store:    store,
		accounts: accounts,
		tokens:   tokens,
		proxies:  proxies,
		drivers:  dm,
		httpGet:  defaultHTTPDownload,
		tuning:   DefaultSunoTuning(),
		now:      func() time.Time { return time.Now().UTC() },
	}
	uc.AddObserver(&mediaIngestObserver{uc: uc})
	return uc
}

// AddObserver registers an additional observer for clip lifecycle transitions.
func (uc *SunoClipPipelineUsecase) AddObserver(o ClipObserver) {
	if o != nil {
		uc.observers = append(uc.observers, o)
	}
}

// UseTuning sets what an operator may change about the pipeline: how long
// a submission, a poll and an ingest may go on, and when a clip is stale.
func (uc *SunoClipPipelineUsecase) UseTuning(t SunoTuning) {
	if tuned, ok := t.applied(); ok {
		uc.tuning = tuned
	}
}

func (uc *SunoClipPipelineUsecase) emit(ctx context.Context, typ ClipEventType, clip *SunoClip) {
	uc.emitEvent(ctx, ClipEvent{Type: typ, Clip: clip})
}

func (uc *SunoClipPipelineUsecase) emitWithRefund(ctx context.Context, typ ClipEventType, clip *SunoClip, refundCredits int) {
	uc.emitEvent(ctx, ClipEvent{Type: typ, Clip: clip, RefundCredits: refundCredits})
}

func (uc *SunoClipPipelineUsecase) emitEvent(ctx context.Context, ev ClipEvent) {
	if ev.Clip == nil {
		return
	}
	for _, o := range uc.observers {
		o.OnClipEvent(ctx, ev)
	}
}

// mediaIngestObserver queues the ingest of a clip Suno has finished. It
// reads the pipeline's clock and tuning when that happens: either may be
// set after the pipeline is built.
type mediaIngestObserver struct {
	uc *SunoClipPipelineUsecase
}

func (o *mediaIngestObserver) OnClipEvent(ctx context.Context, ev ClipEvent) {
	uc := o.uc
	if ev.Type != ClipEventUpstreamCompleted || ev.Clip == nil || uc.queue == nil {
		return
	}
	payload := SunoMediaIngestPayload{
		ClipID:     ev.Clip.ClipID,
		Attempt:    1,
		DeadlineAt: uc.now().Add(uc.tuning.IngestTimeout),
	}
	if err := uc.queue.EnqueueMediaIngest(ctx, payload, 0); err != nil {
		log.Warn("enqueue media_ingest failed", "clip_id", ev.Clip.ClipID, "err", err)
	}
}

// UsageStatusOnceEveryClipEnded says whether a request still marked as
// running is over, every one of its clips having ended, and with what
// status: failed if any of them failed, else successful. It is given each
// clip's status as the client sees it.
func UsageStatusOnceEveryClipEnded(status string, clipStatuses []string) (string, bool) {
	if status != UsageStatusRunning || len(clipStatuses) == 0 {
		return "", false
	}
	out := UsageStatusSuccess
	for _, s := range clipStatuses {
		switch s {
		case ClipUpstreamError:
			out = UsageStatusFailed
		case ClipUpstreamComplete:
		default:
			return "", false
		}
	}
	return out, true
}

type usageLogClipObserver struct {
	logs SunoUsageLogRepo
	keys SunoAPIKeyRepo
}

// NewUsageLogClipObserver returns a ClipObserver that keeps suno_usage_logs
// clip metadata (title, duration, final status), model, and refunded credits in
// sync as async clips progress through polling and media ingestion.
func NewUsageLogClipObserver(logs SunoUsageLogRepo, keys SunoAPIKeyRepo) ClipObserver {
	if logs == nil {
		return nil
	}
	return &usageLogClipObserver{logs: logs, keys: keys}
}

func (o *usageLogClipObserver) OnClipEvent(ctx context.Context, ev ClipEvent) {
	if o == nil || o.logs == nil || ev.Clip == nil || strings.TrimSpace(ev.Clip.RequestID) == "" {
		return
	}
	switch ev.Type {
	case ClipEventUpstreamCompleted,
		ClipEventMediaReady,
		ClipEventUpstreamFailed,
		ClipEventPollTimedOut,
		ClipEventSubmitUnknown,
		ClipEventMediaFailed:
	default:
		return
	}
	var durPtr *int
	if ev.Clip.Duration != nil && *ev.Clip.Duration > 0 {
		sec := int(*ev.Clip.Duration + 0.5)
		durPtr = &sec
	}
	clip := SunoUsageClip{
		ID:           ev.Clip.ClipID,
		Title:        ev.Clip.Title,
		DurationSec:  durPtr,
		Status:       ev.Clip.ClientVisibleStatus(),
		ErrorStage:   ev.Clip.ErrorStage,
		ErrorMessage: ev.Clip.ErrorMessage,
	}
	creditDelta := 0
	if ev.Type == ClipEventUpstreamFailed && ev.RefundCredits > 0 {
		creditDelta = -ev.RefundCredits
	}
	if err := o.logs.SyncClipByRequestID(ctx, ev.Clip.RequestID, clip, ev.Clip.Model, creditDelta); err != nil {
		log.Warn("sync usage log clip failed", "request_id", ev.Clip.RequestID, "clip_id", ev.Clip.ClipID, "err", err)
	}
	if creditDelta < 0 && o.keys != nil && ev.Clip.APIKeyID != uuid.Nil {
		if err := o.keys.AdjustUsage(ctx, ev.Clip.APIKeyID, 0, 0, -1, int64(creditDelta), time.Now()); err != nil {
			log.Warn("refund api key credits on upstream failure failed", "request_id", ev.Clip.RequestID, "clip_id", ev.Clip.ClipID, "err", err)
		}
	}
}

// CanSubmitAsync reports whether the pipeline has a queue for async submission.
func (uc *SunoClipPipelineUsecase) CanSubmitAsync() bool {
	return uc != nil && uc.queue != nil
}

// CreatePendingSubmit persists a locally-allocated clip before upstream submission.
func (uc *SunoClipPipelineUsecase) CreatePendingSubmit(ctx context.Context, clip *SunoClip) error {
	if clip == nil || strings.TrimSpace(clip.ClipID) == "" {
		return nil
	}
	if clip.UpstreamStatus == "" {
		clip.UpstreamStatus = ClipUpstreamSubmitted
	}
	if clip.MediaStatus == "" {
		clip.MediaStatus = ClipMediaPending
	}
	return uc.clips.UpsertSubmitted(ctx, clip)
}

// EnqueueSubmit schedules an async upstream submission task.
func (uc *SunoClipPipelineUsecase) EnqueueSubmit(ctx context.Context, payload SunoSubmitClipPayload, delay time.Duration) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueueSubmit(ctx, payload, delay)
}

// BindUpstreamAndPoll links a local clip_id to its Suno upstream_clip_id and
// starts polling.
func (uc *SunoClipPipelineUsecase) BindUpstreamAndPoll(ctx context.Context, clipID string, accountID uuid.UUID, upstreamClipID string, creditsUsed int) error {
	if err := uc.clips.BindUpstream(ctx, clipID, accountID, upstreamClipID); err != nil {
		return err
	}
	if creditsUsed > 0 {
		c := creditsUsed
		_, _, _ = uc.clips.UpdateUpstream(ctx, clipID, SunoClipUpstreamUpdate{
			UpstreamStatus: ClipUpstreamSubmitted,
			CreditsUsed:    &c,
		})
	}
	return uc.firstPoll(ctx, clipID)
}

// firstPoll schedules a clip's first check.
func (uc *SunoClipPipelineUsecase) firstPoll(ctx context.Context, clipID string) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueuePoll(ctx, SunoPollClipPayload{
		ClipID:     clipID,
		Attempt:    1,
		DeadlineAt: uc.now().Add(uc.tuning.PollTimeout),
	}, sunoPollInitialDelay)
}

// MarkSubmitFailed transitions a pending clip to terminal error when async submission fails.
func (uc *SunoClipPipelineUsecase) MarkSubmitFailed(ctx context.Context, clipID, stage, msg string) {
	if stage == "" {
		stage = ClipErrStageUpstream
	}
	zero := 0
	updated, applied, err := uc.clips.UpdateUpstream(ctx, clipID, SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamError,
		ErrorStage:     &stage,
		ErrorMessage:   &msg,
		CreditsUsed:    &zero,
	})
	if err == nil && applied && updated != nil {
		uc.emit(ctx, ClipEventUpstreamFailed, updated)
	}
}

// MarkSubmitUnknown records a clip Suno accepted but of which the gateway
// could not take note. Whether it was made is not known: the generation is
// neither claimed nor dismissed, and nothing is refunded.
func (uc *SunoClipPipelineUsecase) MarkSubmitUnknown(ctx context.Context, clipID string, cause error) {
	stage := ClipErrStageSubmitUnknown
	msg := "Suno accepted the generation, but the gateway could not record its clip"
	if cause != nil {
		msg += ": " + cause.Error()
	}
	updated, applied, err := uc.clips.UpdateUpstream(ctx, clipID, SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamUnknown,
		ErrorStage:     &stage,
		ErrorMessage:   &msg,
	})
	if err != nil {
		log.Warn("mark clip submit_unknown failed", "clip_id", clipID, "err", err)
		return
	}
	if applied {
		uc.emit(ctx, ClipEventSubmitUnknown, updated)
	}
}

// TrackSubmitted persists a newly submitted clip and enqueues its initial poll.
func (uc *SunoClipPipelineUsecase) TrackSubmitted(ctx context.Context, clip *SunoClip) error {
	if clip == nil || strings.TrimSpace(clip.ClipID) == "" {
		return nil
	}
	if clip.UpstreamStatus == "" {
		clip.UpstreamStatus = ClipUpstreamSubmitted
	}
	if clip.MediaStatus == "" {
		clip.MediaStatus = ClipMediaPending
	}
	if err := uc.clips.UpsertSubmitted(ctx, clip); err != nil {
		return err
	}
	uc.emit(ctx, ClipEventSubmitted, clip)
	return uc.firstPoll(ctx, clip.ClipID)
}

// GetClip loads a locally tracked clip by its Suno clip_id.
func (uc *SunoClipPipelineUsecase) GetClip(ctx context.Context, clipID string) (*SunoClip, error) {
	return uc.clips.GetByClipID(ctx, clipID)
}

// PollClip executes one non-blocking poll step against the upstream Suno driver.
// In-progress states return nil and schedule the next delayed check. So does
// anything that may pass: the owning account being unusable, a 429, a 5xx, a
// network fault. The clip is asked about again until its deadline, and only
// then is it given up as unknown. An error is returned only for what this
// delivery cannot get past, a storage fault mostly, and Asynq tries it again.
func (uc *SunoClipPipelineUsecase) PollClip(ctx context.Context, payload SunoPollClipPayload) error {
	clip, err := uc.clips.GetByClipID(ctx, payload.ClipID)
	if errors.Is(err, ErrSunoClipNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if clip.IsUpstreamTerminal() {
		return nil
	}
	if uc.pastDeadline(payload.DeadlineAt) {
		uc.MarkPollTimedOut(ctx, clip.ClipID, gaveUp("polling", clip.ErrorMessage))
		return nil
	}

	// Only the account that made the clip can read it.
	acc, drv, err := uc.resolvePollAccount(ctx, clip.AccountID)
	if err != nil && !errors.Is(err, errSunoClipOwnerUnavailable) {
		return err
	}
	var resp *SunoUpstreamResponse
	if err == nil {
		if resp, err = uc.fetchUpstreamClip(ctx, drv, acc, clip.EffectiveUpstreamClipID()); err == nil {
			// From its own account, a 404 is an answer like a 2xx is. The
			// rest may pass.
			if resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound) {
				err = fmt.Errorf("suno poll status %d", resp.StatusCode)
			}
		}
	}
	if err != nil {
		return uc.waitForPoll(ctx, clip, payload, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		stage := ClipErrStageUpstream
		msg := "clip not found upstream"
		zero := 0
		updated, applied, uerr := uc.clips.UpdateUpstream(ctx, clip.ClipID, SunoClipUpstreamUpdate{
			UpstreamStatus: ClipUpstreamError,
			ErrorStage:     &stage,
			ErrorMessage:   &msg,
			CreditsUsed:    &zero,
		})
		if uerr != nil {
			return uerr
		}
		if applied {
			uc.emitWithRefund(ctx, ClipEventUpstreamFailed, updated, clip.CreditsUsed)
		}
		return nil
	}

	parsed, err := parsePolledClip(resp.Body)
	if err != nil {
		// A 2xx that does not read as a clip is not what Suno says about it.
		return uc.waitForPoll(ctx, clip, payload, err)
	}

	upd := SunoClipUpstreamUpdate{
		UpstreamStatus: normalizePolledStatus(parsed.Status),
	}
	if parsed.Title != "" {
		t := parsed.Title
		upd.Title = &t
	}
	if parsed.CreatedAt != "" {
		ca := parsed.CreatedAt
		upd.UpstreamCreatedAt = &ca
	}
	if parsed.SongURL != "" {
		su := parsed.SongURL
		upd.SongURL = &su
	}
	if parsed.AudioURL != "" {
		au := parsed.AudioURL
		upd.UpstreamAudioURL = &au
	}
	if parsed.CoverImageURL != "" {
		cu := parsed.CoverImageURL
		upd.UpstreamCoverURL = &cu
	}
	if parsed.CoverImageLargeURL != "" {
		clu := parsed.CoverImageLargeURL
		upd.UpstreamCoverLargeURL = &clu
	}
	if parsed.Metadata != nil {
		if parsed.Metadata.Model != nil && *parsed.Metadata.Model != "" {
			upd.Model = parsed.Metadata.Model
		}
		if parsed.Metadata.Style != nil && *parsed.Metadata.Style != "" {
			upd.Style = parsed.Metadata.Style
		}
		if parsed.Metadata.Lyrics != nil && *parsed.Metadata.Lyrics != "" {
			upd.Lyrics = parsed.Metadata.Lyrics
		}
		if parsed.Metadata.Description != nil && *parsed.Metadata.Description != "" {
			upd.Description = parsed.Metadata.Description
		}
		if parsed.Metadata.Type != nil && *parsed.Metadata.Type != "" {
			upd.ClipType = parsed.Metadata.Type
		}
		if parsed.Metadata.Duration != nil {
			upd.Duration = parsed.Metadata.Duration
		}
	}

	// Suno answered: what an earlier wait was for is no longer worth
	// keeping. A failure says its own.
	if upd.UpstreamStatus != ClipUpstreamError {
		answered := ""
		upd.ErrorMessage = &answered
	}

	switch upd.UpstreamStatus {
	case ClipUpstreamError:
		stage := ClipErrStageUpstream
		msg := parsed.Error
		if msg == "" {
			msg = "upstream generation failed"
		}
		zero := 0
		upd.ErrorStage = &stage
		upd.ErrorMessage = &msg
		upd.CreditsUsed = &zero
		updated, applied, uerr := uc.clips.UpdateUpstream(ctx, clip.ClipID, upd)
		if uerr != nil {
			return uerr
		}
		if applied {
			uc.emitWithRefund(ctx, ClipEventUpstreamFailed, updated, clip.CreditsUsed)
		}
		return nil

	case ClipUpstreamComplete:
		cost := clip.CreditsUsed
		if cost <= 0 {
			cost = EstimateClipCredits(clip.Operation, clip.Model)
		}
		upd.CreditsUsed = &cost
		updated, applied, uerr := uc.clips.UpdateUpstream(ctx, clip.ClipID, upd)
		if uerr != nil {
			return uerr
		}
		if applied {
			uc.emit(ctx, ClipEventUpstreamCompleted, updated)
		}
		return nil

	default:
		// Business in-progress: update metadata and schedule next delayed poll.
		if _, _, uerr := uc.clips.UpdateUpstream(ctx, clip.ClipID, upd); uerr != nil {
			return uerr
		}
		return uc.nextPoll(ctx, clip.ClipID, payload, ComputePollBackoff(payload.Attempt+1))
	}
}

// gaveUp says that a clip was given up at its deadline, and what its last
// try was stopped by when that was kept.
func gaveUp(what, lastTry string) string {
	const limit = 512
	if len(lastTry) > limit {
		lastTry = lastTry[:limit]
	}
	if lastTry == "" {
		return what + " exceeded max retry duration"
	}
	return what + " exceeded max retry duration; the last try: " + lastTry
}

func (uc *SunoClipPipelineUsecase) pastDeadline(deadline time.Time) bool {
	return !deadline.IsZero() && uc.now().After(deadline)
}

// waitForPoll asks about the clip again later, the deadline permitting. What
// it is waiting for is kept with the clip, to be said if it is given up.
func (uc *SunoClipPipelineUsecase) waitForPoll(ctx context.Context, clip *SunoClip, payload SunoPollClipPayload, cause error) error {
	waitingFor := cause.Error()
	_, _, _ = uc.clips.UpdateUpstream(ctx, clip.ClipID, SunoClipUpstreamUpdate{
		UpstreamStatus: clip.UpstreamStatus,
		ErrorMessage:   &waitingFor,
	})
	if err := uc.nextPoll(ctx, clip.ClipID, payload, ComputePollBackoff(payload.Attempt+1)); err != nil {
		// The check could not be scheduled: this delivery is tried again.
		return cause
	}
	return nil
}

// nextPoll schedules the check that follows, no later than the deadline. A
// poll that came without one is given the usual maximum: none runs forever.
func (uc *SunoClipPipelineUsecase) nextPoll(ctx context.Context, clipID string, payload SunoPollClipPayload, delay time.Duration) error {
	if uc.queue == nil {
		return nil
	}
	deadline := payload.DeadlineAt
	if deadline.IsZero() {
		deadline = uc.now().Add(uc.tuning.PollTimeout)
	}
	return uc.queue.EnqueuePoll(ctx, SunoPollClipPayload{
		ClipID:     clipID,
		Attempt:    payload.Attempt + 1,
		DeadlineAt: deadline,
	}, uc.withinDeadline(deadline, delay))
}

// withinDeadline cuts a wait short so that it ends no later than the
// deadline, but never to nothing.
func (uc *SunoClipPipelineUsecase) withinDeadline(deadline time.Time, delay time.Duration) time.Duration {
	if rest := deadline.Sub(uc.now()); rest < delay {
		return max(rest, time.Second)
	}
	return delay
}

// MarkPollTimedOut converges a clip whose polling exceeded max retry duration
// into upstream_status=unknown (never misrepresenting timeout as upstream error).
func (uc *SunoClipPipelineUsecase) MarkPollTimedOut(ctx context.Context, clipID, reason string) {
	stage := ClipErrStagePollTimeout
	msg := reason
	updated, applied, err := uc.clips.UpdateUpstream(ctx, clipID, SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamUnknown,
		ErrorStage:     &stage,
		ErrorMessage:   &msg,
	})
	if err != nil {
		log.Warn("mark clip poll_timeout failed", "clip_id", clipID, "err", err)
		return
	}
	if applied {
		uc.emit(ctx, ClipEventPollTimedOut, updated)
	}
}

// IngestTestAudio downloads (and decrypts via SunoClipMediaFetcher if needed)
// a completed test clip's audio, uploads it to object storage, and returns a
// playable presigned URL.
func (uc *SunoClipPipelineUsecase) IngestTestAudio(ctx context.Context, accountID uuid.UUID, clipID, upstreamAudioURL string) (string, error) {
	if uc == nil || uc.store == nil || strings.TrimSpace(upstreamAudioURL) == "" {
		return "", nil
	}
	audioBytes, ct, err := uc.downloadAudio(ctx, &SunoClip{
		ClipID:           clipID,
		UpstreamClipID:   clipID,
		AccountID:        accountID,
		UpstreamAudioURL: upstreamAudioURL,
	})
	if err != nil {
		return "", err
	}
	if ct == "" {
		ct = "audio/mpeg"
	}
	objKey := "clips/test/" + strings.TrimSpace(clipID) + "/audio.mp3"
	if _, err := uc.store.Put(ctx, objKey, bytes.NewReader(audioBytes), int64(len(audioBytes)), ct); err != nil {
		return "", err
	}
	return uc.store.PresignGet(ctx, objKey, sunoPresignTTL, "")
}

// IngestMedia idempotently downloads/decrypts audio and cover art into ObjectStore
// using deterministic keys so retries skip already-ingested assets. A failure
// asks for another try after a while, the deadline permitting: the deadline
// is where the media is given up, with the generation still on record as
// complete.
func (uc *SunoClipPipelineUsecase) IngestMedia(ctx context.Context, payload SunoMediaIngestPayload) error {
	clip, err := uc.clips.GetByClipID(ctx, payload.ClipID)
	if errors.Is(err, ErrSunoClipNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if clip.MediaStatus == ClipMediaReady {
		return nil
	}
	if uc.pastDeadline(payload.DeadlineAt) {
		uc.MarkMediaIngestFailed(ctx, clip.ClipID, gaveUp("media ingest", clip.ErrorMessage))
		return nil
	}

	processing := ClipMediaProcessing
	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{MediaStatus: &processing})

	// 1. Audio asset (deterministic key; skip if already uploaded on a prior retry).
	if clip.AudioObjectKey == "" && uc.store != nil {
		if clip.UpstreamAudioURL == "" {
			// Nothing would ever make this clip playable here: saying so
			// beats a download that answers "processing" for good.
			uc.MarkMediaIngestFailed(ctx, clip.ClipID, "upstream reported the clip complete without an audio file")
			return nil
		}
		audioBytes, ct, err := uc.downloadAudio(ctx, clip)
		if err != nil {
			return uc.waitForIngest(ctx, clip, payload, fmt.Errorf("download clip audio: %w", err))
		}
		if ct == "" {
			ct = "audio/mpeg"
		}
		key := ClipAudioObjectKeyForContentType(clip.ClipID, ct)
		if _, err := uc.store.Put(ctx, key, bytes.NewReader(audioBytes), int64(len(audioBytes)), ct); err != nil {
			return uc.waitForIngest(ctx, clip, payload, fmt.Errorf("upload clip audio to object store: %w", err))
		}
		clip.AudioObjectKey = key
		_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{AudioObjectKey: &key})
	}

	// 2. Cover art (deterministic keys; skip if already uploaded).
	if clip.CoverObjectKey == "" && clip.UpstreamCoverURL != "" && uc.store != nil {
		if data, ct, derr := uc.downloadMedia(ctx, clip, clip.UpstreamCoverURL); derr == nil && len(data) > 0 {
			if ct == "" {
				ct = "image/jpeg"
			}
			key := ClipCoverObjectKey(clip.ClipID)
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), ct); perr == nil {
				clip.CoverObjectKey = key
				_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{CoverObjectKey: &key})
			}
		}
	}
	if clip.CoverLargeObjectKey == "" && clip.UpstreamCoverLargeURL != "" && uc.store != nil {
		if data, ct, derr := uc.downloadMedia(ctx, clip, clip.UpstreamCoverLargeURL); derr == nil && len(data) > 0 {
			if ct == "" {
				ct = "image/jpeg"
			}
			key := ClipCoverLargeObjectKey(clip.ClipID)
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), ct); perr == nil {
				clip.CoverLargeObjectKey = key
				_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{CoverLargeObjectKey: &key})
			}
		}
	}

	ready := ClipMediaReady
	empty := ""
	updated, applied, err := uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
		MediaStatus:  &ready,
		ErrorStage:   &empty,
		ErrorMessage: &empty,
	})
	if err != nil {
		return err
	}
	if applied {
		uc.emit(ctx, ClipEventMediaReady, updated)
	}
	return nil
}

// waitForIngest asks for another try after a while. Without a deadline there
// is nothing to wait for, and the error is left to Asynq's own retries.
func (uc *SunoClipPipelineUsecase) waitForIngest(ctx context.Context, clip *SunoClip, payload SunoMediaIngestPayload, cause error) error {
	if payload.DeadlineAt.IsZero() {
		return cause
	}
	waitingFor := cause.Error()
	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{ErrorMessage: &waitingFor})
	if uc.queue != nil && uc.queue.EnqueueMediaIngest(ctx, SunoMediaIngestPayload{
		ClipID:     clip.ClipID,
		Attempt:    payload.Attempt + 1,
		DeadlineAt: payload.DeadlineAt,
	}, uc.withinDeadline(payload.DeadlineAt, ComputeIngestBackoff(payload.Attempt+1))) == nil {
		return nil
	}
	// The try could not be scheduled: this one is tried again.
	return cause
}

// SunoClipSweep is what one sweep of the clips in the making found and did.
type SunoClipSweep struct {
	// Repolled are asked about again: nothing was waiting for Suno's answer.
	Repolled int
	// Reingesting have their media tried again.
	Reingesting int
	// GivenUp are submissions that were never recorded. Whether Suno made
	// them is unknown, and what their keys reserved for them is left for
	// someone to settle.
	GivenUp int
}

// SweepStale goes over the clips that are still being made and that nothing
// has written to for a while, which means nothing is waiting for them: a
// task was lost, or spent its retries on a storage fault. Each gets back
// what it was waiting for, a poll or a try at its media, under the deadline
// it still has. A submission that was never recorded in its time is given
// up as unknown.
func (uc *SunoClipPipelineUsecase) SweepStale(ctx context.Context) (SunoClipSweep, error) {
	now := uc.now()
	stale, err := uc.clips.ListStale(ctx, now.Add(-uc.tuning.StaleAfter), sunoSweepBatch)
	if err != nil {
		return SunoClipSweep{}, err
	}
	var res SunoClipSweep
	for _, clip := range stale {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// A clip is asked about for as long after the time its submission
		// had as the tuning gives each.
		pollDeadline := clip.CreatedAt.Add(uc.tuning.SubmitTimeout + uc.tuning.PollTimeout)
		switch {
		case clip.UpstreamClipID == "" && clip.AccountID == uuid.Nil:
			// Suno's answer was never recorded, and the time a submission
			// has is up.
			if now.Before(clip.CreatedAt.Add(uc.tuning.SubmitTimeout + uc.tuning.StaleAfter)) {
				continue
			}
			uc.giveUpUnrecorded(ctx, clip)
			res.GivenUp++
		case clip.UpstreamStatus == ClipUpstreamComplete:
			if uc.queue == nil {
				continue
			}
			payload := SunoMediaIngestPayload{
				ClipID: clip.ClipID, Attempt: sweepAttempt(now), DeadlineAt: clip.UpdatedAt.Add(uc.tuning.IngestTimeout),
			}
			if uerr := uc.queue.EnqueueMediaIngest(ctx, payload, 0); uerr == nil {
				res.Reingesting++
				uc.noteAskedAgain(ctx, clip, true)
			}
		default:
			if uc.queue == nil {
				continue
			}
			payload := SunoPollClipPayload{ClipID: clip.ClipID, Attempt: sweepAttempt(now), DeadlineAt: pollDeadline}
			if uerr := uc.queue.EnqueuePoll(ctx, payload, 0); uerr == nil {
				res.Repolled++
				uc.noteAskedAgain(ctx, clip, false)
			}
		}
	}
	return res, nil
}

// noteAskedAgain says on the clip why it is waiting. The write also counts
// as progress, so that the next sweep does not ask for it again at once.
func (uc *SunoClipPipelineUsecase) noteAskedAgain(ctx context.Context, clip *SunoClip, media bool) {
	what := "Suno's answer"
	if media {
		what = "the clip's media"
	}
	waitingFor := "asked about again: nothing was waiting for " + what
	if media {
		_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{ErrorMessage: &waitingFor})
		return
	}
	_, _, _ = uc.clips.UpdateUpstream(ctx, clip.ClipID, SunoClipUpstreamUpdate{
		UpstreamStatus: clip.UpstreamStatus,
		ErrorMessage:   &waitingFor,
	})
}

// giveUpUnrecorded closes a clip whose submission left no trace. Nothing is
// said about Suno, and nothing is given back: what the key reserved is only
// known to the task that was lost, so it is left on record to be settled.
func (uc *SunoClipPipelineUsecase) giveUpUnrecorded(ctx context.Context, clip *SunoClip) {
	stage := ClipErrStageSubmitTimeout
	msg := "the submission was not recorded within its deadline; whether Suno made the clip is unknown"
	updated, applied, err := uc.clips.UpdateUpstream(ctx, clip.ClipID, SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamUnknown,
		ErrorStage:     &stage,
		ErrorMessage:   &msg,
	})
	if err != nil {
		log.Warn("suno sweep could not give a clip up", "clip_id", clip.ClipID, "err", err)
		return
	}
	if !applied {
		return
	}
	log.Error("suno clip submission was never recorded", "clip_id", clip.ClipID,
		"request_id", clip.RequestID, "api_key_id", clip.APIKeyID,
		"err", "what the key reserved for it was not given back")
	uc.emit(ctx, ClipEventSubmitUnknown, updated)
}

// sweepAttempt numbers a task the sweep puts in. It is the minute, so that
// two sweeps in one minute ask for the same task, which is delivered once,
// and no sweep's task shares an ID with the clip's own attempts.
func sweepAttempt(now time.Time) int {
	return int(now.Unix() / 60)
}

// MarkMediaIngestFailed records media ingestion failure while preserving
// upstream_status=complete so external billing never mistakes it for generation failure.
func (uc *SunoClipPipelineUsecase) MarkMediaIngestFailed(ctx context.Context, clipID, reason string) {
	failed := ClipMediaFailed
	stage := ClipErrStageMediaIngest
	msg := reason
	updated, applied, err := uc.clips.UpdateMedia(ctx, clipID, SunoClipMediaUpdate{
		MediaStatus:  &failed,
		ErrorStage:   &stage,
		ErrorMessage: &msg,
	})
	if err != nil {
		log.Warn("mark clip media_ingest_failed failed", "clip_id", clipID, "err", err)
		return
	}
	if applied {
		uc.emit(ctx, ClipEventMediaFailed, updated)
	}
}

// BuildClientClipResponse constructs the /v0/ GET /v0/audio/{id} response from
// local DB state and locally minted ObjectStore presigned URLs.
func (uc *SunoClipPipelineUsecase) BuildClientClipResponse(ctx context.Context, clip *SunoClip) *V0AudioClipResponse {
	resp := &V0AudioClipResponse{
		ID:        clip.ClipID,
		Title:     clip.Title,
		Status:    clip.ClientVisibleStatus(),
		CreatedAt: clip.UpstreamCreatedAt,
	}
	if resp.CreatedAt == "" {
		resp.CreatedAt = clip.CreatedAt.UTC().Format(time.RFC3339)
	}
	if clip.SongURL != "" {
		su := clip.SongURL
		resp.SongURL = &su
	}
	if clip.CoverObjectKey != "" && uc.store != nil {
		if u, err := uc.store.PresignGet(ctx, clip.CoverObjectKey, sunoPresignTTL, ""); err == nil {
			resp.CoverImageURL = &u
		}
	} else if clip.UpstreamCoverURL != "" {
		cu := clip.UpstreamCoverURL
		resp.CoverImageURL = &cu
	}
	if clip.CoverLargeObjectKey != "" && uc.store != nil {
		if u, err := uc.store.PresignGet(ctx, clip.CoverLargeObjectKey, sunoPresignTTL, ""); err == nil {
			resp.CoverImageLargeURL = &u
		}
	} else if clip.UpstreamCoverLargeURL != "" {
		clu := clip.UpstreamCoverLargeURL
		resp.CoverImageLargeURL = &clu
	}
	if resp.Status == ClipUpstreamError && clip.ErrorMessage != "" {
		em := clip.ErrorMessage
		resp.Error = &em
	}

	meta := &V0AudioMetadata{Duration: clip.Duration}
	if clip.Description != "" {
		v := clip.Description
		meta.Description = &v
	}
	if clip.Lyrics != "" {
		v := clip.Lyrics
		meta.Lyrics = &v
	}
	if clip.Model != "" {
		v := clip.Model
		meta.Model = &v
	}
	if clip.Style != "" {
		v := clip.Style
		meta.Style = &v
	}
	if clip.ClipType != "" {
		v := clip.ClipType
		meta.Type = &v
	}
	resp.Metadata = meta
	return resp
}

// BuildLocalDownloadResponse mints a local ObjectStore presigned URL for a
// ready clip so POST /v0/audio/{id}/download never blocks on upstream.
func (uc *SunoClipPipelineUsecase) BuildLocalDownloadResponse(ctx context.Context, clip *SunoClip, format string) (*V0AudioDownloadResponse, bool, error) {
	if clip == nil || clip.AudioObjectKey == "" || uc.store == nil {
		return nil, false, nil
	}
	if format == "" {
		format = "mp3"
	}
	filename := sanitizeFilename(clip.Title, clip.ClipID) + "." + format
	u, err := uc.store.PresignGet(ctx, clip.AudioObjectKey, sunoPresignTTL, filename)
	if err != nil {
		return nil, false, err
	}
	expiresAt := uc.now().Add(sunoPresignTTL).UTC().Format(time.RFC3339)
	return &V0AudioDownloadResponse{
		Status:    "ok",
		Format:    format,
		URL:       &u,
		ExpiresAt: &expiresAt,
	}, true, nil
}

// downloadAudio fetches a clip's audio the way its driver says. A driver that
// fetches media itself is always obeyed: Suno's v6 audio is encrypted, and a
// plain download of it would store ciphertext as if it were the song.
func (uc *SunoClipPipelineUsecase) downloadAudio(ctx context.Context, clip *SunoClip) ([]byte, string, error) {
	acc, drv, err := uc.resolvePollAccount(ctx, clip.AccountID)
	if err != nil {
		return nil, "", err
	}
	fetcher, ok := drv.(SunoClipMediaFetcher)
	if !ok {
		return uc.httpGet(ctx, clip.UpstreamAudioURL)
	}
	token, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, "", err
	}
	if freshAcc == nil {
		freshAcc = acc
	}
	var proxyURL *url.URL
	if freshAcc.ProxyID != nil && uc.proxies != nil {
		proxyURL, err = uc.proxies.ResolveProxyURL(ctx, freshAcc.ProxyID)
		if err != nil {
			return nil, "", err
		}
	}
	return fetcher.FetchClipAudio(ctx, SunoUpstreamRequest{
		ProxyURL:    proxyURL,
		AccessToken: token,
		Account:     freshAcc,
	}, clip.EffectiveUpstreamClipID(), clip.UpstreamAudioURL)
}

// downloadMedia fetches a public asset such as cover art. Its owning account
// is asked for the driver, the proxy and the TLS fingerprint; when it cannot
// be used the asset is still fetched plainly, for it needs no account.
func (uc *SunoClipPipelineUsecase) downloadMedia(ctx context.Context, clip *SunoClip, rawURL string) ([]byte, string, error) {
	if acc, drv, err := uc.resolvePollAccount(ctx, clip.AccountID); err == nil && drv != nil {
		if fetcher, ok := drv.(SunoClipMediaFetcher); ok {
			var proxyURL *url.URL
			if acc.ProxyID != nil && uc.proxies != nil {
				proxyURL, err = uc.proxies.ResolveProxyURL(ctx, acc.ProxyID)
				if err != nil {
					return nil, "", err
				}
			}
			return fetcher.FetchMedia(ctx, SunoUpstreamRequest{
				ProxyURL: proxyURL,
				Account:  acc,
			}, rawURL)
		}
	}
	return uc.httpGet(ctx, rawURL)
}

// resolvePollAccount finds the account a clip was made on and its driver.
// Nothing stands in for that account: its clips are its own.
func (uc *SunoClipPipelineUsecase) resolvePollAccount(ctx context.Context, accountID uuid.UUID) (*SunoAccount, SunoDriver, error) {
	acc, err := uc.accounts.Get(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrSunoAccountNotFound) {
			return nil, nil, fmt.Errorf("%w: the account was removed", errSunoClipOwnerUnavailable)
		}
		return nil, nil, err
	}
	if acc.Status != SunoAccountStatusActive {
		return nil, nil, fmt.Errorf("%w: the account is %s", errSunoClipOwnerUnavailable, acc.Status)
	}
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return nil, nil, fmt.Errorf("%w: no driver of it can read clips", errSunoClipOwnerUnavailable)
	}
	return acc, drv, nil
}

func (uc *SunoClipPipelineUsecase) fetchUpstreamClip(ctx context.Context, drv SunoDriver, acc *SunoAccount, clipID string) (*SunoUpstreamResponse, error) {
	token, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, err
	}
	if freshAcc == nil {
		freshAcc = acc
	}
	var proxyURL *url.URL
	if freshAcc.ProxyID != nil && uc.proxies != nil {
		proxyURL, err = uc.proxies.ResolveProxyURL(ctx, freshAcc.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	req := SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/" + url.PathEscape(clipID),
		ProxyURL:    proxyURL,
		AccessToken: token,
		Account:     freshAcc,
	}
	resp, err := drv.Forward(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if freshTok, refreshedAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil && freshTok != "" {
			req.AccessToken = freshTok
			req.Account = refreshedAcc
			return drv.Forward(ctx, req)
		}
	}
	return resp, nil
}

type polledClipPayload struct {
	ID                 string           `json:"id"`
	Title              string           `json:"title"`
	Status             string           `json:"status"`
	CreatedAt          string           `json:"created_at"`
	SongURL            string           `json:"song_url"`
	AudioURL           string           `json:"audio_url"`
	CoverImageURL      string           `json:"cover_image_url"`
	CoverImageLargeURL string           `json:"cover_image_large_url"`
	Error              string           `json:"error"`
	Metadata           *V0AudioMetadata `json:"metadata"`
}

func parsePolledClip(body []byte) (*polledClipPayload, error) {
	var out polledClipPayload
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode polled clip: %w", err)
	}
	return &out, nil
}

func normalizePolledStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "complete", "completed":
		return ClipUpstreamComplete
	case "error", "failed":
		return ClipUpstreamError
	case "streaming":
		return ClipUpstreamStreaming
	case "queued":
		return ClipUpstreamQueued
	default:
		return ClipUpstreamSubmitted
	}
}

// ComputePollBackoff returns a stepped backoff with ±15% jitter for poll_clip.
func ComputePollBackoff(attempt int) time.Duration {
	var base time.Duration
	switch {
	case attempt <= 2:
		base = 5 * time.Second
	case attempt <= 5:
		base = 8 * time.Second
	case attempt <= 10:
		base = 10 * time.Second
	default:
		base = 15 * time.Second
	}
	jitterRange := float64(base) * 0.15
	offset := (rand.Float64()*2 - 1) * jitterRange
	return base + time.Duration(offset)
}

// ComputeIngestBackoff returns the wait before the next try at ingesting a
// clip's media. Each try is a download and an upload, so it is sparser than
// a poll.
func ComputeIngestBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 2:
		return 15 * time.Second
	case attempt <= 4:
		return 30 * time.Second
	default:
		return time.Minute
	}
}

// Deterministic S3 object keys for idempotent retries.
func ClipAudioObjectKey(clipID string) string { return "clips/" + clipID + "/audio.mp3" }
func ClipAudioObjectKeyForContentType(clipID, contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.Contains(ct, "audio/mp4"), strings.Contains(ct, "audio/m4a"):
		return "clips/" + clipID + "/audio.m4a"
	case strings.Contains(ct, "audio/ogg"):
		return "clips/" + clipID + "/audio.ogg"
	case strings.Contains(ct, "audio/wav"), strings.Contains(ct, "audio/x-wav"):
		return "clips/" + clipID + "/audio.wav"
	default:
		return ClipAudioObjectKey(clipID)
	}
}
func ClipCoverObjectKey(clipID string) string      { return "clips/" + clipID + "/cover.jpg" }
func ClipCoverLargeObjectKey(clipID string) string { return "clips/" + clipID + "/cover_large.jpg" }

// EstimateClipCredits returns Suno's deterministic per-clip credit cost.
func EstimateClipCredits(operation, _ string) int {
	switch operation {
	case "generate", "cover", "extend":
		return 5
	case "sounds":
		return 1
	case "speech":
		return 5
	case "stems":
		return 10
	case "midi":
		return 10
	default:
		return 0
	}
}

func sanitizeFilename(title, fallback string) string {
	s := strings.TrimSpace(title)
	if s == "" {
		s = fallback
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		default:
			return r
		}
	}, s)
	if s == "" {
		return "audio"
	}
	return s
}

func defaultHTTPDownload(ctx context.Context, rawURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("download http %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, sunoMediaDownloadLimit))
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}

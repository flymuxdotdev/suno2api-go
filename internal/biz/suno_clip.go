package biz

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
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

	TaskSunoSubmitClip     = "suno:submit_clip"
	TaskSunoPollClip       = "suno:poll_clip"
	TaskSunoPollRemoteTask = "suno:poll_remote_task"
	TaskSunoMediaIngest    = "suno:media_ingest"
	TaskSunoSweepClips     = "suno:sweep_clips"
	TaskSunoMIDI           = "suno:midi"
	TaskSunoExportWAV      = "suno:export_wav"
	TaskSunoExportMP3      = "suno:export_mp3"
	TaskSunoCompatLyrics   = "suno:compat_lyrics"

	// How soon a clip is first asked about. How long it is asked for, and
	// everything else an operator may change, is the tuning's.
	sunoPollInitialDelay = 5 * time.Second
	sunoSweepBatch       = 200
	sunoPresignTTL       = time.Hour
)

// ErrSunoClipNotFound is returned when a clip ID has no local record.
var ErrSunoClipNotFound = errors.New("suno clip not found")

// ErrSunoUnsupportedFormat is returned when a client requests an unsupported
// download audio format (such as wav when only compressed audio is stored).
var ErrSunoUnsupportedFormat = errors.New("unsupported audio download format")

// errSunoClipOwnerUnavailable says the account a clip was made on cannot be
// used just now. No other account stands in for it: Suno answers a clip it
// did not make with 404, which says nothing about the generation.
var errSunoClipOwnerUnavailable = errors.New("the account that owns the clip cannot be used")

// SunoClip is the domain model for a tracked asynchronous audio clip.
type SunoClip struct {
	ID                    uuid.UUID
	ClipID                string
	TaskID                *uuid.UUID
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
	ShadowClipID          string
	CreditsUsed           int
	CreatedAt             time.Time
	UpdatedAt             time.Time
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
	Title               *string
	AudioObjectKey      *string
	CoverObjectKey      *string
	CoverLargeObjectKey *string
	// AllowFromFailed permits updating a clip out of terminal media_status=failed
	// during an explicit re-ingest.
	AllowFromFailed bool
}

// SunoClipRepo persists SunoClip state in Postgres with guarded transitions.
type SunoClipRepo interface {
	UpsertSubmitted(ctx context.Context, clip *SunoClip) error
	GetByClipID(ctx context.Context, clipID string) (*SunoClip, error)
	// ListByTaskID returns all clips created by a generation task, oldest first.
	ListByTaskID(ctx context.Context, taskID uuid.UUID) ([]*SunoClip, error)
	// UpdateUpstream updates a non-terminal clip; returns applied=false if the
	// clip was already in a terminal upstream_status (complete/error/unknown).
	UpdateUpstream(ctx context.Context, clipID string, upd SunoClipUpstreamUpdate) (*SunoClip, bool, error)
	// UpdateMedia updates media ingestion progress; returns applied=false if
	// media_status is already terminal (ready, or failed unless AllowFromFailed).
	UpdateMedia(ctx context.Context, clipID string, upd SunoClipMediaUpdate) (*SunoClip, bool, error)
	// ListStale returns the clips still in the making that were last written
	// to before the given time, the oldest first, up to limit.
	ListStale(ctx context.Context, before time.Time, limit int) ([]*SunoClip, error)
	// SetShadowClipID records the migrated paid-account clip ID for source
	// clipID so subsequent owner-only operations (stems/midi/voices/from-audio)
	// reuse it without repeating Upload or Cover.
	SetShadowClipID(ctx context.Context, clipID, shadowClipID string) error
}

// SunoSubmitClipPayload is the Asynq payload for TaskSunoSubmitClip.
type SunoSubmitClipPayload struct {
	RequestID   string           `json:"request_id"`
	TaskID      uuid.UUID        `json:"task_id"`
	APIKeyID    uuid.UUID        `json:"api_key_id"`
	APIKeyName  string           `json:"api_key_name"`
	GroupID     *uuid.UUID       `json:"group_id,omitempty"`
	Route       SunoGatewayRoute `json:"route"`
	Method      string           `json:"method"`
	Path        string           `json:"path"`
	RawQuery    string           `json:"raw_query,omitempty"`
	ContentType string           `json:"content_type"`
	Body        []byte           `json:"body"`
	StartedAt   time.Time        `json:"started_at"`
	Attempt     int              `json:"attempt"`
	DeadlineAt  time.Time        `json:"deadline_at"`
	// AccountFailures counts cumulative ScopeAccount failures across deliveries
	// so FailoverAttempts bounds cross-round retries as well as single-round
	// failovers (pure cooldown waits with zero candidates do not increment it).
	AccountFailures int `json:"account_failures,omitempty"`
	// GatewayFailures counts consecutive gateway-local requeues (storage_error,
	// storage_unavailable, captcha_solve_failed, etc.) so persistent local
	// faults fail fast instead of looping until DeadlineAt.
	GatewayFailures int `json:"gateway_failures,omitempty"`
	// WaitAccountID records the specific account whose affinity wait queue
	// currently tracks this task (when waiting on a single owning account).
	WaitAccountID *uuid.UUID `json:"wait_account_id,omitempty"`
}

// SunoPollClipPayload is the Asynq payload for TaskSunoPollClip.
type SunoPollClipPayload struct {
	ClipID       string    `json:"clip_id"`
	Attempt      int       `json:"attempt"`
	DeadlineAt   time.Time `json:"deadline_at"`
	FinalAttempt bool      `json:"final_attempt,omitempty"`
}

// SunoPollRemoteTaskPayload is the Asynq payload for TaskSunoPollRemoteTask,
// which polls GET /v0/tasks/{upstream_task_id} on the owning v0 account until
// remote clips materialize or the remote task terminates.
type SunoPollRemoteTaskPayload struct {
	TaskID         uuid.UUID `json:"task_id"`
	AccountID      uuid.UUID `json:"account_id"`
	UpstreamTaskID string    `json:"upstream_task_id"`
	RequestID      string    `json:"request_id"`
	APIKeyID       uuid.UUID `json:"api_key_id"`
	Operation      string    `json:"operation"`
	Model          string    `json:"model"`
	StemMode       string    `json:"stem_mode,omitempty"`
	StemName       string    `json:"stem_name,omitempty"`
	SourceAudioID  string    `json:"source_audio_id,omitempty"`
	MaxMode        bool      `json:"max_mode,omitempty"`
	FreeCredits    bool      `json:"free_credits,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	Attempt        int       `json:"attempt"`
	DeadlineAt     time.Time `json:"deadline_at"`
	FinalAttempt   bool      `json:"final_attempt,omitempty"`
}

// SunoMediaIngestPayload is the Asynq payload for TaskSunoMediaIngest.
type SunoMediaIngestPayload struct {
	ClipID       string    `json:"clip_id"`
	Attempt      int       `json:"attempt"`
	DeadlineAt   time.Time `json:"deadline_at"`
	FinalAttempt bool      `json:"final_attempt,omitempty"`
	Reingest     bool      `json:"reingest,omitempty"`
	// CoverAttempt counts only the tries spent waiting for cover art, so
	// that tries spent on the audio do not use up the cover's.
	CoverAttempt int `json:"cover_attempt,omitempty"`
}

// SunoMIDIPayload is the Asynq payload for TaskSunoMIDI.
type SunoMIDIPayload struct {
	RequestID      string     `json:"request_id"`
	TaskID         uuid.UUID  `json:"task_id"`
	ClipID         string     `json:"clip_id"`
	TargetClip     string     `json:"target_clip_id,omitempty"`
	UpstreamTaskID string     `json:"upstream_task_id,omitempty"`
	AccountID      uuid.UUID  `json:"account_id"`
	GroupID        *uuid.UUID `json:"group_id,omitempty"`
	APIKeyID       uuid.UUID  `json:"api_key_id"`
	APIKeyName     string     `json:"api_key_name"`
	StartedAt      time.Time  `json:"started_at"`
	Attempt        int        `json:"attempt"`
	DeadlineAt     time.Time  `json:"deadline_at"`
	// SlotHeld tracks whether this MIDI task already holds a per-account
	// concurrency slot in Redis so subsequent poll attempts do not re-acquire it.
	SlotHeld bool `json:"slot_held,omitempty"`
}

// SunoExportWAVPayload is the Asynq payload for TaskSunoExportWAV.
type SunoExportWAVPayload struct {
	ClipID  string     `json:"clip_id"`
	GroupID *uuid.UUID `json:"group_id,omitempty"`
}

// SunoExportMP3Payload is the Asynq payload for TaskSunoExportMP3.
type SunoExportMP3Payload struct {
	ClipID  string     `json:"clip_id"`
	GroupID *uuid.UUID `json:"group_id,omitempty"`
}

// SunoCompatLyricsPayload is the Asynq payload for TaskSunoCompatLyrics.
type SunoCompatLyricsPayload struct {
	RequestID  string     `json:"request_id"`
	TaskID     uuid.UUID  `json:"task_id"`
	APIKeyID   uuid.UUID  `json:"api_key_id"`
	APIKeyName string     `json:"api_key_name"`
	GroupID    *uuid.UUID `json:"group_id,omitempty"`
	Body       []byte     `json:"body"`
	ClientIP   string     `json:"client_ip,omitempty"`
	UserAgent  string     `json:"user_agent,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
}

// SunoClipQueue enqueues asynchronous clip submission, polling, MIDI transcription, WAV export, compat lyrics, and media ingestion tasks.
type SunoClipQueue interface {
	EnqueueSubmit(ctx context.Context, payload SunoSubmitClipPayload, delay time.Duration) error
	EnqueuePoll(ctx context.Context, payload SunoPollClipPayload, delay time.Duration) error
	EnqueuePollRemoteTask(ctx context.Context, payload SunoPollRemoteTaskPayload, delay time.Duration) error
	EnqueueMediaIngest(ctx context.Context, payload SunoMediaIngestPayload, delay time.Duration) error
	EnqueueMIDI(ctx context.Context, payload SunoMIDIPayload, delay time.Duration) error
	EnqueueExportWAV(ctx context.Context, payload SunoExportWAVPayload) error
	EnqueueExportMP3(ctx context.Context, payload SunoExportMP3Payload) error
	EnqueueCompatLyrics(ctx context.Context, payload SunoCompatLyricsPayload) error
	EnqueueMIDIUpload(ctx context.Context, payload SunoMIDIUploadPayload, delay time.Duration) error
}

// SunoMIDITranscriptionResult is returned by SunoMIDIDriver.TranscribeMIDI.
type SunoMIDITranscriptionResult struct {
	Status         string               // "processing" | "ok" | "failed"
	Message        string               // optional error/status note
	UpstreamTaskID string               // optional remote /v0 task_id for v0 upstream polling
	ObjectKey      string               // ObjectStore key for .mid when Status == "ok"
	NotesObjectKey string               // ObjectStore key for notes.json when Status == "ok"
	Instruments    []SunoMIDIInstrument // tracks when Status == "ok"
}

// SunoMIDIDriver is implemented by upstream drivers that support MIDI transcription.
type SunoMIDIDriver interface {
	TranscribeMIDI(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error)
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

// SunoClipPipelineUsecase orchestrates async generation tasks, the two-stage
// clip pipeline (poll_clip -> media_ingest), and local-read task/clip/download responses.
type SunoClipPipelineUsecase struct {
	clips        SunoClipRepo
	tasks        SunoTaskRepo
	queue        SunoClipQueue
	store        ObjectStore
	accounts     SunoAccountRepo
	state        SunoAccountStateRepo
	resources    SunoResourceRepo
	logs         SunoUsageLogRepo
	keyRepo      SunoAPIKeyRepo
	tokens       SunoTokenProvider
	proxies      SunoProxyResolver
	drivers      map[string]SunoDriver
	observers    []ClipObserver
	tuning       SunoTuning
	tuningSource SunoTuningSource
	now          func() time.Time
	midiNotes    *midiNotesCache
}

const (
	midiNotesMaxBytes        = 16 << 20 // 16 MiB per notes.json artifact
	midiNotesCacheMaxEntries = 64
	midiNotesCacheMaxBytes   = 32 << 20 // 32 MiB total decoded/raw budget
)

type midiNotesCacheEntry struct {
	key   string
	notes [][]SunoMIDINote
	bytes int
}

// midiNotesCache is a bounded in-memory LRU cache of immutable MIDI note tracks
// keyed by taskID + notesObjectKey so repeated GET /v0/tasks/{id} polls do not
// re-read and re-parse notes.json from ObjectStore.
type midiNotesCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	curBytes   int
	order      *list.List
	items      map[string]*list.Element
}

func newMIDINotesCache(maxEntries, maxBytes int) *midiNotesCache {
	return &midiNotesCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		order:      list.New(),
		items:      make(map[string]*list.Element, maxEntries),
	}
}

func (c *midiNotesCache) get(key string) ([][]SunoMIDINote, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*midiNotesCacheEntry).notes, true
}

func (c *midiNotesCache) set(key string, notes [][]SunoMIDINote, size int) {
	if c == nil || size <= 0 || size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		entry := el.Value.(*midiNotesCacheEntry)
		c.curBytes -= entry.bytes
		entry.notes = notes
		entry.bytes = size
		c.curBytes += size
		c.order.MoveToFront(el)
	} else {
		el := c.order.PushFront(&midiNotesCacheEntry{key: key, notes: notes, bytes: size})
		c.items[key] = el
		c.curBytes += size
	}
	for len(c.items) > c.maxEntries || c.curBytes > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		ev := back.Value.(*midiNotesCacheEntry)
		c.order.Remove(back)
		delete(c.items, ev.key)
		c.curBytes -= ev.bytes
	}
}

// NewSunoClipPipelineUsecase constructs the async clip pipeline with built-in
// observers (media_ingest enqueue on upstream completion and task status sync).
func NewSunoClipPipelineUsecase(
	clips SunoClipRepo,
	tasks SunoTaskRepo,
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
		clips:     clips,
		tasks:     tasks,
		queue:     queue,
		store:     store,
		accounts:  accounts,
		tokens:    tokens,
		proxies:   proxies,
		drivers:   dm,
		tuning:    DefaultSunoTuning(),
		now:       func() time.Time { return time.Now().UTC() },
		midiNotes: newMIDINotesCache(midiNotesCacheMaxEntries, midiNotesCacheMaxBytes),
	}
	uc.AddObserver(&mediaIngestObserver{uc: uc})
	if tasks != nil && clips != nil {
		uc.AddObserver(&taskSyncClipObserver{tasks: tasks, clips: clips})
	}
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

// UseTuningSource attaches a live SunoTuningSource read on each operation.
func (uc *SunoClipPipelineUsecase) UseTuningSource(src SunoTuningSource) {
	uc.tuningSource = src
}

func (uc *SunoClipPipelineUsecase) currentTuning(ctx context.Context) SunoTuning {
	if uc.tuningSource != nil {
		return uc.tuningSource.Current(ctx)
	}
	return uc.tuning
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
		DeadlineAt: uc.now().Add(uc.currentTuning(ctx).IngestTimeout),
	}
	if err := uc.queue.EnqueueMediaIngest(ctx, payload, 0); err != nil {
		log.Warn("enqueue media_ingest failed", "clip_id", ev.Clip.ClipID, "err", err)
	}
}

// UsageStatusOnceEveryClipEnded says whether a request still marked as
// running is over, every one of its clips having ended, and with what
// status: successful if at least one clip completed, else failed (matching
// taskSyncClipObserver). It is given each clip's status as the client sees it.
func UsageStatusOnceEveryClipEnded(status string, clipStatuses []string) (string, bool) {
	if status != UsageStatusRunning || len(clipStatuses) == 0 {
		return "", false
	}
	completeCount := 0
	for _, s := range clipStatuses {
		switch s {
		case ClipUpstreamComplete:
			completeCount++
		case ClipUpstreamError:
		default:
			return "", false
		}
	}
	if completeCount > 0 {
		return UsageStatusSuccess, true
	}
	return UsageStatusFailed, true
}

type taskGivenUpObserver interface {
	onTaskGivenUp(ctx context.Context, task *SunoTask, errStage, errMsg string)
}

type usageLogClipObserver struct {
	logs SunoUsageLogRepo
}

// NewUsageLogClipObserver returns a ClipObserver that keeps suno_usage_logs
// clip metadata (title, duration, final status), model, and the upstream
// credits Suno gives back on a failure in sync as async clips progress
// through polling and media ingestion.
func NewUsageLogClipObserver(logs SunoUsageLogRepo) ClipObserver {
	if logs == nil {
		return nil
	}
	return &usageLogClipObserver{logs: logs}
}

func (o *usageLogClipObserver) onTaskGivenUp(ctx context.Context, task *SunoTask, errStage, errMsg string) {
	if o == nil || o.logs == nil || task == nil || strings.TrimSpace(task.RequestID) == "" {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	status := UsageStatusFailed
	errType := UsageErrUpstreamError
	msg := trimErr(errMsg)
	if errStage != "" && !strings.Contains(msg, errStage) {
		if msg == "" {
			msg = errStage
		} else {
			msg = errStage + ": " + msg
		}
	}
	zero := 0
	if err := o.logs.UpdateByRequestID(sctx, task.RequestID, SunoUsageLogUpdate{
		Status:       &status,
		ErrorType:    &errType,
		ErrorMessage: &msg,
		Credits:      &zero,
	}); err != nil {
		log.Warn("close usage log for given-up task failed", "request_id", task.RequestID, "task_id", task.ID, "err", err)
	}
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
}

type taskSyncClipObserver struct {
	tasks SunoTaskRepo
	clips SunoClipRepo
}

func (o *taskSyncClipObserver) OnClipEvent(ctx context.Context, ev ClipEvent) {
	if o == nil || o.tasks == nil || o.clips == nil || ev.Clip == nil || ev.Clip.TaskID == nil {
		return
	}
	// Aggregate strictly by upstream_status so media_status=failed never locks
	// suno_tasks into terminal error before media re-ingest can succeed.
	// BuildClientTaskResponse still gates client-visible status on media_status.
	switch ev.Type {
	case ClipEventUpstreamCompleted, ClipEventMediaReady, ClipEventUpstreamFailed, ClipEventPollTimedOut, ClipEventSubmitUnknown:
	default:
		return
	}
	taskID := *ev.Clip.TaskID
	clips, err := o.clips.ListByTaskID(ctx, taskID)
	if err != nil || len(clips) == 0 {
		return
	}
	var (
		completeCount int
		errorCount    int
		unknownCount  int
		creditsUsed   int
		firstErrStage string
		firstErrMsg   string
	)
	for _, c := range clips {
		switch c.UpstreamStatus {
		case ClipUpstreamComplete:
			completeCount++
			creditsUsed += c.CreditsUsed
		case ClipUpstreamError:
			errorCount++
			if firstErrMsg == "" && c.ErrorMessage != "" {
				firstErrMsg = c.ErrorMessage
				firstErrStage = c.ErrorStage
			}
		case ClipUpstreamUnknown:
			errorCount++
			unknownCount++
			if firstErrMsg == "" && c.ErrorMessage != "" {
				firstErrMsg = c.ErrorMessage
				firstErrStage = c.ErrorStage
			}
		default:
			return
		}
	}
	if completeCount+errorCount != len(clips) {
		return
	}
	upd := SunoTaskUpdate{CreditsUsed: &creditsUsed}
	preserveSubmitUnknown := false
	curTask, gerr := o.tasks.Get(ctx, taskID)
	if gerr != nil && !errors.Is(gerr, ErrSunoTaskNotFound) {
		// Never overwrite ErrorStage on a transient task read failure, which
		// could erase a partial-tracking submit_unknown marker and let a
		// subsequent observer release an active upstream concurrency lease.
		log.Warn("suno task sync deferred: task lookup failed", "task_id", taskID, "err", gerr)
		return
	}
	if curTask != nil && isUnsyncedRemoteTask(curTask) {
		// Remote /v0 task has not finished syncing all clips yet; do not settle prematurely.
		return
	}
	if curTask != nil && curTask.ErrorStage == ClipErrStageSubmitUnknown {
		preserveSubmitUnknown = true
	}
	switch {
	case completeCount > 0:
		upd.Status = ClipUpstreamComplete
	case unknownCount == len(clips):
		upd.Status = ClipUpstreamUnknown
		if firstErrStage != "" && !preserveSubmitUnknown {
			upd.ErrorStage = &firstErrStage
		}
		if firstErrMsg != "" {
			upd.ErrorMessage = &firstErrMsg
		}
	default:
		upd.Status = ClipUpstreamError
		if firstErrStage != "" && !preserveSubmitUnknown {
			upd.ErrorStage = &firstErrStage
		}
		if firstErrMsg != "" {
			upd.ErrorMessage = &firstErrMsg
		}
	}
	_, _, _ = o.tasks.UpdateStatus(ctx, taskID, upd)
}

// UseState attaches the shared Redis account state repo so sweep reconciliation
// can inspect and release orphaned per-account generation slots.
func (uc *SunoClipPipelineUsecase) UseState(state SunoAccountStateRepo) {
	uc.state = state
}

// UseRemoteTaskDeps attaches resource affinity, usage log, and API key repos
// so PollRemoteTask registers remote clip ownership and settles logs cleanly.
func (uc *SunoClipPipelineUsecase) UseRemoteTaskDeps(resources SunoResourceRepo, logs SunoUsageLogRepo, keyRepo SunoAPIKeyRepo) {
	uc.resources = resources
	uc.logs = logs
	uc.keyRepo = keyRepo
}

type accountSlotReleaseObserver struct {
	clips SunoClipRepo
	tasks SunoTaskRepo
	state SunoAccountStateRepo
}

// NewAccountSlotReleaseObserver releases an account's Redis generation slot
// once every clip of a task reaches an upstream terminal status (complete,
// error, or poll_timeout/unknown) or when the stale-clip sweep gives up a task.
// Tasks whose tracking is incomplete (ErrorStage == submit_unknown) keep their
// lease until TTL or sweep reconciliation so untracked upstream clips cannot
// cause premature over-admission.
func NewAccountSlotReleaseObserver(clips SunoClipRepo, tasks SunoTaskRepo, state SunoAccountStateRepo) ClipObserver {
	return &accountSlotReleaseObserver{clips: clips, tasks: tasks, state: state}
}

func (o *accountSlotReleaseObserver) OnClipEvent(ctx context.Context, ev ClipEvent) {
	if o == nil || o.clips == nil || o.state == nil || ev.Clip == nil || ev.Clip.TaskID == nil || ev.Clip.AccountID == uuid.Nil {
		return
	}
	switch ev.Type {
	case ClipEventUpstreamCompleted, ClipEventMediaReady, ClipEventMediaFailed, ClipEventUpstreamFailed, ClipEventPollTimedOut, ClipEventSubmitUnknown:
	default:
		return
	}
	taskID := *ev.Clip.TaskID
	if o.tasks != nil {
		task, err := o.tasks.Get(ctx, taskID)
		if err != nil && !errors.Is(err, ErrSunoTaskNotFound) {
			// Defer release on transient DB error; sweep reconciliation will retry safely.
			log.Warn("suno slot release deferred: task lookup failed", "task_id", taskID, "err", err)
			return
		}
		if task != nil && isUnsyncedRemoteTask(task) {
			// Remote v0 task has not finished syncing all clips yet: keep slot held until sync completes or task fails.
			return
		}
	}
	clips, err := o.clips.ListByTaskID(ctx, taskID)
	if err != nil || len(clips) == 0 {
		return
	}
	for _, c := range clips {
		if c == nil || !c.IsUpstreamTerminal() {
			return
		}
	}
	if err := o.state.ReleaseAccountSlot(ctx, ev.Clip.AccountID, taskID.String()); err != nil {
		log.Warn("suno release account slot failed", "account_id", ev.Clip.AccountID, "task_id", taskID, "err", err)
	}
}

func (o *accountSlotReleaseObserver) onTaskGivenUp(ctx context.Context, task *SunoTask, errStage, _ string) {
	if o == nil || o.state == nil || task == nil {
		return
	}
	taskID := task.ID.String()
	_ = o.state.LeavePoolWait(ctx, PoolWaitKeyDefault, taskID)
	if task.AccountID != nil && *task.AccountID != uuid.Nil {
		_ = o.state.LeaveAccountWait(ctx, *task.AccountID, taskID)
		if err := o.state.ReleaseAccountSlot(ctx, *task.AccountID, taskID); err != nil {
			log.Warn("suno release account slot on sweep give-up failed", "account_id", *task.AccountID, "task_id", task.ID, "err", err)
		}
	}
}

func (uc *SunoClipPipelineUsecase) reconcileClipSlot(ctx context.Context, clip *SunoClip) {
	if clip == nil || !clip.IsUpstreamTerminal() {
		return
	}
	typ := ClipEventUpstreamCompleted
	switch clip.UpstreamStatus {
	case ClipUpstreamError:
		typ = ClipEventUpstreamFailed
	case ClipUpstreamUnknown:
		typ = ClipEventPollTimedOut
	}
	ev := ClipEvent{Type: typ, Clip: clip}
	for _, o := range uc.observers {
		if slotObs, ok := o.(*accountSlotReleaseObserver); ok {
			slotObs.OnClipEvent(ctx, ev)
		}
	}
}

// reconcileAccountSlots performs a bounded pass over active Redis account slots
// and releases any lease whose task is already missing or completely terminal
// in Postgres (handling crashes or transient Redis/Postgres errors on terminal
// clip events). Tasks marked submit_unknown keep their lease until TTL.
func (uc *SunoClipPipelineUsecase) reconcileAccountSlots(ctx context.Context) {
	if uc.state == nil || uc.accounts == nil || uc.tasks == nil {
		return
	}
	accounts, err := uc.accounts.List(ctx)
	if err != nil || len(accounts) == 0 {
		return
	}
	ids := make([]uuid.UUID, 0, len(accounts))
	for _, a := range accounts {
		if a != nil {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	// Rotate starting account per sweep minute so a busy unlimited account
	// cannot starve reconciliation of other accounts within sunoSweepBatch.
	start := int(uc.now().Unix()/60) % len(ids)
	ordered := make([]uuid.UUID, len(ids))
	copy(ordered, ids[start:])
	copy(ordered[len(ids)-start:], ids[:start])

	membersByAcc, err := uc.state.ListAccountSlotMembers(ctx, ordered, sunoSweepBatch)
	if err != nil {
		log.Warn("suno sweep list account slot members failed", "err", err)
		return
	}
	if len(membersByAcc) == 0 {
		return
	}
	checked := 0
	for _, accID := range ordered {
		for _, member := range membersByAcc[accID] {
			if checked >= sunoSweepBatch {
				return
			}
			taskID, perr := uuid.Parse(member)
			if perr != nil {
				// Non-UUID synthetic leases (e.g. test:<reqID>) manage their own defer release.
				continue
			}
			checked++
			task, terr := uc.tasks.Get(ctx, taskID)
			if errors.Is(terr, ErrSunoTaskNotFound) {
				_ = uc.state.ReleaseAccountSlot(ctx, accID, member)
				continue
			}
			if terr != nil || task == nil {
				continue
			}
			// If failover completed the task on a different account than accID,
			// release accID's stale slot immediately once the task is terminal.
			if task.Status == ClipUpstreamError || task.Status == ClipUpstreamUnknown ||
				(task.Operation == "midi" && task.IsTerminal()) {
				_ = uc.state.ReleaseAccountSlot(ctx, accID, member)
				continue
			}
			if task.AccountID != nil && *task.AccountID != uuid.Nil && *task.AccountID != accID {
				_ = uc.state.ReleaseAccountSlot(ctx, accID, member)
				continue
			}
			if uc.clips != nil {
				clips, cerr := uc.clips.ListByTaskID(ctx, taskID)
				if cerr != nil || len(clips) == 0 {
					continue
				}
				allTerminal := true
				for _, c := range clips {
					if c == nil || !c.IsUpstreamTerminal() {
						allTerminal = false
						break
					}
				}
				if allTerminal {
					_ = uc.state.ReleaseAccountSlot(ctx, accID, member)
				}
			}
		}
	}
}

// CanSubmitAsync reports whether the pipeline has a queue and task store for async submission.
func (uc *SunoClipPipelineUsecase) CanSubmitAsync() bool {
	return uc != nil && uc.queue != nil && uc.tasks != nil
}

// CreateTask persists a newly queued asynchronous generation task.
func (uc *SunoClipPipelineUsecase) CreateTask(ctx context.Context, task *SunoTask) error {
	if uc == nil || uc.tasks == nil || task == nil {
		return nil
	}
	if task.Status == "" {
		task.Status = ClipUpstreamSubmitted
	}
	return uc.tasks.Create(ctx, task)
}

// GetTask loads a tracked generation task by ID.
func (uc *SunoClipPipelineUsecase) GetTask(ctx context.Context, id uuid.UUID) (*SunoTask, error) {
	if uc == nil || uc.tasks == nil {
		return nil, ErrSunoTaskNotFound
	}
	return uc.tasks.Get(ctx, id)
}

// GetTaskWithClips loads a task and all clips produced by it.
func (uc *SunoClipPipelineUsecase) GetTaskWithClips(ctx context.Context, id uuid.UUID) (*SunoTask, []*SunoClip, error) {
	if uc == nil || uc.tasks == nil {
		return nil, nil, ErrSunoTaskNotFound
	}
	task, err := uc.tasks.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	var clips []*SunoClip
	if uc.clips != nil {
		clips, err = uc.clips.ListByTaskID(ctx, id)
		if err != nil {
			return nil, nil, err
		}
	}
	return task, clips, nil
}

// ListClipsByTaskID returns all clips persisted for a task ID.
func (uc *SunoClipPipelineUsecase) ListClipsByTaskID(ctx context.Context, taskID uuid.UUID) ([]*SunoClip, error) {
	if uc == nil || uc.clips == nil {
		return nil, nil
	}
	return uc.clips.ListByTaskID(ctx, taskID)
}

// MarkTaskSubmitted atomically records that Suno accepted the task.
func (uc *SunoClipPipelineUsecase) MarkTaskSubmitted(ctx context.Context, taskID, accountID uuid.UUID, creditsUsed int) (bool, error) {
	if uc == nil || uc.tasks == nil {
		return false, nil
	}
	_, applied, err := uc.tasks.MarkSubmitted(ctx, taskID, accountID, creditsUsed)
	return applied, err
}

// MarkTaskSubmittedRemote atomically records that a v0 upstream accepted the
// task and returned an upstream_task_id for same-account remote polling.
func (uc *SunoClipPipelineUsecase) MarkTaskSubmittedRemote(ctx context.Context, taskID, accountID uuid.UUID, upstreamTaskID string, creditsUsed int, remoteMeta *SunoTaskRemotePollMeta) (bool, error) {
	if uc == nil || uc.tasks == nil {
		return false, nil
	}
	_, applied, err := uc.tasks.MarkSubmittedRemote(ctx, taskID, accountID, upstreamTaskID, creditsUsed, remoteMeta)
	return applied, err
}

// EnqueuePollRemoteTask schedules a remote /v0/tasks/{id} poll step.
func (uc *SunoClipPipelineUsecase) EnqueuePollRemoteTask(ctx context.Context, payload SunoPollRemoteTaskPayload, delay time.Duration) error {
	if uc == nil || uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueuePollRemoteTask(ctx, payload, delay)
}

// MarkTaskFailed transitions an unsubmitted task (account_id IS NULL) to
// terminal error. Returns applied=false if the task was already submitted or
// terminal. An optional machine-readable errorCode is persisted in Result for
// GET /v0/tasks/{id}.
func (uc *SunoClipPipelineUsecase) MarkTaskFailed(ctx context.Context, taskID uuid.UUID, stage, msg string, errorCode ...string) (bool, error) {
	if uc == nil || uc.tasks == nil {
		return false, nil
	}
	if stage == "" {
		stage = ClipErrStageUpstream
	}
	safeMsg := sanitizeClientError(msg, "upstream generation failed")
	zero := 0
	upd := SunoTaskUpdate{
		Status:          ClipUpstreamError,
		ErrorStage:      &stage,
		ErrorMessage:    &safeMsg,
		CreditsUsed:     &zero,
		OnlyUnsubmitted: true,
	}
	if len(errorCode) > 0 && strings.TrimSpace(errorCode[0]) != "" {
		upd.Result = &SunoTaskResult{ErrorCode: strings.TrimSpace(errorCode[0])}
	}
	_, applied, err := uc.tasks.UpdateStatus(ctx, taskID, upd)
	return applied, err
}

// MarkUnsubmittedTaskUnknown transitions an unsubmitted task (account_id IS NULL)
// to terminal unknown (e.g. submit_timeout or empty upstream clip response).
func (uc *SunoClipPipelineUsecase) MarkUnsubmittedTaskUnknown(ctx context.Context, taskID uuid.UUID, stage, msg string, errorCode ...string) (bool, error) {
	if uc == nil || uc.tasks == nil {
		return false, nil
	}
	if stage == "" {
		stage = ClipErrStageSubmitUnknown
	}
	safeMsg := sanitizeClientError(msg, "submission outcome unknown")
	upd := SunoTaskUpdate{
		Status:          ClipUpstreamUnknown,
		ErrorStage:      &stage,
		ErrorMessage:    &safeMsg,
		OnlyUnsubmitted: true,
	}
	if len(errorCode) > 0 && strings.TrimSpace(errorCode[0]) != "" {
		upd.Result = &SunoTaskResult{ErrorCode: strings.TrimSpace(errorCode[0])}
	}
	_, applied, err := uc.tasks.UpdateStatus(ctx, taskID, upd)
	return applied, err
}

// MarkTaskSubmitUnknown records a task Suno already accepted (account_id may be
// set) whose clips could not be recorded: nothing is claimed or refunded.
func (uc *SunoClipPipelineUsecase) MarkTaskSubmitUnknown(ctx context.Context, taskID uuid.UUID, stage, msg string) (bool, error) {
	if uc == nil || uc.tasks == nil {
		return false, nil
	}
	if stage == "" {
		stage = ClipErrStageSubmitUnknown
	}
	safeMsg := sanitizeClientError(msg, "Suno accepted the generation, but the gateway could not record its clips")
	_, applied, err := uc.tasks.UpdateStatus(ctx, taskID, SunoTaskUpdate{
		Status:       ClipUpstreamUnknown,
		ErrorStage:   &stage,
		ErrorMessage: &safeMsg,
		Result:       &SunoTaskResult{ErrorCode: SunoCodeSubmitUnknown},
	})
	return applied, err
}

// UpdateTaskStatus updates a non-terminal task record.
func (uc *SunoClipPipelineUsecase) UpdateTaskStatus(ctx context.Context, taskID uuid.UUID, upd SunoTaskUpdate) (*SunoTask, bool, error) {
	if uc == nil || uc.tasks == nil {
		return nil, false, nil
	}
	return uc.tasks.UpdateStatus(ctx, taskID, upd)
}

// EnqueueSubmit schedules an async upstream submission task.
func (uc *SunoClipPipelineUsecase) EnqueueSubmit(ctx context.Context, payload SunoSubmitClipPayload, delay time.Duration) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueueSubmit(ctx, payload, delay)
}

// EnqueueMIDI schedules an async MIDI transcription polling task.
func (uc *SunoClipPipelineUsecase) EnqueueMIDI(ctx context.Context, payload SunoMIDIPayload, delay time.Duration) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueueMIDI(ctx, payload, delay)
}

// EnqueueMIDIUpload schedules a midi_upload task.
func (uc *SunoClipPipelineUsecase) EnqueueMIDIUpload(ctx context.Context, payload SunoMIDIUploadPayload, delay time.Duration) error {
	if uc.queue == nil {
		return errors.New("suno task queue is not configured")
	}
	return uc.queue.EnqueueMIDIUpload(ctx, payload, delay)
}

// EnqueueCompatLyrics schedules an async Suno-API compat lyrics task.
func (uc *SunoClipPipelineUsecase) EnqueueCompatLyrics(ctx context.Context, payload SunoCompatLyricsPayload) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueueCompatLyrics(ctx, payload)
}

// firstPoll schedules a clip's first check.
func (uc *SunoClipPipelineUsecase) firstPoll(ctx context.Context, clipID string) error {
	if uc.queue == nil {
		return nil
	}
	return uc.queue.EnqueuePoll(ctx, SunoPollClipPayload{
		ClipID:     clipID,
		Attempt:    1,
		DeadlineAt: uc.now().Add(uc.currentTuning(ctx).PollTimeout),
	}, sunoPollInitialDelay)
}

// PersistSubmitted persists a newly submitted clip and emits ClipEventSubmitted
// without yet enqueueing its initial poll. Callers that need to update
// suno_usage_logs before any poll worker can run use PersistSubmitted followed
// by EnqueueInitialPoll.
func (uc *SunoClipPipelineUsecase) PersistSubmitted(ctx context.Context, clip *SunoClip) error {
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
	return nil
}

// EnqueueInitialPoll schedules the first poll check for a persisted clip.
func (uc *SunoClipPipelineUsecase) EnqueueInitialPoll(ctx context.Context, clipID string) error {
	if strings.TrimSpace(clipID) == "" {
		return nil
	}
	return uc.firstPoll(ctx, clipID)
}

// TrackSubmitted persists a newly submitted clip and enqueues its initial poll.
func (uc *SunoClipPipelineUsecase) TrackSubmitted(ctx context.Context, clip *SunoClip) error {
	if clip == nil || strings.TrimSpace(clip.ClipID) == "" {
		return nil
	}
	if err := uc.PersistSubmitted(ctx, clip); err != nil {
		return err
	}
	return uc.firstPoll(ctx, clip.ClipID)
}

// GetClip loads a locally tracked clip by its Suno clip_id.
func (uc *SunoClipPipelineUsecase) GetClip(ctx context.Context, clipID string) (*SunoClip, error) {
	return uc.clips.GetByClipID(ctx, clipID)
}

func (uc *SunoClipPipelineUsecase) SetShadowClipID(ctx context.Context, clipID, shadowClipID string) error {
	if uc == nil || uc.clips == nil {
		return nil
	}
	return uc.clips.SetShadowClipID(ctx, clipID, shadowClipID)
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
		uc.reconcileClipSlot(ctx, clip)
		return nil
	}
	if uc.pastDeadline(payload.DeadlineAt) && !payload.FinalAttempt {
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
		if resp, err = uc.fetchUpstreamClip(ctx, drv, acc, clip.ClipID); err == nil {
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
	applyPolledMetadata(&upd, parsed.Metadata)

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
		// A terminal write and the events after it are settled apart from
		// this delivery's budget: the fetch may have used it up, and an
		// event lost here is only made good by the sweep.
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		updated, applied, uerr := uc.clips.UpdateUpstream(sctx, clip.ClipID, upd)
		if uerr != nil {
			return uerr
		}
		if applied {
			uc.emitWithRefund(sctx, ClipEventUpstreamFailed, updated, clip.CreditsUsed)
		}
		return nil

	case ClipUpstreamComplete:
		cost := clip.CreditsUsed
		if cost <= 0 && clip.Operation != "stems" {
			cost = EstimateClipCredits(clip.Operation, clip.Model)
		}
		upd.CreditsUsed = &cost
		sctx, cancel := settleCtx(ctx)
		defer cancel()
		updated, applied, uerr := uc.clips.UpdateUpstream(sctx, clip.ClipID, upd)
		if uerr != nil {
			return uerr
		}
		if applied {
			uc.emit(sctx, ClipEventUpstreamCompleted, updated)
		}
		return nil

	default:
		// Business in-progress: update metadata and schedule next delayed poll.
		if _, _, uerr := uc.clips.UpdateUpstream(ctx, clip.ClipID, upd); uerr != nil {
			return uerr
		}
		if uc.pastDeadline(payload.DeadlineAt) {
			uc.MarkPollTimedOut(ctx, clip.ClipID, gaveUp("polling", ""))
			return nil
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
	log.Warn("suno clip poll waiting for retry", "clip_id", clip.ClipID, "attempt", payload.Attempt, "err", cause)
	waitingFor := sanitizeClientError(cause.Error(), "waiting for upstream response")
	if uc.pastDeadline(payload.DeadlineAt) {
		uc.MarkPollTimedOut(ctx, clip.ClipID, gaveUp("polling", waitingFor))
		return nil
	}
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
		deadline = uc.now().Add(uc.currentTuning(ctx).PollTimeout)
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
	msg := sanitizeClientError(reason, "polling exceeded max retry duration")
	ctx, cancel := settleCtx(ctx)
	defer cancel()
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
const (
	// coverIngestMaxAttempts bounds how many tries cover art gets once the
	// main audio is stored in ObjectStore, counted apart from the tries the
	// audio took (SunoMediaIngestPayload.CoverAttempt).
	coverIngestMaxAttempts = 3
)

func (uc *SunoClipPipelineUsecase) IngestMedia(ctx context.Context, payload SunoMediaIngestPayload) error {
	clip, err := uc.clips.GetByClipID(ctx, payload.ClipID)
	if errors.Is(err, ErrSunoClipNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if clip.MediaStatus == ClipMediaReady || (clip.MediaStatus == ClipMediaFailed && !payload.Reingest) {
		return nil
	}
	if uc.pastDeadline(payload.DeadlineAt) && !payload.FinalAttempt && clip.AudioObjectKey == "" {
		uc.MarkMediaIngestFailed(ctx, clip.ClipID, gaveUp("media ingest", clip.ErrorMessage))
		return nil
	}
	if uc.store == nil {
		return uc.waitForIngest(ctx, clip, payload, errors.New("object storage is not configured"))
	}

	processing := ClipMediaProcessing
	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
		MediaStatus:     &processing,
		AllowFromFailed: payload.Reingest,
	})

	// 1. Audio asset (deterministic key; skip if already uploaded on a prior retry).
	if clip.AudioObjectKey == "" {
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
		_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
			AudioObjectKey:  &key,
			AllowFromFailed: payload.Reingest,
		})
	}

	// 2. Cover art (deterministic keys; skip if already uploaded). If either
	// cover fails to fetch or upload, retry up to coverIngestMaxAttempts before
	// completing with the already-ingested audio so transient CDN lag does not
	// silently drop covers while permanent cover failures never brick a clip.
	var coverErr error
	if clip.CoverObjectKey == "" && clip.UpstreamCoverURL != "" {
		data, ct, derr := uc.downloadMedia(ctx, clip, clip.UpstreamCoverURL)
		switch {
		case derr != nil:
			coverErr = fmt.Errorf("download clip cover: %w", derr)
		case len(data) == 0:
			coverErr = errors.New("download clip cover: empty response")
		default:
			if ct == "" {
				ct = "image/jpeg"
			}
			key := ClipCoverObjectKey(clip.ClipID)
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), ct); perr != nil {
				coverErr = fmt.Errorf("upload clip cover: %w", perr)
			} else {
				clip.CoverObjectKey = key
				_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
					CoverObjectKey:  &key,
					AllowFromFailed: payload.Reingest,
				})
			}
		}
	}
	if clip.CoverLargeObjectKey == "" && clip.UpstreamCoverLargeURL != "" {
		data, ct, derr := uc.downloadMedia(ctx, clip, clip.UpstreamCoverLargeURL)
		switch {
		case derr != nil:
			if coverErr == nil {
				coverErr = fmt.Errorf("download clip large cover: %w", derr)
			}
		case len(data) == 0:
			if coverErr == nil {
				coverErr = errors.New("download clip large cover: empty response")
			}
		default:
			if ct == "" {
				ct = "image/jpeg"
			}
			key := ClipCoverLargeObjectKey(clip.ClipID)
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), ct); perr != nil {
				if coverErr == nil {
					coverErr = fmt.Errorf("upload clip large cover: %w", perr)
				}
			} else {
				clip.CoverLargeObjectKey = key
				_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
					CoverLargeObjectKey: &key,
					AllowFromFailed:     payload.Reingest,
				})
			}
		}
	}
	if coverErr != nil {
		next := payload
		next.CoverAttempt++
		if next.CoverAttempt < coverIngestMaxAttempts && !payload.FinalAttempt && !uc.pastDeadline(payload.DeadlineAt) {
			return uc.waitForIngest(ctx, clip, next, coverErr)
		}
		log.Warn("suno clip cover ingest exhausted retries; completing with audio only",
			"clip_id", clip.ClipID, "attempt", payload.Attempt, "cover_tries", next.CoverAttempt, "err", coverErr)
	}

	ready := ClipMediaReady
	empty := ""
	mediaUpd := SunoClipMediaUpdate{
		MediaStatus:     &ready,
		ErrorStage:      &empty,
		ErrorMessage:    &empty,
		AllowFromFailed: payload.Reingest,
	}
	if strings.TrimSpace(clip.Title) == "" {
		if title := uc.tryBackfillClipTitle(ctx, clip); title != "" {
			mediaUpd.Title = &title
		}
	}
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	updated, applied, err := uc.clips.UpdateMedia(sctx, clip.ClipID, mediaUpd)
	if err != nil {
		return err
	}
	if applied {
		uc.emit(sctx, ClipEventMediaReady, updated)
	}
	return nil
}

// sunoTitleBackfillTimeout bounds the best-effort upstream title lookup in
// IngestMedia so a slow Studio response never stalls marking ready media.
var sunoTitleBackfillTimeout = 5 * time.Second

// tryBackfillClipTitle makes a single best-effort upstream lookup to fill a
// missing clip title that Suno may have generated asynchronously after
// upstream_status reached complete. Any error is logged and ignored so media
// ingestion is never blocked or failed.
func (uc *SunoClipPipelineUsecase) tryBackfillClipTitle(ctx context.Context, clip *SunoClip) string {
	if uc == nil || clip == nil || uc.accounts == nil || uc.tokens == nil {
		return ""
	}
	bctx, cancel := context.WithTimeout(ctx, sunoTitleBackfillTimeout)
	defer cancel()
	acc, drv, err := uc.resolvePollAccount(bctx, clip.AccountID)
	if err != nil {
		log.Warn("suno clip title backfill skipped: owner account unavailable", "clip_id", clip.ClipID, "err", err)
		return ""
	}
	resp, err := uc.fetchUpstreamClip(bctx, drv, acc, clip.ClipID)
	if err != nil {
		log.Warn("suno clip title backfill fetch failed", "clip_id", clip.ClipID, "err", err)
		return ""
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		log.Warn("suno clip title backfill non-2xx response", "clip_id", clip.ClipID, "status", status)
		return ""
	}
	parsed, err := parsePolledClip(resp.Body)
	if err != nil {
		log.Warn("suno clip title backfill decode failed", "clip_id", clip.ClipID, "err", err)
		return ""
	}
	return strings.TrimSpace(parsed.Title)
}

// waitForIngest asks for another try after a while. Without a deadline there
// is nothing to wait for, and the error is left to Asynq's own retries.
func (uc *SunoClipPipelineUsecase) waitForIngest(ctx context.Context, clip *SunoClip, payload SunoMediaIngestPayload, cause error) error {
	log.Warn("suno clip media ingest waiting for retry", "clip_id", clip.ClipID, "attempt", payload.Attempt, "err", cause)
	waitingFor := sanitizeClientError(cause.Error(), "media ingestion failed")
	if uc.pastDeadline(payload.DeadlineAt) {
		uc.MarkMediaIngestFailed(ctx, clip.ClipID, gaveUp("media ingest", waitingFor))
		return nil
	}
	if payload.DeadlineAt.IsZero() {
		return cause
	}
	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, SunoClipMediaUpdate{
		ErrorMessage:    &waitingFor,
		AllowFromFailed: payload.Reingest,
	})
	if uc.queue != nil && uc.queue.EnqueueMediaIngest(ctx, SunoMediaIngestPayload{
		ClipID:       clip.ClipID,
		Attempt:      payload.Attempt + 1,
		DeadlineAt:   payload.DeadlineAt,
		Reingest:     payload.Reingest,
		CoverAttempt: payload.CoverAttempt,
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
	// them is unknown.
	GivenUp int
	// Settled are tasks whose clips had all ended while the task (and its
	// usage log) had not heard of it.
	Settled int
}

// SweepStale goes over the clips that are still being made and that nothing
// has written to for a while, which means nothing is waiting for them: a
// task was lost, or spent its retries on a storage fault. Each gets back
// what it was waiting for, a poll or a try at its media, under the deadline
// it still has. A submission that was never recorded in its time is given
// up as unknown.
func (uc *SunoClipPipelineUsecase) SweepStale(ctx context.Context) (SunoClipSweep, error) {
	now := uc.now()
	t := uc.currentTuning(ctx)
	var res SunoClipSweep

	// 1. Give up unsubmitted tasks whose submit worker never recorded Suno's
	// answer within the submission deadline.
	if uc.tasks != nil {
		// A task knows its own deadline (a generation with a voice waits
		// longer); one without falls back to the clip submit timeout.
		staleTasks, terr := uc.tasks.ListStaleSubmitted(ctx, now.Add(-(t.SubmitTimeout + t.StaleAfter)), now.Add(-t.StaleAfter), sunoSweepBatch)
		if terr != nil {
			return res, terr
		}
		for _, task := range staleTasks {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if uc.giveUpUnrecordedTask(ctx, task) {
				res.GivenUp++
			}
		}
	}

	// 1b. Re-enqueue stale v0 remote tasks (upstream_task_id != '' and not yet
	// synced) so crashed remote polls recover with full metadata without being
	// mistakenly closed as submit_unknown or repeatedly spammed on every tick.
	if uc.tasks != nil && uc.queue != nil {
		staleRemote, rerr := uc.tasks.ListStaleRemoteTasks(ctx, now.Add(-t.StaleAfter), sunoSweepBatch)
		if rerr != nil {
			return res, rerr
		}
		for _, task := range staleRemote {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if task.AccountID == nil || *task.AccountID == uuid.Nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
				continue
			}
			if task.Result != nil && task.Result.RemotePoll != nil && task.Result.RemotePoll.ClipsSynced {
				continue
			}
			pollDeadline := task.CreatedAt.Add(t.SubmitTimeout + t.PollTimeout)
			waitingFor := "asked about again: nothing was waiting for the remote task"
			if _, applied, terr := uc.tasks.UpdateStatus(ctx, task.ID, SunoTaskUpdate{ErrorMessage: &waitingFor}); terr != nil || !applied {
				continue
			}
			if task.Operation == "midi" {
				clipID := ""
				if task.Result != nil && task.Result.RemotePoll != nil {
					clipID = strings.TrimSpace(task.Result.RemotePoll.SourceAudioID)
				}
				midiPayload := SunoMIDIPayload{
					RequestID:      task.RequestID,
					TaskID:         task.ID,
					APIKeyID:       task.APIKeyID,
					AccountID:      *task.AccountID,
					UpstreamTaskID: task.UpstreamTaskID,
					ClipID:         clipID,
					StartedAt:      task.CreatedAt,
					Attempt:        sweepAttempt(now),
					DeadlineAt:     pollDeadline,
				}
				if uerr := uc.queue.EnqueueMIDI(ctx, midiPayload, 0); uerr == nil {
					res.Repolled++
				}
				continue
			}
			payload := SunoPollRemoteTaskPayload{
				TaskID:         task.ID,
				AccountID:      *task.AccountID,
				UpstreamTaskID: task.UpstreamTaskID,
				RequestID:      task.RequestID,
				APIKeyID:       task.APIKeyID,
				Operation:      task.Operation,
				Model:          task.Model,
				StartedAt:      task.CreatedAt,
				Attempt:        sweepAttempt(now),
				DeadlineAt:     pollDeadline,
				FinalAttempt:   !now.Before(pollDeadline),
			}
			if task.Result != nil && task.Result.RemotePoll != nil {
				rm := task.Result.RemotePoll
				payload.StemMode = rm.StemMode
				payload.StemName = rm.StemName
				payload.SourceAudioID = rm.SourceAudioID
				payload.MaxMode = rm.MaxMode
				payload.FreeCredits = rm.FreeCredits
			}
			if uerr := uc.queue.EnqueuePollRemoteTask(ctx, payload, 0); uerr == nil {
				res.Repolled++
			}
		}
	}

	// 2. Close tasks whose clips have all ended but which missed the event
	// that says so (a worker stopped between the clip's write and the
	// observers, or an observer's write failed).
	if uc.tasks != nil {
		unsettled, uerr := uc.tasks.ListUnsettled(ctx, now.Add(-t.StaleAfter), sunoSweepBatch)
		if uerr != nil {
			return res, uerr
		}
		for _, task := range unsettled {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if uc.settleTask(ctx, task) {
				res.Settled++
			}
		}
	}

	// 3. Re-enqueue polling or media ingest for clips that nothing is waiting for.
	stale, err := uc.clips.ListStale(ctx, now.Add(-t.StaleAfter), sunoSweepBatch)
	if err != nil {
		return res, err
	}
	for _, clip := range stale {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// Anchor deadlines to CreatedAt (never sliding UpdatedAt) so stale
		// clips always converge; if the anchored deadline has already elapsed,
		// grant one FinalAttempt so recovered clips get a last check.
		pollDeadline := clip.CreatedAt.Add(t.SubmitTimeout + t.PollTimeout)
		ingestDeadline := clip.CreatedAt.Add(t.SubmitTimeout + t.PollTimeout + t.IngestTimeout)
		switch {
		case clip.UpstreamStatus == ClipUpstreamComplete:
			if uc.queue == nil {
				continue
			}
			payload := SunoMediaIngestPayload{
				ClipID:       clip.ClipID,
				Attempt:      sweepAttempt(now),
				DeadlineAt:   ingestDeadline,
				FinalAttempt: !now.Before(ingestDeadline),
			}
			if uerr := uc.queue.EnqueueMediaIngest(ctx, payload, 0); uerr == nil {
				res.Reingesting++
				uc.noteAskedAgain(ctx, clip, true)
			}
		default:
			if uc.queue == nil {
				continue
			}
			payload := SunoPollClipPayload{
				ClipID:       clip.ClipID,
				Attempt:      sweepAttempt(now),
				DeadlineAt:   pollDeadline,
				FinalAttempt: !now.Before(pollDeadline),
			}
			if uerr := uc.queue.EnqueuePoll(ctx, payload, 0); uerr == nil {
				res.Repolled++
				uc.noteAskedAgain(ctx, clip, false)
			}
		}
	}
	uc.reconcileAccountSlots(ctx)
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

// giveUpUnrecordedTask closes a task whose submission left no trace, a queued
// generation task with zero persisted clips, or a stale non-terminal MIDI task.
// If clips already exist under a generation task, unsubmitted tasks are
// repaired via MarkSubmitted and already-submitted tasks are left alone.
func (uc *SunoClipPipelineUsecase) giveUpUnrecordedTask(ctx context.Context, task *SunoTask) bool {
	if uc.tasks == nil || task == nil {
		return false
	}
	if uc.state != nil {
		claimToken := uuid.NewString()
		claimed, clErr := uc.state.AcquireTaskSubmitClaim(ctx, task.ID, claimToken, 30*time.Second)
		if clErr == nil && !claimed {
			// A live worker currently holds the task submit claim; do not
			// finalize the task out from under an active upstream POST.
			return false
		}
		if clErr == nil && claimed {
			defer func() {
				rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = uc.state.ReleaseTaskSubmitClaim(rctx, task.ID, claimToken)
			}()
			if fresh, ferr := uc.tasks.Get(ctx, task.ID); ferr == nil && fresh != nil {
				if fresh.IsTerminal() {
					return false
				}
				task = fresh
			}
		}
	}
	if task.Operation != "midi" && task.Operation != "lyrics" && uc.clips != nil {
		existingClips, cerr := uc.clips.ListByTaskID(ctx, task.ID)
		if cerr != nil {
			log.Warn("suno sweep could not list task clips", "task_id", task.ID, "err", cerr)
			return false
		}
		if len(existingClips) > 0 {
			if !task.IsSubmitted() {
				sumCredits := 0
				for _, c := range existingClips {
					if c != nil {
						sumCredits += c.CreditsUsed
					}
				}
				if _, _, merr := uc.tasks.MarkSubmitted(ctx, task.ID, existingClips[0].AccountID, sumCredits); merr != nil {
					log.Warn("suno sweep could not repair submitted task", "task_id", task.ID, "err", merr)
				}
			}
			return false
		}
	}
	stage := ClipErrStageSubmitTimeout
	msg := "the submission was not recorded within its deadline; whether Suno made the clips is unknown"
	onlyUnsubmitted := true
	switch {
	case task.Operation == "midi":
		stage = ClipErrStagePollTimeout
		msg = "MIDI transcription timed out"
		onlyUnsubmitted = false
	case task.Operation == "lyrics":
		stage = ClipErrStagePollTimeout
		msg = "Lyrics generation timed out"
		onlyUnsubmitted = false
	case task.Operation == SunoOperationMIDIUpload:
		msg = "MIDI upload timed out before completion"
		onlyUnsubmitted = false
	case task.Operation == VoiceOperationCreate || task.Operation == VoiceOperationFromAudio:
		msg = "voice creation timed out before completion"
	case task.IsSubmitted():
		stage = ClipErrStageSubmitUnknown
		msg = "Suno accepted the generation, but no clips were recorded"
		onlyUnsubmitted = false
	}
	upd := SunoTaskUpdate{
		Status:          ClipUpstreamUnknown,
		ErrorStage:      &stage,
		ErrorMessage:    &msg,
		OnlyUnsubmitted: onlyUnsubmitted,
	}
	_, applied, err := uc.tasks.UpdateStatus(ctx, task.ID, upd)
	if err != nil {
		log.Warn("suno sweep could not give a task up", "task_id", task.ID, "err", err)
		return false
	}
	if !applied {
		return false
	}
	for _, o := range uc.observers {
		if to, ok := o.(taskGivenUpObserver); ok {
			to.onTaskGivenUp(ctx, task, stage, msg)
		}
	}
	log.Error("suno task submission was never recorded", "task_id", task.ID,
		"request_id", task.RequestID, "api_key_id", task.APIKeyID, "error_stage", stage)
	return true
}

func isUnsyncedRemoteTask(t *SunoTask) bool {
	if t == nil || strings.TrimSpace(t.UpstreamTaskID) == "" {
		return false
	}
	return t.Result == nil || t.Result.RemotePoll == nil || !t.Result.RemotePoll.ClipsSynced
}

// settleTask replays the end of each of a task's clips to the observers that
// keep the task and its usage log, both of which recompute from the clips and
// are safe to run again. Media ingest is left to its own sweep, and nothing
// is refunded twice: the replayed events carry no refund.
func (uc *SunoClipPipelineUsecase) settleTask(ctx context.Context, task *SunoTask) bool {
	if isUnsyncedRemoteTask(task) {
		return false
	}
	clips, err := uc.clips.ListByTaskID(ctx, task.ID)
	if err != nil {
		log.Warn("suno sweep could not list task clips", "task_id", task.ID, "err", err)
		return false
	}
	for _, c := range clips {
		var typ ClipEventType
		switch c.UpstreamStatus {
		case ClipUpstreamComplete:
			switch c.MediaStatus {
			case ClipMediaReady:
				typ = ClipEventMediaReady
			case ClipMediaFailed:
				typ = ClipEventMediaFailed
			default:
				typ = ClipEventUpstreamCompleted
			}
		case ClipUpstreamError:
			typ = ClipEventUpstreamFailed
		case ClipUpstreamUnknown:
			typ = ClipEventPollTimedOut
		default:
			return false
		}
		ev := ClipEvent{Type: typ, Clip: c}
		for _, o := range uc.observers {
			switch o.(type) {
			case *taskSyncClipObserver, *usageLogClipObserver, *accountSlotReleaseObserver:
				o.OnClipEvent(ctx, ev)
			}
		}
	}
	log.Warn("suno sweep settled a task that missed its clips' end", "task_id", task.ID, "request_id", task.RequestID)
	return true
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
	sctx, scancel := settleCtx(ctx)
	defer scancel()
	failed := ClipMediaFailed
	stage := ClipErrStageMediaIngest
	msg := sanitizeClientError(reason, "media ingestion failed")
	updated, applied, err := uc.clips.UpdateMedia(sctx, clipID, SunoClipMediaUpdate{
		MediaStatus:  &failed,
		ErrorStage:   &stage,
		ErrorMessage: &msg,
	})
	if err != nil {
		log.Warn("mark clip media_ingest_failed failed", "clip_id", clipID, "err", err)
		return
	}
	if applied {
		uc.emit(sctx, ClipEventMediaFailed, updated)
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
	if clip.AudioObjectKey != "" && uc.store != nil {
		if u, err := uc.store.PresignGet(ctx, clip.AudioObjectKey, sunoPresignTTL, ""); err == nil {
			resp.AudioURL = &u
		}
	}
	if clip.CoverObjectKey != "" && uc.store != nil {
		if u, err := uc.store.PresignGet(ctx, clip.CoverObjectKey, sunoPresignTTL, ""); err == nil {
			resp.CoverImageURL = &u
		}
	}
	if clip.CoverLargeObjectKey != "" && uc.store != nil {
		if u, err := uc.store.PresignGet(ctx, clip.CoverLargeObjectKey, sunoPresignTTL, ""); err == nil {
			resp.CoverImageLargeURL = &u
		}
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

// loadMIDINotes loads and validates the MIDI notes JSON artifact for a
// completed task, using the bounded in-memory LRU cache to avoid hitting
// ObjectStore on repeated polls.
func (uc *SunoClipPipelineUsecase) loadMIDINotes(ctx context.Context, taskID uuid.UUID, mr *SunoTaskMIDIResult) ([][]SunoMIDINote, error) {
	if mr == nil || mr.NotesObjectKey == "" {
		return nil, nil
	}
	cacheKey := taskID.String() + ":" + mr.NotesObjectKey
	if cached, ok := uc.midiNotes.get(cacheKey); ok {
		return cached, nil
	}
	if uc.store == nil {
		return nil, errors.New("object storage is unavailable for MIDI notes")
	}
	rc, err := uc.store.Open(ctx, mr.NotesObjectKey)
	if err != nil {
		return nil, fmt.Errorf("open MIDI notes %s: %w", mr.NotesObjectKey, err)
	}
	raw, rerr := io.ReadAll(io.LimitReader(rc, midiNotesMaxBytes+1))
	_ = rc.Close()
	if rerr != nil {
		return nil, fmt.Errorf("read MIDI notes %s: %w", mr.NotesObjectKey, rerr)
	}
	if len(raw) > midiNotesMaxBytes {
		return nil, fmt.Errorf("MIDI notes %s exceeds maximum size (%d bytes)", mr.NotesObjectKey, midiNotesMaxBytes)
	}
	var notesByTrack [][]SunoMIDINote
	if err := json.Unmarshal(raw, &notesByTrack); err != nil {
		return nil, fmt.Errorf("decode MIDI notes %s: %w", mr.NotesObjectKey, err)
	}
	if len(notesByTrack) != len(mr.Instruments) {
		return nil, fmt.Errorf("MIDI notes track count %d does not match instruments %d", len(notesByTrack), len(mr.Instruments))
	}
	for i, inst := range mr.Instruments {
		if inst.NoteCount > 0 && len(notesByTrack[i]) == 0 {
			return nil, fmt.Errorf("MIDI track %d (%s) expected %d notes, got 0", i, inst.Name, inst.NoteCount)
		}
	}
	uc.midiNotes.set(cacheKey, notesByTrack, len(raw))
	return notesByTrack, nil
}

// BuildClientTaskResponse constructs the /v0/ GET /v0/tasks/{id} response
// from its task row and child clips.
func (uc *SunoClipPipelineUsecase) BuildClientTaskResponse(ctx context.Context, task *SunoTask, clips []*SunoClip) (*V0TaskResponse, error) {
	resp := &V0TaskResponse{
		ID:        task.ID.String(),
		Status:    task.ClientVisibleStatus(),
		Operation: task.Operation,
		CreatedAt: task.CreatedAt.UTC().Format(time.RFC3339),
		Clips:     make([]*V0AudioClipResponse, 0, len(clips)),
	}
	if len(clips) == 0 {
		if task.Result != nil {
			if v := task.Result.Voice; v != nil {
				var desc *string
				if strings.TrimSpace(v.Description) != "" {
					d := v.Description
					desc = &d
				}
				resp.Voice = &V0VoiceItem{
					ID:          v.ID,
					Name:        v.Name,
					Description: desc,
					Source:      v.Source,
					ImageURL:    v.ImageURL,
					RootClipID:  v.RootClipID,
					Status:      v.Status,
					Language:    v.Language,
				}
			}
			if mu := task.Result.MIDIUpload; mu != nil && task.Status == ClipUpstreamComplete {
				resp.MIDIUpload = &V0MIDIUploadResult{MIDIUploadID: mu.MIDIUploadID}
			}
			if mr := task.Result.MIDI; mr != nil && task.Status == ClipUpstreamComplete {
				midiOut := &V0MIDITranscriptionResponse{
					Status:      "ok",
					Instruments: make([]V0MIDIInstrument, 0, len(mr.Instruments)),
				}
				notesByTrack, err := uc.loadMIDINotes(ctx, task.ID, mr)
				if err != nil {
					return nil, err
				}
				for i, inst := range mr.Instruments {
					notes := []V0MIDINote{}
					if i < len(notesByTrack) && len(notesByTrack[i]) > 0 {
						notes = make([]V0MIDINote, len(notesByTrack[i]))
						for j, n := range notesByTrack[i] {
							notes[j] = V0MIDINote{
								Pitch:    n.Pitch,
								Start:    n.Start,
								End:      n.End,
								Velocity: n.Velocity,
							}
						}
					}
					midiOut.Instruments = append(midiOut.Instruments, V0MIDIInstrument{
						Name:      inst.Name,
						Program:   inst.Program,
						IsDrum:    inst.IsDrum,
						NoteCount: inst.NoteCount,
						Notes:     notes,
					})
				}
				if mr.ObjectKey != "" && uc.store != nil {
					filename := sanitizeFilename(mr.ClipID, "transcription") + ".mid"
					if dl, err := ResolveDownloadURL(ctx, uc.store, uc.now(), mr.ObjectKey, sunoPresignTTL, filename); err == nil && dl.URL != "" {
						midiOut.URL = &dl.URL
						if dl.ExpiresAt != nil {
							exp := dl.ExpiresAt.UTC().Format(time.RFC3339)
							midiOut.ExpiresAt = &exp
						}
					}
				}
				resp.MIDI = midiOut
			}
		}
		if resp.Status == ClipUpstreamError {
			if task.ErrorMessage != "" {
				em := task.ErrorMessage
				resp.Error = &em
			}
			if ec := taskErrorCode(task, nil); ec != "" {
				resp.ErrorCode = &ec
			}
		}
		return resp, nil
	}

	var (
		completeCount  int
		errorCount     int
		streamingCount int
		queuedCount    int
		firstErr       string
	)
	clipByID := make(map[string]*V0AudioClipResponse, len(clips))
	for _, c := range clips {
		clipResp := uc.BuildClientClipResponse(ctx, c)
		resp.Clips = append(resp.Clips, clipResp)
		clipByID[c.ClipID] = clipResp
		switch clipResp.Status {
		case ClipUpstreamComplete:
			completeCount++
		case ClipUpstreamError:
			errorCount++
			if firstErr == "" && clipResp.Error != nil && *clipResp.Error != "" {
				firstErr = *clipResp.Error
			}
		case ClipUpstreamStreaming:
			streamingCount++
		case ClipUpstreamQueued:
			queuedCount++
		}
	}

	if task.Result != nil && task.Result.Stems != nil {
		sr := task.Result.Stems
		stems := make([]V0Stem, 0, len(sr.Entries))
		var sComplete, sError, sPending int
		for _, entry := range sr.Entries {
			st := "pending"
			var dur *float64
			var audioURL *string
			if cr, ok := clipByID[entry.AudioID]; ok {
				audioURL = cr.AudioURL
				if cr.Metadata != nil {
					dur = cr.Metadata.Duration
				}
				switch cr.Status {
				case ClipUpstreamComplete:
					st = "complete"
					sComplete++
				case ClipUpstreamError:
					st = "error"
					sError++
				default:
					sPending++
				}
			} else {
				sPending++
			}
			stems = append(stems, V0Stem{
				Name:     entry.Name,
				AudioID:  entry.AudioID,
				Take:     entry.Take,
				Status:   st,
				Duration: dur,
				AudioURL: audioURL,
			})
		}
		groupStatus := "pending"
		if !isUnsyncedRemoteTask(task) && len(stems) > 0 && sPending == 0 {
			switch {
			case sComplete == len(stems):
				groupStatus = "complete"
			case sError == len(stems):
				groupStatus = "error"
			default:
				groupStatus = "partial"
			}
		}
		resp.Stems = &V0StemGroupResponse{
			ID:            task.ID.String(),
			SourceAudioID: sr.SourceAudioID,
			Mode:          sr.Mode,
			Status:        groupStatus,
			CreatedAt:     resp.CreatedAt,
			Stems:         stems,
		}
	}

	// Never aggregate partial clips of a v0 remote task into a terminal status
	// before PollRemoteTask confirms remote completion (ClipsSynced == true).
	if isUnsyncedRemoteTask(task) {
		if task.IsTerminal() {
			resp.Status = task.ClientVisibleStatus()
			if resp.Status == ClipUpstreamError {
				if task.ErrorMessage != "" {
					em := task.ErrorMessage
					resp.Error = &em
				}
				if ec := taskErrorCode(task, clips); ec != "" {
					resp.ErrorCode = &ec
				}
			}
			return resp, nil
		}
		switch {
		case streamingCount > 0 || completeCount > 0:
			resp.Status = ClipUpstreamStreaming
		case queuedCount > 0 || task.Status == ClipUpstreamQueued:
			resp.Status = ClipUpstreamQueued
		default:
			resp.Status = ClipUpstreamSubmitted
		}
		return resp, nil
	}

	switch {
	case completeCount+errorCount == len(clips):
		if completeCount > 0 {
			resp.Status = ClipUpstreamComplete
		} else {
			resp.Status = ClipUpstreamError
			if firstErr == "" {
				firstErr = task.ErrorMessage
			}
			if firstErr != "" {
				em := firstErr
				resp.Error = &em
			}
			if ec := taskErrorCode(task, clips); ec != "" {
				resp.ErrorCode = &ec
			}
		}
	case streamingCount > 0 || completeCount > 0:
		resp.Status = ClipUpstreamStreaming
	case queuedCount > 0:
		resp.Status = ClipUpstreamQueued
	default:
		resp.Status = ClipUpstreamSubmitted
	}
	return resp, nil
}

// taskErrorCode returns the machine-readable error_code for a task in terminal
// error status. An explicit ErrorCode persisted on task.Result always wins;
// otherwise it is derived from task/clip ErrorStage so legacy records also
// expose an accurate code.
func taskErrorCode(task *SunoTask, clips []*SunoClip) string {
	if task == nil {
		return ""
	}
	if task.Result != nil && strings.TrimSpace(task.Result.ErrorCode) != "" {
		return strings.TrimSpace(task.Result.ErrorCode)
	}
	stage := strings.TrimSpace(task.ErrorStage)
	if stage == "" && len(clips) > 0 {
		for _, c := range clips {
			if c != nil && strings.TrimSpace(c.ErrorStage) != "" {
				stage = strings.TrimSpace(c.ErrorStage)
				break
			}
		}
	}
	switch stage {
	case ClipErrStageSubmitUnknown:
		return SunoCodeSubmitUnknown
	case SunoCodePreviewUnresolved:
		return SunoCodePreviewUnresolved
	case ClipErrStageSubmitTimeout:
		if task.IsSubmitted() {
			return SunoCodeSubmitUnknown
		}
		return SunoCodePoolUnavailable
	case ClipErrStageFile:
		return extractFileErrorCode(task.ErrorMessage)
	case ClipErrStagePollTimeout:
		return ClipErrStagePollTimeout
	case ClipErrStageMediaIngest:
		return ClipErrStageMediaIngest
	case ClipErrStageUpstream, "":
		return ClipErrStageUpstream
	default:
		return stage
	}
}

// BuildLocalDownloadResponse mints a local ObjectStore presigned URL for a
// ready clip so POST /v0/audio/{id}/download never blocks on upstream.
func (uc *SunoClipPipelineUsecase) BuildLocalDownloadResponse(ctx context.Context, clip *SunoClip, format string) (*V0AudioDownloadResponse, bool, error) {
	if clip == nil || clip.AudioObjectKey == "" || uc.store == nil {
		return nil, false, nil
	}
	ext := audioExtFromObjectKey(clip.AudioObjectKey)
	reqFmt := strings.ToLower(strings.TrimSpace(format))
	if reqFmt != "" && reqFmt != ext {
		return nil, false, ErrSunoUnsupportedFormat
	}
	filename := sanitizeFilename(clip.Title, clip.ClipID) + "." + ext
	dl, err := ResolveDownloadURL(ctx, uc.store, uc.now(), clip.AudioObjectKey, sunoPresignTTL, filename)
	if err != nil {
		return nil, false, err
	}
	resp := &V0AudioDownloadResponse{
		Status: "ok",
		Format: ext,
		URL:    &dl.URL,
	}
	if dl.ExpiresAt != nil {
		expiresAt := dl.ExpiresAt.UTC().Format(time.RFC3339)
		resp.ExpiresAt = &expiresAt
	}
	return resp, true, nil
}

// downloadAudio fetches a clip's audio through its owning account's driver,
// proxy, and TLS fingerprint. Never falls back to naked net/http.
func (uc *SunoClipPipelineUsecase) downloadAudio(ctx context.Context, clip *SunoClip) ([]byte, string, error) {
	acc, drv, err := uc.resolvePollAccount(ctx, clip.AccountID)
	if err != nil {
		return nil, "", err
	}
	fetcher, ok := drv.(SunoClipMediaFetcher)
	if !ok {
		return nil, "", fmt.Errorf("%w: driver does not support media fetching", errSunoClipOwnerUnavailable)
	}
	token, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, "", err
	}
	if freshAcc == nil {
		freshAcc = acc
	}
	var proxyChain ProxyChain
	if freshAcc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, freshAcc.ProxyID)
		if err != nil {
			return nil, "", err
		}
	}
	return fetcher.FetchClipAudio(ctx, SunoUpstreamRequest{
		ProxyChain:  proxyChain,
		AccessToken: token,
		Account:     freshAcc,
	}, clip.ClipID, clip.UpstreamAudioURL)
}

// downloadMedia fetches clip media (such as cover art) strictly through the
// owning account's driver, proxy, and TLS fingerprint. If the owning account
// or driver cannot be used, a retryable error is returned instead of bypassing
// the proxy/fingerprint via naked net/http.
func (uc *SunoClipPipelineUsecase) downloadMedia(ctx context.Context, clip *SunoClip, rawURL string) ([]byte, string, error) {
	acc, drv, err := uc.resolvePollAccount(ctx, clip.AccountID)
	if err != nil {
		return nil, "", err
	}
	fetcher, ok := drv.(SunoClipMediaFetcher)
	if !ok {
		return nil, "", fmt.Errorf("%w: driver does not support media fetching", errSunoClipOwnerUnavailable)
	}
	var proxyChain ProxyChain
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if err != nil {
			return nil, "", err
		}
	}
	return fetcher.FetchMedia(ctx, SunoUpstreamRequest{
		ProxyChain: proxyChain,
		Account:    acc,
	}, rawURL)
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
	var proxyChain ProxyChain
	if freshAcc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, freshAcc.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	req := SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/" + url.PathEscape(clipID),
		ProxyChain:  proxyChain,
		AccessToken: token,
		Account:     freshAcc,
	}
	resp, err := drv.Forward(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && acc.AuthType != SunoAuthTypeV0 {
		if freshTok, refreshedAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil && freshTok != "" {
			req.AccessToken = freshTok
			if refreshedAcc != nil {
				req.Account = refreshedAcc
			}
			return drv.Forward(ctx, req)
		}
	}
	return resp, nil
}

func (uc *SunoClipPipelineUsecase) fetchUpstreamTask(ctx context.Context, drv SunoDriver, acc *SunoAccount, upstreamTaskID string) (*SunoUpstreamResponse, error) {
	token, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, err
	}
	if freshAcc == nil {
		freshAcc = acc
	}
	var proxyChain ProxyChain
	if freshAcc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, freshAcc.ProxyID)
		if err != nil {
			return nil, err
		}
	}
	return drv.Forward(ctx, SunoUpstreamRequest{
		Method:      http.MethodGet,
		Path:        "/v0/tasks/" + url.PathEscape(strings.TrimSpace(upstreamTaskID)),
		ProxyChain:  proxyChain,
		AccessToken: token,
		Account:     freshAcc,
	})
}

// PollRemoteTask executes one non-blocking same-account poll step against a v0
// upstream's GET /v0/tasks/{upstream_task_id}. Remote clips are persisted into
// suno_clips and bound to the owning account in suno_resources; syncing only
// concludes once the remote task reaches a terminal state so partial clip
// batches never drop subsequent clips or stems.
func (uc *SunoClipPipelineUsecase) PollRemoteTask(ctx context.Context, payload SunoPollRemoteTaskPayload) error {
	if uc == nil || uc.tasks == nil || payload.TaskID == uuid.Nil {
		return nil
	}
	task, err := uc.tasks.Get(ctx, payload.TaskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.IsTerminal() {
		return nil
	}
	if task.Result != nil && task.Result.RemotePoll != nil {
		rm := task.Result.RemotePoll
		if rm.ClipsSynced {
			return nil
		}
		if payload.StemMode == "" {
			payload.StemMode = rm.StemMode
		}
		if payload.StemName == "" {
			payload.StemName = rm.StemName
		}
		if payload.SourceAudioID == "" {
			payload.SourceAudioID = rm.SourceAudioID
		}
		if rm.MaxMode {
			payload.MaxMode = true
		}
		if rm.FreeCredits {
			payload.FreeCredits = true
		}
	}
	if uc.pastDeadline(payload.DeadlineAt) && !payload.FinalAttempt {
		uc.MarkRemotePollTimedOut(ctx, payload.TaskID, gaveUp("remote task polling", task.ErrorMessage))
		return nil
	}

	// DB state is the single source of truth for account_id and upstream_task_id.
	if task.AccountID == nil || *task.AccountID == uuid.Nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		uc.failRemoteTask(ctx, task, payload, ClipUpstreamError, ClipErrStageUpstream, "missing remote task account or upstream_task_id", "")
		return nil
	}
	accountID := *task.AccountID
	upstreamTaskID := strings.TrimSpace(task.UpstreamTaskID)
	payload.AccountID = accountID
	payload.UpstreamTaskID = upstreamTaskID

	// Strictly poll the owning v0 account — never cross-account.
	acc, drv, err := uc.resolvePollAccount(ctx, accountID)
	if err != nil && !errors.Is(err, errSunoClipOwnerUnavailable) {
		return err
	}
	var resp *SunoUpstreamResponse
	if err == nil {
		if resp, err = uc.fetchUpstreamTask(ctx, drv, acc, upstreamTaskID); err == nil {
			if resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound) {
				err = fmt.Errorf("suno v0 remote task poll status %d", resp.StatusCode)
			}
		}
	}
	if err != nil {
		return uc.waitForRemotePoll(ctx, task, payload, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		uc.failRemoteTask(ctx, task, payload, ClipUpstreamError, ClipErrStageUpstream, "remote task not found upstream", "not_found")
		return nil
	}

	var remote V0TaskResponse
	if uerr := json.Unmarshal(resp.Body, &remote); uerr != nil {
		return uc.waitForRemotePoll(ctx, task, payload, fmt.Errorf("decode remote task response: %w", uerr))
	}

	remoteStatus := normalizePolledStatus(remote.Status)
	remoteTerminal := remoteStatus == ClipUpstreamComplete || remoteStatus == ClipUpstreamError

	if len(remote.Clips) > 0 {
		return uc.materializeRemoteTaskClips(ctx, task, acc, payload, &remote, remoteStatus, remoteTerminal)
	}

	switch remoteStatus {
	case ClipUpstreamError:
		msg := "upstream generation failed"
		if remote.Error != nil && strings.TrimSpace(*remote.Error) != "" {
			msg = strings.TrimSpace(*remote.Error)
		}
		code := ""
		if remote.ErrorCode != nil {
			code = strings.TrimSpace(*remote.ErrorCode)
		}
		uc.failRemoteTask(ctx, task, payload, ClipUpstreamError, ClipErrStageUpstream, msg, code)
		return nil

	case ClipUpstreamComplete:
		uc.failRemoteTask(ctx, task, payload, ClipUpstreamError, ClipErrStageUpstream, "upstream task completed without clips", "")
		return nil

	default:
		// Always touch task status/UpdatedAt so SweepStale sees active poll
		// progress and does not enqueue duplicate polls for long-queued tasks.
		empty := ""
		upd := SunoTaskUpdate{ErrorMessage: &empty}
		if remoteStatus != task.Status && (remoteStatus == ClipUpstreamQueued || remoteStatus == ClipUpstreamStreaming) {
			upd.Status = remoteStatus
		}
		if _, _, uerr := uc.tasks.UpdateStatus(ctx, task.ID, upd); uerr != nil {
			return uerr
		}
		if uc.pastDeadline(payload.DeadlineAt) {
			uc.MarkRemotePollTimedOut(ctx, task.ID, gaveUp("remote task polling", ""))
			return nil
		}
		return uc.nextRemotePoll(ctx, payload, ComputePollBackoff(payload.Attempt+1))
	}
}

func (uc *SunoClipPipelineUsecase) materializeRemoteTaskClips(
	ctx context.Context,
	task *SunoTask,
	acc *SunoAccount,
	payload SunoPollRemoteTaskPayload,
	remote *V0TaskResponse,
	remoteStatus string,
	remoteTerminal bool,
) error {
	sctx, cancel := settleCtx(ctx)
	defer cancel()

	operation := firstNonEmpty(strings.TrimSpace(payload.Operation), strings.TrimSpace(task.Operation), "generate")
	model := firstNonEmpty(strings.TrimSpace(payload.Model), strings.TrimSpace(task.Model))
	routeHint := SunoGatewayRoute{
		Operation:       operation,
		Model:           model,
		StemMode:        payload.StemMode,
		StemName:        payload.StemName,
		MaxMode:         payload.MaxMode,
		FreeCredits:     payload.FreeCredits,
		TracksAsyncClip: true,
	}
	credits := estimateCredits(routeHint, nil, len(remote.Clips))
	baseCredits := credits / len(remote.Clips)
	remCredits := credits % len(remote.Clips)

	resources := make([]SunoResource, 0, len(remote.Clips))
	seenRes := make(map[string]struct{}, len(remote.Clips))
	addClipRes := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seenRes[id]; dup {
			return
		}
		seenRes[id] = struct{}{}
		resources = append(resources, SunoResource{
			ResourceType: SunoResourceClip,
			ResourceID:   id,
			AccountID:    acc.ID,
			APIKeyID:     task.APIKeyID,
		})
	}

	type trackedRemoteClip struct {
		remote  *V0AudioClipResponse
		credits int
	}
	tracked := make([]trackedRemoteClip, 0, len(remote.Clips))
	finalClips := make([]SunoUsageClip, 0, len(remote.Clips))
	trackedCredits := 0

	for idx, rc := range remote.Clips {
		if rc == nil {
			continue
		}
		clipID := strings.TrimSpace(rc.ID)
		if clipID == "" {
			continue
		}
		// Guard against upstream returning a clip ID already owned by a
		// different local task or account.
		if uc.clips != nil {
			existing, gerr := uc.clips.GetByClipID(sctx, clipID)
			if gerr != nil && !errors.Is(gerr, ErrSunoClipNotFound) {
				return gerr
			}
			if existing != nil {
				if existing.TaskID == nil || *existing.TaskID != task.ID || existing.AccountID != acc.ID {
					log.Error("suno v0 remote task returned clip owned by another task or account",
						"task_id", task.ID, "account_id", acc.ID, "clip_id", clipID,
						"existing_account_id", existing.AccountID)
					continue
				}
			}
		}

		clipCredits := baseCredits
		if idx < remCredits {
			clipCredits++
		}
		clipModel := model
		if rc.Metadata != nil && rc.Metadata.Model != nil && strings.TrimSpace(*rc.Metadata.Model) != "" {
			clipModel = strings.TrimSpace(*rc.Metadata.Model)
		}
		taskID := task.ID
		if terr := retryTimes(sctx, sunoBindAttempts, func() error {
			return uc.PersistSubmitted(sctx, &SunoClip{
				ClipID:         clipID,
				TaskID:         &taskID,
				AccountID:      acc.ID,
				APIKeyID:       task.APIKeyID,
				RequestID:      task.RequestID,
				Operation:      operation,
				UpstreamStatus: ClipUpstreamSubmitted,
				MediaStatus:    ClipMediaPending,
				Title:          strings.TrimSpace(rc.Title),
				Model:          clipModel,
				CreditsUsed:    clipCredits,
			})
		}); terr != nil {
			return fmt.Errorf("persist remote v0 clip %s: %w", clipID, terr)
		}
		tracked = append(tracked, trackedRemoteClip{remote: rc, credits: clipCredits})
		trackedCredits += clipCredits
		addClipRes(clipID)
		finalClips = append(finalClips, SunoUsageClip{
			ID:     clipID,
			Title:  strings.TrimSpace(rc.Title),
			Status: normalizePolledStatus(rc.Status),
		})
	}

	if len(tracked) == 0 {
		if remoteTerminal {
			uc.failRemoteTask(sctx, task, payload, ClipUpstreamUnknown, ClipErrStageSubmitUnknown, "upstream task returned clips that could not be persisted", SunoCodeSubmitUnknown)
			return nil
		}
		if uc.pastDeadline(payload.DeadlineAt) {
			uc.MarkRemotePollTimedOut(ctx, task.ID, gaveUp("remote task polling", ""))
			return nil
		}
		return uc.nextRemotePoll(ctx, payload, ComputePollBackoff(payload.Attempt+1))
	}

	// Build merged task result preserving RemotePoll metadata and stems.
	nextResult := &SunoTaskResult{}
	var prevMeta *SunoTaskRemotePollMeta
	if task.Result != nil {
		*nextResult = *task.Result
		prevMeta = task.Result.RemotePoll
	}
	nextMeta := &SunoTaskRemotePollMeta{
		StemMode:      payload.StemMode,
		StemName:      payload.StemName,
		SourceAudioID: payload.SourceAudioID,
		MaxMode:       payload.MaxMode,
		FreeCredits:   payload.FreeCredits,
	}
	if prevMeta != nil {
		nextMeta.UsageRecorded = prevMeta.UsageRecorded
		nextMeta.ClipsSynced = prevMeta.ClipsSynced
	}
	if remote.Stems != nil && len(remote.Stems.Stems) > 0 {
		entries := make([]SunoTaskStemEntry, 0, len(remote.Stems.Stems))
		for _, s := range remote.Stems.Stems {
			id := strings.TrimSpace(s.AudioID)
			if id == "" {
				continue
			}
			addClipRes(id)
			take := s.Take
			if take <= 0 {
				take = 1
			}
			entries = append(entries, SunoTaskStemEntry{
				AudioID: id,
				Name:    firstNonEmpty(strings.TrimSpace(s.Name), "stem"),
				Take:    take,
			})
		}
		if len(entries) > 0 {
			nextResult.Stems = &SunoTaskStemsResult{
				SourceAudioID: firstNonEmpty(strings.TrimSpace(remote.Stems.SourceAudioID), strings.TrimSpace(payload.SourceAudioID)),
				Mode:          firstNonEmpty(strings.TrimSpace(remote.Stems.Mode), strings.TrimSpace(payload.StemMode), "two"),
				StemName:      strings.TrimSpace(payload.StemName),
				Entries:       entries,
			}
		}
	}

	// Persist all resource affinities before finalizing remote sync so retries
	// repair any transient DB failure instead of losing clip/stem ownership.
	if len(resources) > 0 && uc.resources != nil {
		if uerr := uc.resources.UpsertMany(sctx, resources); uerr != nil {
			return fmt.Errorf("persist remote v0 resources: %w", uerr)
		}
	}

	if !remoteTerminal {
		// Remote task is still running (e.g. partial clip batch while streaming):
		// update clip progress and task UpdatedAt, then keep polling until the
		// remote task reaches a terminal status.
		for _, item := range tracked {
			st := normalizePolledStatus(item.remote.Status)
			if st != ClipUpstreamSubmitted && st != ClipUpstreamComplete && st != ClipUpstreamError {
				upd := buildClipUpstreamUpdateFromV0(item.remote, st)
				if _, _, uerr := uc.clips.UpdateUpstream(sctx, strings.TrimSpace(item.remote.ID), upd); uerr != nil {
					return uerr
				}
			}
		}
		nextResult.RemotePoll = nextMeta
		empty := ""
		taskUpd := SunoTaskUpdate{
			CreditsUsed:  &trackedCredits,
			Result:       nextResult,
			ErrorMessage: &empty,
		}
		if remoteStatus != task.Status && (remoteStatus == ClipUpstreamQueued || remoteStatus == ClipUpstreamStreaming) {
			taskUpd.Status = remoteStatus
		}
		if _, _, uerr := uc.tasks.UpdateStatus(sctx, task.ID, taskUpd); uerr != nil {
			return uerr
		}
		if uc.pastDeadline(payload.DeadlineAt) {
			uc.MarkRemotePollTimedOut(ctx, task.ID, gaveUp("remote task polling", ""))
			return nil
		}
		return uc.nextRemotePoll(ctx, payload, ComputePollBackoff(payload.Attempt+1))
	}

	// Remote task reached terminal status: atomically persist ClipsSynced=true,
	// Stems, CreditsUsed, and once-only API key usage accounting inside a single
	// guarded transaction BEFORE emitting clip terminal events (which allow
	// taskSyncClipObserver to close suno_tasks). This guarantees concurrent
	// replicas or mid-step crashes neither double-count nor lose usage stats,
	// and stale snapshots cannot overwrite UsageRecorded/ClipsSynced.
	nextMeta.ClipsSynced = true
	nextResult.RemotePoll = nextMeta
	empty := ""
	finalUpd := SunoTaskUpdate{
		CreditsUsed:  &trackedCredits,
		Result:       nextResult,
		ErrorMessage: &empty,
	}
	if task.APIKeyID != uuid.Nil {
		finalUpd.RecordRemoteKeyUsage = &SunoTaskKeyUsage{
			APIKeyID: task.APIKeyID,
			Success:  true,
			Songs:    int64(len(tracked)),
			At:       uc.now(),
		}
	}
	if _, _, uerr := uc.tasks.UpdateStatus(sctx, task.ID, finalUpd); uerr != nil {
		return fmt.Errorf("finalize remote v0 task metadata: %w", uerr)
	}
	if uc.logs != nil && strings.TrimSpace(task.RequestID) != "" {
		accID := acc.ID
		accName := acc.Name
		tc := trackedCredits
		_ = uc.logs.UpdateByRequestID(sctx, task.RequestID, SunoUsageLogUpdate{
			AccountID:   &accID,
			AccountName: &accName,
			Clips:       finalClips,
			HasClips:    true,
			Credits:     &tc,
		})
	}

	for _, item := range tracked {
		rc := item.remote
		clipID := strings.TrimSpace(rc.ID)
		st := normalizePolledStatus(rc.Status)
		upd := buildClipUpstreamUpdateFromV0(rc, st)

		switch {
		case st == ClipUpstreamComplete && rc.AudioURL != nil && strings.TrimSpace(*rc.AudioURL) != "":
			cost := item.credits
			upd.CreditsUsed = &cost
			updated, cApplied, cerr := uc.clips.UpdateUpstream(sctx, clipID, upd)
			if cerr != nil {
				log.Warn("suno v0 remote clip mark complete failed; falling back to poll", "clip_id", clipID, "err", cerr)
				_ = uc.EnqueueInitialPoll(sctx, clipID)
				continue
			}
			if cApplied {
				uc.emit(sctx, ClipEventUpstreamCompleted, updated)
			}
		case st == ClipUpstreamError:
			stage := ClipErrStageUpstream
			msg := "upstream generation failed"
			if rc.Error != nil && strings.TrimSpace(*rc.Error) != "" {
				msg = strings.TrimSpace(*rc.Error)
			}
			zero := 0
			upd.ErrorStage = &stage
			upd.ErrorMessage = &msg
			upd.CreditsUsed = &zero
			updated, cApplied, cerr := uc.clips.UpdateUpstream(sctx, clipID, upd)
			if cerr != nil {
				log.Warn("suno v0 remote clip mark failed error; falling back to poll", "clip_id", clipID, "err", cerr)
				_ = uc.EnqueueInitialPoll(sctx, clipID)
				continue
			}
			if cApplied {
				uc.emitWithRefund(sctx, ClipEventUpstreamFailed, updated, item.credits)
			}
		default:
			if st != ClipUpstreamSubmitted {
				if _, _, cerr := uc.clips.UpdateUpstream(sctx, clipID, upd); cerr != nil {
					log.Warn("suno v0 remote clip progress update failed", "clip_id", clipID, "err", cerr)
				}
			}
			if perr := uc.EnqueueInitialPoll(sctx, clipID); perr != nil {
				log.Warn("suno v0 remote clip enqueue initial poll failed; sweep will recover", "task_id", task.ID, "clip_id", clipID, "err", perr)
			}
		}
	}
	return nil
}

func applyPolledMetadata(upd *SunoClipUpstreamUpdate, meta *V0AudioMetadata) {
	if upd == nil || meta == nil {
		return
	}
	if meta.Model != nil && strings.TrimSpace(*meta.Model) != "" {
		v := strings.TrimSpace(*meta.Model)
		upd.Model = &v
	}
	if meta.Style != nil && strings.TrimSpace(*meta.Style) != "" {
		v := strings.TrimSpace(*meta.Style)
		upd.Style = &v
	}
	if meta.Lyrics != nil && strings.TrimSpace(*meta.Lyrics) != "" {
		v := strings.TrimSpace(*meta.Lyrics)
		upd.Lyrics = &v
	}
	if meta.Description != nil && strings.TrimSpace(*meta.Description) != "" {
		v := strings.TrimSpace(*meta.Description)
		upd.Description = &v
	}
	if meta.Type != nil && strings.TrimSpace(*meta.Type) != "" {
		v := strings.TrimSpace(*meta.Type)
		upd.ClipType = &v
	}
	if meta.Duration != nil {
		upd.Duration = meta.Duration
	}
}

func buildClipUpstreamUpdateFromV0(rc *V0AudioClipResponse, status string) SunoClipUpstreamUpdate {
	upd := SunoClipUpstreamUpdate{UpstreamStatus: status}
	if rc == nil {
		return upd
	}
	if t := strings.TrimSpace(rc.Title); t != "" {
		upd.Title = &t
	}
	if ca := strings.TrimSpace(rc.CreatedAt); ca != "" {
		upd.UpstreamCreatedAt = &ca
	}
	if rc.AudioURL != nil && strings.TrimSpace(*rc.AudioURL) != "" {
		au := strings.TrimSpace(*rc.AudioURL)
		upd.UpstreamAudioURL = &au
	}
	if rc.CoverImageURL != nil && strings.TrimSpace(*rc.CoverImageURL) != "" {
		cu := strings.TrimSpace(*rc.CoverImageURL)
		upd.UpstreamCoverURL = &cu
	}
	if rc.CoverImageLargeURL != nil && strings.TrimSpace(*rc.CoverImageLargeURL) != "" {
		clu := strings.TrimSpace(*rc.CoverImageLargeURL)
		upd.UpstreamCoverLargeURL = &clu
	}
	applyPolledMetadata(&upd, rc.Metadata)
	return upd
}

func (uc *SunoClipPipelineUsecase) waitForRemotePoll(ctx context.Context, task *SunoTask, payload SunoPollRemoteTaskPayload, cause error) error {
	log.Warn("suno v0 remote task poll waiting for retry", "task_id", task.ID, "upstream_task_id", payload.UpstreamTaskID, "attempt", payload.Attempt, "err", cause)
	waitingFor := sanitizeClientError(cause.Error(), "waiting for upstream task response")
	if uc.pastDeadline(payload.DeadlineAt) {
		uc.MarkRemotePollTimedOut(ctx, task.ID, gaveUp("remote task polling", waitingFor))
		return nil
	}
	_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, SunoTaskUpdate{ErrorMessage: &waitingFor})
	if err := uc.nextRemotePoll(ctx, payload, ComputePollBackoff(payload.Attempt+1)); err != nil {
		return cause
	}
	return nil
}

func (uc *SunoClipPipelineUsecase) nextRemotePoll(ctx context.Context, payload SunoPollRemoteTaskPayload, delay time.Duration) error {
	if uc.queue == nil {
		return nil
	}
	deadline := payload.DeadlineAt
	if deadline.IsZero() {
		deadline = uc.now().Add(uc.currentTuning(ctx).PollTimeout)
	}
	next := payload
	next.Attempt++
	next.DeadlineAt = deadline
	next.FinalAttempt = false
	return uc.queue.EnqueuePollRemoteTask(ctx, next, uc.withinDeadline(deadline, delay))
}

// MarkRemotePollTimedOut marks a v0 remote task unknown/poll_timeout once its
// polling deadline has elapsed without producing clips.
func (uc *SunoClipPipelineUsecase) MarkRemotePollTimedOut(ctx context.Context, taskID uuid.UUID, reason string) {
	if uc == nil || uc.tasks == nil || taskID == uuid.Nil {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	task, err := uc.tasks.Get(sctx, taskID)
	if err != nil || task == nil || task.IsTerminal() {
		return
	}
	uc.failRemoteTask(sctx, task, SunoPollRemoteTaskPayload{TaskID: taskID}, ClipUpstreamUnknown, ClipErrStagePollTimeout, reason, ClipErrStagePollTimeout)
}

func (uc *SunoClipPipelineUsecase) failRemoteTask(
	ctx context.Context,
	task *SunoTask,
	payload SunoPollRemoteTaskPayload,
	status, stage, rawMsg, errCode string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	safeMsg := sanitizeClientError(rawMsg, "upstream generation failed")
	zero := 0
	upd := SunoTaskUpdate{
		Status:       status,
		ErrorStage:   &stage,
		ErrorMessage: &safeMsg,
		CreditsUsed:  &zero,
	}
	if strings.TrimSpace(errCode) != "" {
		upd.Result = &SunoTaskResult{ErrorCode: strings.TrimSpace(errCode)}
	}
	_, applied, err := uc.tasks.UpdateStatus(sctx, task.ID, upd)
	if err != nil || !applied {
		return
	}
	// Release the per-account slot immediately on any terminal failure.
	if uc.state != nil && task.AccountID != nil && *task.AccountID != uuid.Nil {
		_ = uc.state.ReleaseAccountSlot(sctx, *task.AccountID, task.ID.String())
	}
	if uc.keyRepo != nil && task.APIKeyID != uuid.Nil {
		_ = uc.keyRepo.RecordUsage(sctx, task.APIKeyID, false, 0, uc.now())
	}
	if uc.logs != nil && strings.TrimSpace(task.RequestID) != "" {
		failed := UsageStatusFailed
		errType := UsageErrGenerationFailed
		if stage == ClipErrStagePollTimeout || stage == ClipErrStageSubmitUnknown {
			errType = UsageErrUpstreamError
		}
		durMs := uc.now().Sub(task.CreatedAt).Milliseconds()
		if !payload.StartedAt.IsZero() {
			durMs = uc.now().Sub(payload.StartedAt).Milliseconds()
		}
		_ = uc.logs.UpdateByRequestID(sctx, task.RequestID, SunoUsageLogUpdate{
			Status:       &failed,
			ErrorType:    &errType,
			ErrorMessage: &safeMsg,
			Credits:      &zero,
			DurationMs:   &durMs,
		})
	}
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
func ClipMIDINotesObjectKey(clipID string) string  { return "clips/" + clipID + "/notes.json" }

var publishedClipPublicFilenames = map[string]bool{
	"audio.mp3":          true,
	"audio.m4a":          true,
	"audio.ogg":          true,
	"audio.wav":          true,
	"audio_fallback.wav": true,
	"cover.jpg":          true,
	"cover_large.jpg":    true,
	"transcription.mid":  true,
}

// IsPublicClipObjectKey reports whether key is a canonical 3-segment published
// clip artifact (clips/<clipID>/<artifact>) eligible for unsigned public read.
// Private namespaces (files/, voices/, clips/test/<id>/..., clips/<id>/notes.json,
// and non-artifact files) always return false.
func IsPublicClipObjectKey(key string) bool {
	segs, err := ValidateLocalPathSegments(key, false)
	if err != nil || len(segs) != 3 || segs[0] != "clips" {
		return false
	}
	return publishedClipPublicFilenames[segs[2]]
}

// EstimateClipCredits returns Suno's deterministic per-clip credit cost.
func EstimateClipCredits(operation, _ string) int {
	switch operation {
	case "generate", "cover", "extend", "infill", "add_vocals", "add_instrumental":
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

func audioExtFromObjectKey(objectKey string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimSpace(objectKey)), "."))
	if ext == "" {
		return "mp3"
	}
	return ext
}

// sanitizeClientError scrubs internal infrastructure details (Postgres, Redis,
// MinIO/S3, proxy URLs, sockets, auth tokens) before storing an error message
// into client-visible Task.ErrorMessage or Clip.ErrorMessage fields.
func sanitizeClientError(raw, fallback string) string {
	msg := trimErr(raw)
	if msg == "" {
		return fallback
	}
	lower := strings.ToLower(msg)
	internalMarkers := []string{
		"pgx", "pq:", "postgres", "sql:", "sqlstate", "ent:", "database",
		"deadlock", "constraint", "relation \"", "column \"",
		"redis", "minio", "s3", "object store", "object storage",
		"upload clip audio", "storage is down",
		"dial tcp", "dial udp", "lookup ", "connection refused",
		"connection reset", "broken pipe", "i/o timeout", " eof",
		"tls:", "x509:", "socks5", "proxy", "http://", "https://",
		"127.0.0.1", "localhost", "::1",
		"context deadline exceeded", "context canceled",
		"clerk", "jwt", "__client", "no token", "refresh token",
		"access token", "decrypt",
		// Which cloning provider the gateway pays is its own business; why
		// it refused a sample is the client's to know.
		"voice provider", "siliconflow", "volcengine", "openspeech",
	}
	for _, marker := range internalMarkers {
		if strings.Contains(lower, marker) {
			return fallback
		}
	}
	return msg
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

package biz

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	acev1 "github.com/flymuxdotdev/suno2api-go/api/ace/v1"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	TaskAceSubmitClip        = "ace:submit_clip"
	TaskAcePollClip          = "ace:poll_clip"
	TaskAceMediaIngest       = "ace:media_ingest"
	TaskAceSweepClips        = "ace:sweep_clips"
	TaskAceKeepaliveAccounts = "ace:keepalive_accounts"
	TaskAcePollUpload        = "ace:poll_upload"
	TaskAcePollStems         = "ace:poll_stems"
	TaskAcePollTranscribe    = "ace:poll_transcribe"
	TaskAceExportMIDI        = "ace:export_midi"

	AceUploadKindAudio   = "audio"
	AceUploadKindSheet   = "sheet"
	AceUploadKindMedia   = "media"
	AceUploadKindStepRef = "step_ref"

	AceUploadStatusUploading  = "uploading"
	AceUploadStatusProcessing = "processing"
	AceUploadStatusReady      = "ready"
	AceUploadStatusError      = "error"

	acePollInitialDelay = 4 * time.Second
	acePollMaxDelay     = 12 * time.Second
	acePollMaxAttempts  = 90 // ~12 minutes max
	aceSubmitTimeout    = 3 * time.Minute
	aceStaleClipTimeout = 20 * time.Minute
	acePresignTTL       = time.Hour
	aceSweepBatch       = 200
)

var (
	ErrAceTaskNotFound = kerrors.NotFound(acev1.AceErrorReason_ACE_TASK_NOT_FOUND.String(), "ACE Music task not found")
	ErrAceClipNotFound = kerrors.NotFound(acev1.AceErrorReason_ACE_CLIP_NOT_FOUND.String(), "ACE Music clip not found")
)

// AceTaskStemTrack records one separated stem track stored in ObjectStore.
type AceTaskStemTrack struct {
	ID        string
	Type      string
	ObjectKey string
	Duration  *float64
	Empty     bool
}

// AceTaskStemsResult records stem separation output stored on an AceTask.
type AceTaskStemsResult struct {
	SourceAudioID string
	Mode          string
	Tracks        []AceTaskStemTrack
}

// AceTaskScoreResult records score transcription output stored on an AceTask.
type AceTaskScoreResult struct {
	SourceAudioID string
	ABC           string
	BPM           *float64
	Seconds       *float64
	Offset        *float64
	ScoreJSON     string
}

// AceTaskMIDIResult records an exported MIDI or MusicXML file stored in ObjectStore.
type AceTaskMIDIResult struct {
	SourceAudioID string
	Format        string // "midi" or "musicxml"
	ObjectKey     string
	Filename      string
}

// AceTaskResult holds typed non-clip results for stems, transcribe, and midi tasks.
type AceTaskResult struct {
	Stems *AceTaskStemsResult
	Score *AceTaskScoreResult
	MIDI  *AceTaskMIDIResult
}

// AceTask tracks an asynchronous ACE Music generation or derivative task.
type AceTask struct {
	ID               uuid.UUID
	RequestID        string
	APIKeyID         uuid.UUID
	AccountID        *uuid.UUID
	Operation        string
	Model            string
	Status           string
	ErrorStage       string
	ErrorMessage     string
	CreditsUsed      int
	Result           *AceTaskResult
	SubmitDeadlineAt *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// AceUpload tracks a file uploaded to ACE Music with its owning account.
type AceUpload struct {
	ID           uuid.UUID
	APIKeyID     uuid.UUID
	AccountID    uuid.UUID
	Kind         string // "audio", "sheet", "media", "step_ref"
	Status       string // "uploading", "processing", "ready", "error"
	Filename     string
	Title        string
	ContentType  string
	Size         int64
	UpstreamID   string
	UpstreamURL  string
	ObjectKey    string
	Duration     *float64
	Lyrics       string
	ABC          string
	ErrorMessage string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type AceUploadUpdate struct {
	Status       string
	UpstreamID   *string
	UpstreamURL  *string
	ObjectKey    *string
	Title        *string
	Duration     *float64
	Lyrics       *string
	ABC          *string
	ErrorMessage *string
}

type AceUploadRepo interface {
	Create(ctx context.Context, u *AceUpload) error
	Get(ctx context.Context, id uuid.UUID) (*AceUpload, error)
	GetByUpstreamID(ctx context.Context, upstreamID string) (*AceUpload, error)
	Update(ctx context.Context, id uuid.UUID, upd AceUploadUpdate) (*AceUpload, error)
}

// AceClip tracks an asynchronously generated ACE Music song clip.
type AceClip struct {
	ID                uuid.UUID
	ClipID            string
	TaskID            *uuid.UUID
	AccountID         uuid.UUID
	APIKeyID          uuid.UUID
	RequestID         string
	Operation         string
	UpstreamStatus    string
	MediaStatus       string
	ErrorStage        string
	ErrorMessage      string
	Title             string
	Model             string
	Style             string
	Lyrics            string
	Description       string
	Duration          *float64
	SongURL           string
	UpstreamCreatedAt string
	UpstreamAudioURL  string
	UpstreamCoverURL  string
	AudioObjectKey    string
	CoverObjectKey    string
	WAVObjectKey      string
	CreditsUsed       int
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// ClientVisibleStatus gates "complete" until media is stored locally.
func (c *AceClip) ClientVisibleStatus() string {
	if c == nil {
		return ClipUpstreamSubmitted
	}
	switch c.UpstreamStatus {
	case ClipUpstreamComplete:
		switch c.MediaStatus {
		case ClipMediaReady:
			return ClipUpstreamComplete
		case ClipMediaFailed:
			return ClipUpstreamError
		default:
			return ClipUpstreamStreaming
		}
	case ClipUpstreamError, ClipUpstreamUnknown:
		return ClipUpstreamError
	case ClipUpstreamStreaming, ClipUpstreamQueued, ClipUpstreamSubmitted:
		return c.UpstreamStatus
	default:
		return ClipUpstreamQueued
	}
}

type AceTaskUpdate struct {
	Status       string
	AccountID    *uuid.UUID
	ErrorStage   *string
	ErrorMessage *string
	CreditsUsed  *int
	Result       *AceTaskResult
}

type AceClipUpstreamUpdate struct {
	UpstreamStatus   string
	ErrorStage       *string
	ErrorMessage     *string
	Title            *string
	Model            *string
	Style            *string
	Lyrics           *string
	Description      *string
	Duration         *float64
	SongURL          *string
	UpstreamAudioURL *string
	UpstreamCoverURL *string
}

type AceClipMediaUpdate struct {
	MediaStatus    string
	ErrorStage     *string
	ErrorMessage   *string
	AudioObjectKey *string
	CoverObjectKey *string
	WAVObjectKey   *string
}

type AceTaskRepo interface {
	Create(ctx context.Context, t *AceTask) error
	Get(ctx context.Context, id uuid.UUID) (*AceTask, error)
	MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*AceTask, bool, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, upd AceTaskUpdate) (*AceTask, bool, error)
	ListStaleSubmitted(ctx context.Context, now time.Time, limit int) ([]*AceTask, error)
}

type AceClipRepo interface {
	UpsertSubmitted(ctx context.Context, c *AceClip) error
	GetByClipID(ctx context.Context, clipID string) (*AceClip, error)
	ListByTaskID(ctx context.Context, taskID uuid.UUID) ([]*AceClip, error)
	UpdateUpstream(ctx context.Context, clipID string, upd AceClipUpstreamUpdate) (*AceClip, bool, error)
	UpdateMedia(ctx context.Context, clipID string, upd AceClipMediaUpdate) (*AceClip, bool, error)
	ListStalePending(ctx context.Context, olderThan time.Time, limit int) ([]*AceClip, error)
}

type AceSubmitClipPayload struct {
	TaskID    uuid.UUID           `json:"task_id"`
	RequestID string              `json:"request_id"`
	APIKeyID  uuid.UUID           `json:"api_key_id"`
	GroupID   *uuid.UUID          `json:"group_id,omitempty"`
	AccountID *uuid.UUID          `json:"account_id,omitempty"`
	Operation string              `json:"operation,omitempty"`
	Input     AceCreateAudioInput `json:"input"`
}

type AcePollClipPayload struct {
	ClipID  string `json:"clip_id"`
	Attempt int    `json:"attempt"`
}

type AceMediaIngestPayload struct {
	ClipID string `json:"clip_id"`
}

type AcePollUploadPayload struct {
	UploadID uuid.UUID `json:"upload_id"`
	Attempt  int       `json:"attempt"`
}

type AcePollStemsPayload struct {
	TaskID    uuid.UUID `json:"task_id"`
	ClipID    string    `json:"clip_id"`
	AccountID uuid.UUID `json:"account_id"`
	Mode      string    `json:"mode"`
	Attempt   int       `json:"attempt"`
}

type AcePollTranscribePayload struct {
	TaskID    uuid.UUID `json:"task_id"`
	ClipID    string    `json:"clip_id"`
	AccountID uuid.UUID `json:"account_id"`
	Attempt   int       `json:"attempt"`
}

type AceExportMIDIPayload struct {
	TaskID    uuid.UUID `json:"task_id"`
	ClipID    string    `json:"clip_id"`
	AccountID uuid.UUID `json:"account_id"`
	Format    string    `json:"format"` // "midi" or "musicxml"
	Attempt   int       `json:"attempt"`
	Started   bool      `json:"started,omitempty"`
}

type AceClipQueue interface {
	EnqueueSubmit(ctx context.Context, p AceSubmitClipPayload) error
	EnqueuePoll(ctx context.Context, p AcePollClipPayload, delay time.Duration) error
	EnqueueMediaIngest(ctx context.Context, p AceMediaIngestPayload) error
	EnqueuePollUpload(ctx context.Context, p AcePollUploadPayload, delay time.Duration) error
	EnqueuePollStems(ctx context.Context, p AcePollStemsPayload, delay time.Duration) error
	EnqueuePollTranscribe(ctx context.Context, p AcePollTranscribePayload, delay time.Duration) error
	EnqueueExportMIDI(ctx context.Context, p AceExportMIDIPayload, delay time.Duration) error
}

// AceClipPipelineUsecase polls upstream ACE Music tasks and ingests completed
// audio, cover art, stems, scores, and MIDI/MusicXML into ObjectStore.
type AceClipPipelineUsecase struct {
	clips    AceClipRepo
	tasks    AceTaskRepo
	uploads  AceUploadRepo
	queue    AceClipQueue
	store    ObjectStore
	accounts *AceAccountUsecase
	proxies  *SunoProxyUsecase
	client   AceUpstreamClient
}

func NewAceClipPipelineUsecase(
	clips AceClipRepo,
	tasks AceTaskRepo,
	queue AceClipQueue,
	store ObjectStore,
	accounts *AceAccountUsecase,
	proxies *SunoProxyUsecase,
	client AceUpstreamClient,
) *AceClipPipelineUsecase {
	return &AceClipPipelineUsecase{
		clips:    clips,
		tasks:    tasks,
		queue:    queue,
		store:    store,
		accounts: accounts,
		proxies:  proxies,
		client:   client,
	}
}

func (uc *AceClipPipelineUsecase) UseUploads(uploads AceUploadRepo) {
	uc.uploads = uploads
}

func (uc *AceClipPipelineUsecase) GetClip(ctx context.Context, clipID string) (*AceClip, error) {
	return uc.clips.GetByClipID(ctx, clipID)
}

func (uc *AceClipPipelineUsecase) GetTaskWithClips(ctx context.Context, taskID uuid.UUID) (*AceTask, []*AceClip, error) {
	task, err := uc.tasks.Get(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	clips, err := uc.clips.ListByTaskID(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	return task, clips, nil
}

// PresignClipURLs returns locally signed URLs for stored audio and cover art.
func (uc *AceClipPipelineUsecase) PresignClipURLs(ctx context.Context, c *AceClip) (audioURL, coverURL string) {
	if c == nil || uc.store == nil {
		return "", ""
	}
	if c.AudioObjectKey != "" {
		filename := aceDownloadFilename(c.Title, c.ClipID, ".mp3")
		if u, err := uc.store.PresignGet(ctx, c.AudioObjectKey, acePresignTTL, filename); err == nil {
			audioURL = u
		}
	}
	if c.CoverObjectKey != "" {
		if u, err := uc.store.PresignGet(ctx, c.CoverObjectKey, acePresignTTL, ""); err == nil {
			coverURL = u
		}
	}
	return audioURL, coverURL
}

// PresignObjectURL returns a locally signed download URL for an arbitrary ACE
// ObjectStore key (stems, MIDI, MusicXML) together with its expiry timestamp.
func (uc *AceClipPipelineUsecase) PresignObjectURL(ctx context.Context, objectKey, filename string) (string, string) {
	if uc.store == nil || strings.TrimSpace(objectKey) == "" {
		return "", ""
	}
	u, err := uc.store.PresignGet(ctx, objectKey, acePresignTTL, filename)
	if err != nil {
		return "", ""
	}
	return u, time.Now().UTC().Add(acePresignTTL).Format(time.RFC3339)
}

// PollUpload polls an uploaded audio library item or sheet music context until
// ACE Music finishes transcribing/parsing it.
func (uc *AceClipPipelineUsecase) PollUpload(ctx context.Context, p AcePollUploadPayload) error {
	if uc.uploads == nil {
		return nil
	}
	up, err := uc.uploads.Get(ctx, p.UploadID)
	if err != nil {
		if errors.Is(err, ErrAceUploadNotFound) {
			return nil
		}
		return err
	}
	if up.Status == AceUploadStatusReady || up.Status == AceUploadStatusError {
		return nil
	}
	if p.Attempt >= acePollMaxAttempts {
		msg := "upload processing timed out"
		_, _ = uc.uploads.Update(ctx, up.ID, AceUploadUpdate{
			Status:       AceUploadStatusError,
			ErrorMessage: &msg,
		})
		return nil
	}

	tok, acc, err := uc.accounts.AccessToken(ctx, up.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	switch up.Kind {
	case AceUploadKindSheet:
		ctxRes, gerr := uc.client.GetContext(ctx, proxyURL, tok, up.UpstreamID)
		if gerr != nil {
			var uerr *AceUpstreamError
			if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
				tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, up.AccountID)
				if err == nil {
					ctxRes, gerr = uc.client.GetContext(ctx, proxyURL, tok, up.UpstreamID)
				}
			}
		}
		if gerr != nil {
			if uc.queue != nil {
				return uc.queue.EnqueuePollUpload(ctx, AcePollUploadPayload{UploadID: up.ID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
			}
			return gerr
		}
		switch strings.ToLower(strings.TrimSpace(ctxRes.Status)) {
		case "succeeded", "complete", "completed", "done":
			upd := AceUploadUpdate{Status: AceUploadStatusReady}
			if ctxRes.Title != "" {
				upd.Title = &ctxRes.Title
			}
			if ctxRes.Lyrics != "" {
				upd.Lyrics = &ctxRes.Lyrics
			}
			if ctxRes.ABC != "" {
				upd.ABC = &ctxRes.ABC
			}
			_, err = uc.uploads.Update(ctx, up.ID, upd)
			return err
		case "failed", "error":
			msg := ctxRes.Error
			if msg == "" {
				msg = "sheet music parsing failed"
			}
			_, err = uc.uploads.Update(ctx, up.ID, AceUploadUpdate{
				Status:       AceUploadStatusError,
				ErrorMessage: &msg,
			})
			return err
		default:
			if uc.queue != nil {
				return uc.queue.EnqueuePollUpload(ctx, AcePollUploadPayload{UploadID: up.ID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
			}
			return nil
		}

	case AceUploadKindAudio:
		song, gerr := uc.client.GetSong(ctx, proxyURL, tok, up.UpstreamID)
		if gerr != nil {
			var uerr *AceUpstreamError
			if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
				tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, up.AccountID)
				if err == nil {
					song, gerr = uc.client.GetSong(ctx, proxyURL, tok, up.UpstreamID)
				}
			}
		}
		if gerr != nil {
			if uc.queue != nil {
				return uc.queue.EnqueuePollUpload(ctx, AcePollUploadPayload{UploadID: up.ID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
			}
			return gerr
		}
		st := mapAceUpstreamStatus(song.Status)
		if st == ClipUpstreamError {
			msg := song.Error
			if msg == "" {
				msg = "audio upload transcription failed"
			}
			_, err = uc.uploads.Update(ctx, up.ID, AceUploadUpdate{
				Status:       AceUploadStatusError,
				ErrorMessage: &msg,
			})
			return err
		}
		if st == ClipUpstreamComplete && !strings.EqualFold(song.ScoreStatus, "pending") {
			upd := AceUploadUpdate{Status: AceUploadStatusReady}
			if song.Title != "" {
				upd.Title = &song.Title
			}
			if song.Duration != nil {
				upd.Duration = song.Duration
			}
			if song.Lyrics != "" {
				upd.Lyrics = &song.Lyrics
			}
			if song.ABC != "" {
				upd.ABC = &song.ABC
			} else if song.HasScore {
				if abc, serr := uc.client.GetScore(ctx, proxyURL, tok, up.UpstreamID); serr == nil && strings.TrimSpace(abc) != "" {
					upd.ABC = &abc
				}
			}
			if song.LocalAudio != "" {
				upd.UpstreamURL = &song.LocalAudio
			}
			_, err = uc.uploads.Update(ctx, up.ID, upd)
			return err
		}
		if uc.queue != nil {
			return uc.queue.EnqueuePollUpload(ctx, AcePollUploadPayload{UploadID: up.ID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
		}
		return nil

	default:
		_, err = uc.uploads.Update(ctx, up.ID, AceUploadUpdate{Status: AceUploadStatusReady})
		return err
	}
}

// PollStems polls GET /api/songs/{clipID} until stems[mode] finishes, downloads
// each non-empty track into ObjectStore, and settles the AceTask.
func (uc *AceClipPipelineUsecase) PollStems(ctx context.Context, p AcePollStemsPayload) error {
	task, err := uc.tasks.Get(ctx, p.TaskID)
	if err != nil {
		if errors.Is(err, ErrAceTaskNotFound) {
			return nil
		}
		return err
	}
	if task.Status == ClipUpstreamComplete || task.Status == ClipUpstreamError {
		return nil
	}
	if p.Attempt >= acePollMaxAttempts {
		stage := ClipErrStagePollTimeout
		msg := "stems separation timed out while polling"
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}

	tok, acc, err := uc.accounts.AccessToken(ctx, p.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	song, gerr := uc.client.GetSong(ctx, proxyURL, tok, p.ClipID)
	if gerr != nil {
		var uerr *AceUpstreamError
		if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, p.AccountID)
			if err == nil {
				song, gerr = uc.client.GetSong(ctx, proxyURL, tok, p.ClipID)
			}
		}
	}
	if gerr != nil {
		if uc.queue != nil {
			return uc.queue.EnqueuePollStems(ctx, AcePollStemsPayload{
				TaskID: p.TaskID, ClipID: p.ClipID, AccountID: p.AccountID, Mode: p.Mode, Attempt: p.Attempt + 1,
			}, aceNextPollDelay(p.Attempt+1))
		}
		return gerr
	}

	group, ok := song.Stems[p.Mode]
	if !ok || strings.EqualFold(group.Status, "running") || strings.EqualFold(group.Status, "pending") || strings.EqualFold(group.Status, "queued") {
		if uc.queue != nil {
			return uc.queue.EnqueuePollStems(ctx, AcePollStemsPayload{
				TaskID: p.TaskID, ClipID: p.ClipID, AccountID: p.AccountID, Mode: p.Mode, Attempt: p.Attempt + 1,
			}, aceNextPollDelay(p.Attempt+1))
		}
		return nil
	}
	if strings.EqualFold(group.Status, "failed") || strings.EqualFold(group.Status, "error") {
		stage := ClipErrStageUpstream
		msg := group.Error
		if msg == "" {
			msg = "upstream stems separation failed"
		}
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}

	// Done: ingest every non-empty stem track into ObjectStore.
	tracks := make([]AceTaskStemTrack, 0, len(group.Tracks))
	for _, t := range group.Tracks {
		rec := AceTaskStemTrack{
			ID:       t.ID,
			Type:     t.Type,
			Duration: t.Duration,
			Empty:    t.Empty,
		}
		if !t.Empty && strings.TrimSpace(t.LocalAudio) != "" && uc.store != nil {
			raw, ct, derr := uc.client.FetchMedia(ctx, proxyURL, tok, t.LocalAudio)
			if derr != nil {
				var uerr *AceUpstreamError
				if errors.As(derr, &uerr) && uerr.StatusCode == 401 {
					if tok2, _, rerr := uc.accounts.ForceRefreshAccessToken(ctx, p.AccountID); rerr == nil {
						tok = tok2
						raw, ct, derr = uc.client.FetchMedia(ctx, proxyURL, tok, t.LocalAudio)
					}
				}
			}
			if derr != nil || len(raw) == 0 {
				stage := ClipErrStageMediaIngest
				msg := "failed to download stem audio track"
				if derr != nil {
					msg = derr.Error()
				}
				_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
					Status:       ClipUpstreamError,
					ErrorStage:   &stage,
					ErrorMessage: &msg,
				})
				return nil
			}
			if ct == "" {
				ct = "audio/mpeg"
			}
			key := path.Join("ace/stems", p.ClipID, p.Mode, t.ID+".mp3")
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw)), ct); perr != nil {
				return fmt.Errorf("store ace stem: %w", perr)
			}
			rec.ObjectKey = key
		}
		tracks = append(tracks, rec)
	}

	_, _, err = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
		Status: ClipUpstreamComplete,
		Result: &AceTaskResult{
			Stems: &AceTaskStemsResult{
				SourceAudioID: p.ClipID,
				Mode:          p.Mode,
				Tracks:        tracks,
			},
		},
	})
	return err
}

// PollTranscribe polls GET /api/songs/{clipID} until score transcription finishes,
// fetches ABC notation and /api/melody metadata, and settles the AceTask.
func (uc *AceClipPipelineUsecase) PollTranscribe(ctx context.Context, p AcePollTranscribePayload) error {
	task, err := uc.tasks.Get(ctx, p.TaskID)
	if err != nil {
		if errors.Is(err, ErrAceTaskNotFound) {
			return nil
		}
		return err
	}
	if task.Status == ClipUpstreamComplete || task.Status == ClipUpstreamError {
		return nil
	}
	if p.Attempt >= acePollMaxAttempts {
		stage := ClipErrStagePollTimeout
		msg := "transcription timed out while polling"
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}

	tok, acc, err := uc.accounts.AccessToken(ctx, p.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	song, gerr := uc.client.GetSong(ctx, proxyURL, tok, p.ClipID)
	if gerr != nil {
		var uerr *AceUpstreamError
		if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, p.AccountID)
			if err == nil {
				song, gerr = uc.client.GetSong(ctx, proxyURL, tok, p.ClipID)
			}
		}
	}
	if gerr != nil {
		if uc.queue != nil {
			return uc.queue.EnqueuePollTranscribe(ctx, AcePollTranscribePayload{
				TaskID: p.TaskID, ClipID: p.ClipID, AccountID: p.AccountID, Attempt: p.Attempt + 1,
			}, aceNextPollDelay(p.Attempt+1))
		}
		return gerr
	}

	if strings.EqualFold(song.ScoreStatus, "failed") && !song.HasScore {
		stage := ClipErrStageUpstream
		msg := "upstream score transcription failed"
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}
	if !song.HasScore || strings.EqualFold(song.ScoreStatus, "pending") {
		if uc.queue != nil {
			return uc.queue.EnqueuePollTranscribe(ctx, AcePollTranscribePayload{
				TaskID: p.TaskID, ClipID: p.ClipID, AccountID: p.AccountID, Attempt: p.Attempt + 1,
			}, aceNextPollDelay(p.Attempt+1))
		}
		return nil
	}

	abc := song.ABC
	if abc == "" {
		if got, serr := uc.client.GetScore(ctx, proxyURL, tok, p.ClipID); serr == nil {
			abc = got
		}
	}
	scoreRes := &AceTaskScoreResult{
		SourceAudioID: p.ClipID,
		ABC:           abc,
	}
	if mel, merr := uc.client.GetMelody(ctx, proxyURL, tok, p.ClipID); merr == nil && mel != nil {
		scoreRes.BPM = mel.BPM
		scoreRes.Seconds = mel.Seconds
		scoreRes.Offset = mel.Offset
		scoreRes.ScoreJSON = mel.ScoreJSON
	}

	_, _, err = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
		Status: ClipUpstreamComplete,
		Result: &AceTaskResult{Score: scoreRes},
	})
	return err
}

// ExportMIDI exports either a full arrangement MIDI (/api/songs/{id}/download?kind=full)
// or MusicXML (/api/score.musicxml?id={id}) into ObjectStore and settles the AceTask.
func (uc *AceClipPipelineUsecase) ExportMIDI(ctx context.Context, p AceExportMIDIPayload) error {
	task, err := uc.tasks.Get(ctx, p.TaskID)
	if err != nil {
		if errors.Is(err, ErrAceTaskNotFound) {
			return nil
		}
		return err
	}
	if task.Status == ClipUpstreamComplete || task.Status == ClipUpstreamError {
		return nil
	}
	if p.Attempt >= acePollMaxAttempts {
		stage := ClipErrStagePollTimeout
		msg := "MIDI export timed out"
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}

	tok, acc, err := uc.accounts.AccessToken(ctx, p.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	format := strings.ToLower(strings.TrimSpace(p.Format))
	if format == "" {
		format = "midi"
	}

	if format == "musicxml" {
		raw, gerr := uc.client.GetMusicXML(ctx, proxyURL, tok, p.ClipID)
		if gerr != nil {
			var uerr *AceUpstreamError
			if errors.As(gerr, &uerr) && uerr.StatusCode == 401 {
				tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, p.AccountID)
				if err == nil {
					raw, gerr = uc.client.GetMusicXML(ctx, proxyURL, tok, p.ClipID)
				}
			}
		}
		if gerr != nil {
			stage := ClipErrStageUpstream
			msg := gerr.Error()
			if isAcePlanRequired(gerr) {
				msg = "MusicXML export requires a paid ACE Music plan (plan_required)"
			}
			_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
				Status:       ClipUpstreamError,
				ErrorStage:   &stage,
				ErrorMessage: &msg,
			})
			return nil
		}
		key := path.Join("ace/midi", p.ClipID+".musicxml")
		if uc.store != nil {
			if _, perr := uc.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw)), "application/vnd.recordare.musicxml+xml"); perr != nil {
				return fmt.Errorf("store ace musicxml: %w", perr)
			}
		}
		_, _, err = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status: ClipUpstreamComplete,
			Result: &AceTaskResult{
				MIDI: &AceTaskMIDIResult{
					SourceAudioID: p.ClipID,
					Format:        "musicxml",
					ObjectKey:     key,
					Filename:      p.ClipID + ".musicxml",
				},
			},
		})
		return err
	}

	// Default: full arrangement MIDI via POST / GET /api/songs/{id}/download?kind=full.
	dl, derr := uc.client.RequestSongDownload(ctx, proxyURL, tok, p.ClipID, "full", p.Started)
	if derr != nil {
		var uerr *AceUpstreamError
		if errors.As(derr, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, p.AccountID)
			if err == nil {
				dl, derr = uc.client.RequestSongDownload(ctx, proxyURL, tok, p.ClipID, "full", p.Started)
			}
		}
	}
	if derr != nil {
		stage := ClipErrStageUpstream
		msg := derr.Error()
		if isAcePlanRequired(derr) {
			msg = "MIDI export requires a paid ACE Music plan (plan_required)"
		}
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}
	if !dl.Ready {
		if uc.queue != nil {
			return uc.queue.EnqueueExportMIDI(ctx, AceExportMIDIPayload{
				TaskID: p.TaskID, ClipID: p.ClipID, AccountID: p.AccountID, Format: format, Attempt: p.Attempt + 1, Started: true,
			}, aceNextPollDelay(p.Attempt+1))
		}
		return nil
	}

	raw, ct, ferr := uc.client.FetchMedia(ctx, proxyURL, tok, dl.URL)
	if ferr != nil || len(raw) == 0 {
		stage := ClipErrStageMediaIngest
		msg := "failed to download exported MIDI file"
		if ferr != nil {
			msg = ferr.Error()
		}
		_, _, _ = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		return nil
	}
	if ct == "" {
		ct = "audio/midi"
	}
	key := path.Join("ace/midi", p.ClipID+".mid")
	if uc.store != nil {
		if _, perr := uc.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw)), ct); perr != nil {
			return fmt.Errorf("store ace midi: %w", perr)
		}
	}
	_, _, err = uc.tasks.UpdateStatus(ctx, task.ID, AceTaskUpdate{
		Status: ClipUpstreamComplete,
		Result: &AceTaskResult{
			MIDI: &AceTaskMIDIResult{
				SourceAudioID: p.ClipID,
				Format:        "midi",
				ObjectKey:     key,
				Filename:      p.ClipID + ".mid",
			},
		},
	})
	return err
}

// FailTask marks a non-terminal ACE task as errored when its asynq job exhausts retries.
func (uc *AceClipPipelineUsecase) FailTask(ctx context.Context, taskID uuid.UUID, stage, errMsg string) {
	if taskID == uuid.Nil || uc.tasks == nil {
		return
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = "background task failed after retries"
	}
	_, _, _ = uc.tasks.UpdateStatus(ctx, taskID, AceTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &errMsg,
	})
}

// FailClipMedia marks a clip's media ingestion as failed and reconciles its parent task.
func (uc *AceClipPipelineUsecase) FailClipMedia(ctx context.Context, clipID, errMsg string) {
	if strings.TrimSpace(clipID) == "" || uc.clips == nil {
		return
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = "media ingestion failed after retries"
	}
	stage := ClipErrStageMediaIngest
	clip, _, err := uc.clips.UpdateMedia(ctx, clipID, AceClipMediaUpdate{
		MediaStatus:  ClipMediaFailed,
		ErrorStage:   &stage,
		ErrorMessage: &errMsg,
	})
	if err == nil && clip != nil {
		uc.reconcileTask(ctx, clip.TaskID)
	}
}

// FailUpload marks a non-terminal ACE upload as errored when polling exhausts retries.
func (uc *AceClipPipelineUsecase) FailUpload(ctx context.Context, uploadID uuid.UUID, errMsg string) {
	if uploadID == uuid.Nil || uc.uploads == nil {
		return
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = "upload processing failed after retries"
	}
	_, _ = uc.uploads.Update(ctx, uploadID, AceUploadUpdate{
		Status:       AceUploadStatusError,
		ErrorMessage: &errMsg,
	})
}

func (uc *AceClipPipelineUsecase) PollClip(ctx context.Context, p AcePollClipPayload) error {
	clip, err := uc.clips.GetByClipID(ctx, p.ClipID)
	if err != nil {
		if errors.Is(err, ErrAceClipNotFound) {
			return nil
		}
		return err
	}
	if clip.UpstreamStatus == ClipUpstreamComplete || clip.UpstreamStatus == ClipUpstreamError {
		if clip.UpstreamStatus == ClipUpstreamComplete && clip.MediaStatus == ClipMediaPending && uc.queue != nil {
			_ = uc.queue.EnqueueMediaIngest(ctx, AceMediaIngestPayload{ClipID: clip.ClipID})
		}
		return nil
	}

	if p.Attempt >= acePollMaxAttempts {
		stage := ClipErrStagePollTimeout
		msg := "upstream generation timed out while polling"
		_, _, _ = uc.clips.UpdateUpstream(ctx, clip.ClipID, AceClipUpstreamUpdate{
			UpstreamStatus: ClipUpstreamError,
			ErrorStage:     &stage,
			ErrorMessage:   &msg,
		})
		uc.reconcileTask(ctx, clip.TaskID)
		return nil
	}

	tok, acc, err := uc.accounts.AccessToken(ctx, clip.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	song, err := uc.client.GetSong(ctx, proxyURL, tok, clip.ClipID)
	if err != nil {
		var uerr *AceUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, clip.AccountID)
			if err != nil {
				return err
			}
			song, err = uc.client.GetSong(ctx, proxyURL, tok, clip.ClipID)
		}
	}
	if err != nil {
		if uc.queue != nil {
			return uc.queue.EnqueuePoll(ctx, AcePollClipPayload{ClipID: clip.ClipID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
		}
		return err
	}

	mapped := mapAceUpstreamStatus(song.Status)
	upd := AceClipUpstreamUpdate{
		UpstreamStatus: mapped,
	}
	if song.Title != "" {
		upd.Title = &song.Title
	}
	if song.Model != "" {
		upd.Model = &song.Model
	}
	if song.Style != "" {
		upd.Style = &song.Style
	}
	if song.Lyrics != "" {
		upd.Lyrics = &song.Lyrics
	}
	if song.Description != "" {
		upd.Description = &song.Description
	}
	if song.Duration != nil {
		upd.Duration = song.Duration
	}
	if song.LocalAudio != "" {
		upd.UpstreamAudioURL = &song.LocalAudio
	}
	if song.LocalCover != "" {
		upd.UpstreamCoverURL = &song.LocalCover
	}
	if song.Slug != "" {
		su := "https://acemusic.ai/song/" + song.Slug
		upd.SongURL = &su
	}
	if mapped == ClipUpstreamError {
		stage := ClipErrStageUpstream
		msg := song.Error
		if msg == "" {
			msg = "upstream generation failed"
		}
		upd.ErrorStage = &stage
		upd.ErrorMessage = &msg
	}

	_, _, err = uc.clips.UpdateUpstream(ctx, clip.ClipID, upd)
	if err != nil {
		return err
	}

	switch mapped {
	case ClipUpstreamComplete:
		if uc.queue != nil {
			return uc.queue.EnqueueMediaIngest(ctx, AceMediaIngestPayload{ClipID: clip.ClipID})
		}
		return uc.IngestMedia(ctx, AceMediaIngestPayload{ClipID: clip.ClipID})
	case ClipUpstreamError:
		uc.reconcileTask(ctx, clip.TaskID)
		return nil
	default:
		if uc.queue != nil {
			return uc.queue.EnqueuePoll(ctx, AcePollClipPayload{ClipID: clip.ClipID, Attempt: p.Attempt + 1}, aceNextPollDelay(p.Attempt+1))
		}
		return nil
	}
}

func (uc *AceClipPipelineUsecase) IngestMedia(ctx context.Context, p AceMediaIngestPayload) error {
	clip, err := uc.clips.GetByClipID(ctx, p.ClipID)
	if err != nil {
		if errors.Is(err, ErrAceClipNotFound) {
			return nil
		}
		return err
	}
	if clip.MediaStatus == ClipMediaReady {
		uc.reconcileTask(ctx, clip.TaskID)
		return nil
	}

	_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, AceClipMediaUpdate{MediaStatus: ClipMediaProcessing})

	tok, acc, err := uc.accounts.AccessToken(ctx, clip.AccountID)
	if err != nil {
		return err
	}
	proxyURL, err := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
	if err != nil {
		return err
	}

	audioPath := strings.TrimSpace(clip.UpstreamAudioURL)
	if audioPath == "" {
		audioPath = "/data/" + clip.ClipID + ".mp3"
	}
	audioBytes, contentType, err := uc.client.FetchMedia(ctx, proxyURL, tok, audioPath)
	if err != nil {
		var uerr *AceUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.accounts.ForceRefreshAccessToken(ctx, clip.AccountID)
			if err == nil {
				audioBytes, contentType, err = uc.client.FetchMedia(ctx, proxyURL, tok, audioPath)
			}
		}
	}
	if err != nil || len(audioBytes) == 0 {
		stage := ClipErrStageMediaIngest
		msg := "failed to download upstream audio"
		if err != nil {
			msg = err.Error()
		}
		_, _, _ = uc.clips.UpdateMedia(ctx, clip.ClipID, AceClipMediaUpdate{
			MediaStatus:  ClipMediaFailed,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		})
		uc.reconcileTask(ctx, clip.TaskID)
		return nil
	}
	if contentType == "" {
		contentType = "audio/mpeg"
	}

	var audioKey, coverKey string
	if uc.store != nil {
		audioKey = path.Join("ace/clips", clip.ClipID+".mp3")
		if _, err := uc.store.Put(ctx, audioKey, bytes.NewReader(audioBytes), int64(len(audioBytes)), contentType); err != nil {
			return fmt.Errorf("store ace audio: %w", err)
		}
		if coverPath := strings.TrimSpace(clip.UpstreamCoverURL); coverPath != "" {
			if coverBytes, coverCT, cerr := uc.client.FetchMedia(ctx, proxyURL, tok, coverPath); cerr == nil && len(coverBytes) > 0 {
				if coverCT == "" {
					coverCT = "image/jpeg"
				}
				ck := path.Join("ace/clips", clip.ClipID+".jpg")
				if _, perr := uc.store.Put(ctx, ck, bytes.NewReader(coverBytes), int64(len(coverBytes)), coverCT); perr == nil {
					coverKey = ck
				}
			}
		}
	}

	_, _, err = uc.clips.UpdateMedia(ctx, clip.ClipID, AceClipMediaUpdate{
		MediaStatus:    ClipMediaReady,
		AudioObjectKey: &audioKey,
		CoverObjectKey: &coverKey,
	})
	if err != nil {
		return err
	}
	uc.reconcileTask(ctx, clip.TaskID)
	return nil
}

func (uc *AceClipPipelineUsecase) reconcileTask(ctx context.Context, taskID *uuid.UUID) {
	if taskID == nil || *taskID == uuid.Nil {
		return
	}
	clips, err := uc.clips.ListByTaskID(ctx, *taskID)
	if err != nil || len(clips) == 0 {
		return
	}
	allTerminal := true
	anyReady := false
	firstErr := ""
	for _, c := range clips {
		vis := c.ClientVisibleStatus()
		switch vis {
		case ClipUpstreamComplete:
			anyReady = true
		case ClipUpstreamError:
			if firstErr == "" {
				firstErr = c.ErrorMessage
			}
		default:
			allTerminal = false
		}
	}
	if !allTerminal {
		return
	}
	if anyReady {
		_, _, _ = uc.tasks.UpdateStatus(ctx, *taskID, AceTaskUpdate{Status: ClipUpstreamComplete})
		return
	}
	stage := ClipErrStageUpstream
	if firstErr == "" {
		firstErr = "all clips failed"
	}
	_, _, _ = uc.tasks.UpdateStatus(ctx, *taskID, AceTaskUpdate{
		Status:       ClipUpstreamError,
		ErrorStage:   &stage,
		ErrorMessage: &firstErr,
	})
}

// SweepStale expires stuck ACE tasks and clips across replicas.
func (uc *AceClipPipelineUsecase) SweepStale(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	swept := 0
	staleTasks, err := uc.tasks.ListStaleSubmitted(ctx, now, aceSweepBatch)
	if err != nil {
		return 0, err
	}
	for _, t := range staleTasks {
		stage := ClipErrStageSubmitTimeout
		msg := "submission timed out before reaching ACE Music"
		if _, applied, uerr := uc.tasks.UpdateStatus(ctx, t.ID, AceTaskUpdate{
			Status:       ClipUpstreamError,
			ErrorStage:   &stage,
			ErrorMessage: &msg,
		}); uerr == nil && applied {
			swept++
		}
	}

	staleClips, err := uc.clips.ListStalePending(ctx, now.Add(-aceStaleClipTimeout), aceSweepBatch)
	if err != nil {
		return swept, err
	}
	for _, c := range staleClips {
		stage := ClipErrStagePollTimeout
		msg := "clip timed out waiting for completion"
		if _, applied, uerr := uc.clips.UpdateUpstream(ctx, c.ClipID, AceClipUpstreamUpdate{
			UpstreamStatus: ClipUpstreamError,
			ErrorStage:     &stage,
			ErrorMessage:   &msg,
		}); uerr == nil && applied {
			swept++
			uc.reconcileTask(ctx, c.TaskID)
		}
	}
	if swept > 0 {
		log.Info("swept stale ace tasks/clips", "count", swept)
	}
	return swept, nil
}

func mapAceUpstreamStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "succeeded", "complete", "completed":
		return ClipUpstreamComplete
	case "failed", "error", "cancelled", "canceled":
		return ClipUpstreamError
	case "running", "streaming", "generating":
		return ClipUpstreamStreaming
	case "planning", "scoring", "queued", "pending":
		return ClipUpstreamQueued
	default:
		return ClipUpstreamQueued
	}
}

func aceNextPollDelay(attempt int) time.Duration {
	if attempt <= 3 {
		return acePollInitialDelay
	}
	if attempt <= 10 {
		return 6 * time.Second
	}
	return acePollMaxDelay
}

func aceDownloadFilename(title, clipID, ext string) string {
	clean := strings.TrimSpace(title)
	if clean == "" {
		clean = clipID
	}
	clean = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '-'
		default:
			return r
		}
	}, clean)
	if len(clean) > 80 {
		clean = clean[:80]
	}
	return clean + ext
}

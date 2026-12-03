package biz

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrSunoTaskNotFound is returned when a task ID has no local record.
var ErrSunoTaskNotFound = errors.New("suno task not found")

// SunoTaskVoiceRecordingResult is the completed output of a voice_recording task.
type SunoTaskVoiceRecordingResult struct {
	ID               string  `json:"id"`
	Status           string  `json:"status"`
	SourceClipID     string  `json:"source_clip_id,omitempty"`
	VoiceRecordingID string  `json:"voice_recording_id"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
}

// SunoTaskVoiceResult is the completed output of a voice_from_audio task.
type SunoTaskVoiceResult struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	ImageURL    string `json:"image_url,omitempty"`
	RootClipID  string `json:"root_clip_id,omitempty"`
	Status      string `json:"status"`
	Language    string `json:"language"`
}

// SunoTaskStemEntry records one stem clip produced by a stems task.
type SunoTaskStemEntry struct {
	AudioID string `json:"audio_id"`
	Name    string `json:"name"`
	Take    int    `json:"take"`
}

// SunoTaskStemsResult records the stem group metadata of a stems task.
type SunoTaskStemsResult struct {
	SourceAudioID string              `json:"source_audio_id"`
	Mode          string              `json:"mode"`
	StemName      string              `json:"stem_name,omitempty"`
	Entries       []SunoTaskStemEntry `json:"entries,omitempty"`
}

// SunoMIDINote describes one note event inside a transcribed MIDI instrument track.
type SunoMIDINote struct {
	Pitch    int     `json:"pitch"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Velocity float64 `json:"velocity"`
}

// SunoMIDIInstrument describes one track in a transcribed MIDI file.
type SunoMIDIInstrument struct {
	Name      string `json:"name"`
	Program   int    `json:"program"`
	IsDrum    bool   `json:"is_drum"`
	NoteCount int    `json:"note_count"`
}

// SunoTaskMIDIResult records the stored MIDI artifact of a midi task.
type SunoTaskMIDIResult struct {
	ClipID         string               `json:"clip_id"`
	ObjectKey      string               `json:"object_key"`
	NotesObjectKey string               `json:"notes_object_key,omitempty"`
	Instruments    []SunoMIDIInstrument `json:"instruments,omitempty"`
}

// SunoTaskLyricsResult records the completed output of a Suno-API compat lyrics task.
type SunoTaskLyricsResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Text   string `json:"text"`
}

// SunoTaskResult stores structured output payloads for async tasks
// (voice_recording, stems, midi, lyrics).
type SunoTaskResult struct {
	VoiceRecording    *SunoTaskVoiceRecordingResult `json:"voice_recording,omitempty"`
	Voice             *SunoTaskVoiceResult          `json:"voice,omitempty"`
	Stems             *SunoTaskStemsResult          `json:"stems,omitempty"`
	MIDI              *SunoTaskMIDIResult           `json:"midi,omitempty"`
	Lyrics            *SunoTaskLyricsResult         `json:"lyrics,omitempty"`
	MIDIUpload        *SunoTaskMIDIUploadResult     `json:"midi_upload,omitempty"`
	PendingObjectKeys []string                      `json:"pending_object_keys,omitempty"`
}

// SunoTask tracks an asynchronous generation or voice recording submission from
// receipt through upstream acceptance and terminal completion.
type SunoTask struct {
	ID           uuid.UUID
	RequestID    string
	APIKeyID     uuid.UUID
	AccountID    *uuid.UUID
	Operation    string
	Model        string
	Status       string
	ErrorStage   string
	ErrorMessage string
	CreditsUsed  int
	Result       *SunoTaskResult
	// SubmitDeadlineAt is when a submission that has not reached Suno is
	// given up; nil for tasks without one.
	SubmitDeadlineAt *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// IsTerminal reports whether the task has reached a final status.
func (t *SunoTask) IsTerminal() bool {
	if t == nil {
		return false
	}
	return t.Status == ClipUpstreamComplete ||
		t.Status == ClipUpstreamError ||
		t.Status == ClipUpstreamUnknown
}

// IsSubmitted reports whether Suno has already accepted the task.
func (t *SunoTask) IsSubmitted() bool {
	return t != nil && t.AccountID != nil && *t.AccountID != uuid.Nil
}

// ClientVisibleStatus maps internal task status to the /v0/ client status.
func (t *SunoTask) ClientVisibleStatus() string {
	if t == nil {
		return ClipUpstreamSubmitted
	}
	switch t.Status {
	case ClipUpstreamUnknown:
		return ClipUpstreamError
	case ClipUpstreamSubmitted, ClipUpstreamQueued, ClipUpstreamStreaming, ClipUpstreamComplete, ClipUpstreamError:
		return t.Status
	default:
		return ClipUpstreamSubmitted
	}
}

// SunoTaskUpdate updates fields on a non-terminal SunoTask.
type SunoTaskUpdate struct {
	Status       string
	AccountID    *uuid.UUID
	Model        *string
	ErrorStage   *string
	ErrorMessage *string
	CreditsUsed  *int
	Result       *SunoTaskResult
	// OnlyUnsubmitted restricts the update to unsubmitted tasks
	// (status=submitted and account_id IS NULL), preventing a delayed
	// duplicate worker from overwriting an already-submitted task.
	OnlyUnsubmitted bool
}

// SunoTaskRepo persists SunoTask records in Postgres with guarded transitions.
type SunoTaskRepo interface {
	Create(ctx context.Context, task *SunoTask) error
	Get(ctx context.Context, id uuid.UUID) (*SunoTask, error)
	// MarkSubmitted atomically records upstream acceptance while the task is
	// still unsubmitted (status=submitted and account_id IS NULL).
	MarkSubmitted(ctx context.Context, id, accountID uuid.UUID, creditsUsed int) (*SunoTask, bool, error)
	// UpdateStatus updates a non-terminal task; returns applied=false if the
	// task is already terminal (complete/error/unknown) or violates
	// OnlyUnsubmitted.
	UpdateStatus(ctx context.Context, id uuid.UUID, upd SunoTaskUpdate) (*SunoTask, bool, error)
	// ListStaleSubmitted returns non-terminal tasks needing sweep recovery,
	// oldest first, up to limit: unsubmitted tasks (status=submitted,
	// account_id IS NULL) whose submit deadline is before deadlineBefore
	// (or, without one, last updated before `before`), and, last updated
	// before `before`, queued generation tasks with zero persisted clips and
	// non-terminal MIDI tasks.
	ListStaleSubmitted(ctx context.Context, before, deadlineBefore time.Time, limit int) ([]*SunoTask, error)
	// ListUnsettled returns submitted, non-terminal tasks last updated
	// before `before` whose clips have all reached a terminal upstream
	// status: the event that should have closed them was lost. Oldest
	// first, up to limit.
	ListUnsettled(ctx context.Context, before time.Time, limit int) ([]*SunoTask, error)
}

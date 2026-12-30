package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoTaskVoiceRecordingResult is persisted in SunoTask.result when a voice
// recording upload finishes processing.
type SunoTaskVoiceRecordingResult struct {
	ID               string  `json:"id"`
	Status           string  `json:"status"`
	SourceClipID     string  `json:"source_clip_id,omitempty"`
	VoiceRecordingID string  `json:"voice_recording_id"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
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

// SunoTaskMIDIInstrument describes one track in a transcribed MIDI file.
type SunoTaskMIDIInstrument struct {
	Name      string `json:"name"`
	Program   int    `json:"program"`
	IsDrum    bool   `json:"is_drum"`
	NoteCount int    `json:"note_count"`
}

// SunoTaskMIDIResult records the stored MIDI artifact of a midi task.
type SunoTaskMIDIResult struct {
	ClipID         string                   `json:"clip_id"`
	ObjectKey      string                   `json:"object_key"`
	NotesObjectKey string                   `json:"notes_object_key,omitempty"`
	Instruments    []SunoTaskMIDIInstrument `json:"instruments,omitempty"`
}

// SunoTaskVoiceResult is persisted in SunoTask.result when a voice_from_audio
// task finishes creating a cross-account reusable voice.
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

// SunoTaskLyricsResult is persisted in SunoTask.result for Suno-API compat
// lyrics tasks retrieved via /suno/fetch.
type SunoTaskLyricsResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Text   string `json:"text"`
}

// SunoTaskMIDIUploadResult records the Suno ID of a midi_upload task's
// upload.
type SunoTaskMIDIUploadResult struct {
	MIDIUploadID string `json:"midi_upload_id"`
}

// SunoTaskRemotePollMeta persists scheduling/billing hints and remote sync
// completion state for v0 upstream tasks so SweepStale recovers full context
// and PollRemoteTask remains idempotent across retries.
type SunoTaskRemotePollMeta struct {
	StemMode      string `json:"stem_mode,omitempty"`
	StemName      string `json:"stem_name,omitempty"`
	SourceAudioID string `json:"source_audio_id,omitempty"`
	MaxMode       bool   `json:"max_mode,omitempty"`
	FreeCredits   bool   `json:"free_credits,omitempty"`
	ClipsSynced   bool   `json:"clips_synced,omitempty"`
	UsageRecorded bool   `json:"usage_recorded,omitempty"`
}

// SunoTaskResult stores typed output payloads for async tasks (voice_recording,
// voice_from_audio, stems, midi, lyrics) in the JSONB result column of SunoTask.
type SunoTaskResult struct {
	VoiceRecording *SunoTaskVoiceRecordingResult `json:"voice_recording,omitempty"`
	Voice          *SunoTaskVoiceResult          `json:"voice,omitempty"`
	Stems          *SunoTaskStemsResult          `json:"stems,omitempty"`
	MIDI           *SunoTaskMIDIResult           `json:"midi,omitempty"`
	Lyrics         *SunoTaskLyricsResult         `json:"lyrics,omitempty"`
	MIDIUpload     *SunoTaskMIDIUploadResult     `json:"midi_upload,omitempty"`
	RemotePoll     *SunoTaskRemotePollMeta       `json:"remote_poll,omitempty"`
	ErrorCode      string                        `json:"error_code,omitempty"`
}

// SunoTask tracks an asynchronous Suno generation or voice recording submission
// from initial receipt (status=submitted) through upstream acceptance and
// terminal settlement.
type SunoTask struct {
	ent.Schema
}

func (SunoTask) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoTask) Fields() []ent.Field {
	return []ent.Field{
		field.String("request_id").Unique(),
		field.Int("submitting_attempt").Optional().Nillable(),
		field.UUID("api_key_id", uuid.Nil),
		field.UUID("account_id", uuid.Nil).Optional().Nillable(),
		field.String("upstream_task_id").Default(""),
		field.String("operation").Default("generate"),
		field.String("model").Default(""),
		field.String("status").Default("submitted"),
		field.String("error_stage").Default(""),
		field.String("error_message").Default(""),
		field.Int("credits_used").Default(0),
		field.JSON("result", &SunoTaskResult{}).Optional(),
		// When a submission that has not reached Suno is given up: the
		// clip submit timeout, or the voice wait timeout for a generation
		// with a voice. NULL for tasks without a submission deadline.
		field.Time("submit_deadline_at").Optional().Nillable(),
	}
}

func (SunoTask) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("status", "updated_at"),
		index.Fields("status", "submit_deadline_at"),
	}
}

func (SunoTask) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_task_status": "status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')",
		}},
	}
}

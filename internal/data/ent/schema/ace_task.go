package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// AceTaskStemTrack records one separated stem track ingested into ObjectStore.
type AceTaskStemTrack struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	ObjectKey string   `json:"object_key,omitempty"`
	Duration  *float64 `json:"duration,omitempty"`
	Empty     bool     `json:"empty,omitempty"`
}

// AceTaskStemsResult records the stem split result stored on an AceTask.
type AceTaskStemsResult struct {
	SourceAudioID string             `json:"source_audio_id"`
	Mode          string             `json:"mode"`
	Tracks        []AceTaskStemTrack `json:"tracks,omitempty"`
}

// AceTaskScoreResult records the transcribed ABC score and melody metadata.
type AceTaskScoreResult struct {
	SourceAudioID string   `json:"source_audio_id"`
	ABC           string   `json:"abc,omitempty"`
	BPM           *float64 `json:"bpm,omitempty"`
	Seconds       *float64 `json:"seconds,omitempty"`
	Offset        *float64 `json:"offset,omitempty"`
	ScoreJSON     string   `json:"score_json,omitempty"`
}

// AceTaskMIDIResult records an exported MIDI or MusicXML file stored in ObjectStore.
type AceTaskMIDIResult struct {
	SourceAudioID string `json:"source_audio_id"`
	Format        string `json:"format"`
	ObjectKey     string `json:"object_key"`
	Filename      string `json:"filename,omitempty"`
}

// AceTaskResult stores typed output payloads for async non-clip tasks
// (stems, transcribe, midi/musicxml) in the JSONB result column of AceTask.
type AceTaskResult struct {
	Stems *AceTaskStemsResult `json:"stems,omitempty"`
	Score *AceTaskScoreResult `json:"score,omitempty"`
	MIDI  *AceTaskMIDIResult  `json:"midi,omitempty"`
}

// AceTask tracks an asynchronous ACE Music generation or derivative request
// from initial receipt (status=submitted) through upstream acceptance and
// terminal settlement.
type AceTask struct {
	ent.Schema
}

func (AceTask) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (AceTask) Fields() []ent.Field {
	return []ent.Field{
		field.String("request_id").Unique(),
		field.UUID("api_key_id", uuid.Nil),
		field.UUID("account_id", uuid.Nil).Optional().Nillable(),
		field.String("operation").Default("generate"),
		field.String("model").Default(""),
		field.String("status").Default("submitted"),
		field.String("error_stage").Default(""),
		field.String("error_message").Default(""),
		field.Int("credits_used").Default(0),
		field.JSON("result", &AceTaskResult{}).Optional(),
		field.Time("submit_deadline_at").Optional().Nillable(),
	}
}

func (AceTask) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("status", "updated_at"),
		index.Fields("status", "submit_deadline_at"),
	}
}

func (AceTask) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"ace_task_status": "status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')",
		}},
	}
}

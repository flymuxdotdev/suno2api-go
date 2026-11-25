package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoVoiceRecording is one voice recording Suno processed while a client
// enrolled a voice. Its ID is Suno's voice_recording_id, passed through to
// clients. A source recording keeps the sample, so the voice can later be
// rebuilt on another account; verification recordings are not kept.
type SunoVoiceRecording struct {
	ent.Schema
}

func (SunoVoiceRecording) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (SunoVoiceRecording) Fields() []ent.Field {
	return []ent.Field{
		// Suno's voice_recording_id.
		field.String("id").Immutable(),
		field.UUID("account_id", uuid.Nil),
		field.UUID("api_key_id", uuid.Nil),
		field.String("kind").Default("source"),
		field.String("processed_clip_id").Default(""),
		// Object-store key of the 48 kHz mono PCM WAV sample; source only.
		field.String("sample_object_key").Default(""),
		field.Float("vocal_start_s").Default(0),
		field.Float("vocal_end_s").Default(0),
		// The voice created from this recording, once there is one.
		field.UUID("voice_id", uuid.Nil).Optional().Nillable(),
	}
}

func (SunoVoiceRecording) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "kind", "created_at"),
		index.Fields("account_id"),
		index.Fields("voice_id"),
	}
}

func (SunoVoiceRecording) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_voice_recording_kind": "kind IN ('source', 'verification')",
		}},
	}
}

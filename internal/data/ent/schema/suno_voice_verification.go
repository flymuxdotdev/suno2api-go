package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoVoiceVerification is a speaker-match check Suno ran between a source
// recording and a recording of the verification phrase. Its ID is Suno's
// verification_id, passed through to clients. Suno has no endpoint that
// lists a client's verifications, so the gateway keeps its own record.
type SunoVoiceVerification struct {
	ent.Schema
}

func (SunoVoiceVerification) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (SunoVoiceVerification) Fields() []ent.Field {
	return []ent.Field{
		// Suno's verification_id.
		field.String("id").Immutable(),
		field.UUID("account_id", uuid.Nil),
		field.UUID("api_key_id", uuid.Nil),
		field.String("voice_recording_id").Default(""),
		field.String("verification_recording_id").Default(""),
		field.String("phrase_id").Default(""),
		field.String("phrase_text").Default(""),
		field.String("status").Default("pending"),
		field.String("rejection_reason").Default(""),
		// The voice created with this verification, once there is one.
		field.UUID("voice_id", uuid.Nil).Optional().Nillable(),
	}
}

func (SunoVoiceVerification) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("voice_recording_id"),
		index.Fields("account_id"),
	}
}

func (SunoVoiceVerification) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_voice_verification_status": "status IN ('pending', 'approved', 'rejected', 'error')",
		}},
	}
}

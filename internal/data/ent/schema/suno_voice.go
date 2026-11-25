package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoVoice is a customer's voice as the gateway exposes it. Its ID is the
// voice_id clients use and never changes. The upstream persona that
// implements it lives on one account and is replaced once that account can
// no longer be used (see SunoVoiceInstance).
type SunoVoice struct {
	ent.Schema
}

func (SunoVoice) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoVoice) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("api_key_id", uuid.Nil),
		// Suno voice_recording_id of the sample the voice was created from.
		field.String("source_recording_id").Default(""),
		field.String("name").Default(""),
		field.Text("description").Default(""),
		// Language of the verification phrase, as a short code such as "zh".
		// A rebuild asks for its phrase in it again.
		field.String("language").Default("zh").MaxLen(3),
		field.String("state").Default("ready"),
		field.Text("error_message").Default(""),
		// Held by the replica that is rebuilding the voice; NULL when free.
		field.Time("bind_lease_until").Optional().Nillable(),
	}
}

func (SunoVoice) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("state"),
	}
}

func (SunoVoice) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_voice_state": "state IN ('ready', 'error')",
		}},
	}
}

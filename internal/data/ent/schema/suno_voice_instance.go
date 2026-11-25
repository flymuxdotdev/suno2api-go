package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoVoiceInstance binds a SunoVoice to the upstream account that currently
// implements it. At most one instance per voice is ready; the others are kept
// as the record of where the voice used to live.
type SunoVoiceInstance struct {
	ent.Schema
}

func (SunoVoiceInstance) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoVoiceInstance) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("voice_id", uuid.Nil),
		field.UUID("account_id", uuid.Nil),
		// persona_id on that account. It is never shown to clients.
		field.String("native_persona_id").Default(""),
		// Suno voice_recording_id of the sample as uploaded to that account,
		// so a retry on the same account can reuse it.
		field.String("source_recording_id").Default(""),
		field.String("status").Default("ready"),
		field.String("unavailable_reason").Default(""),
		// Counts rebuilds: the instance created with the voice is 1.
		field.Int("generation").Default(1),
		field.Time("last_checked_at").Optional().Nillable(),
	}
}

func (SunoVoiceInstance) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "native_persona_id").Unique(),
		index.Fields("voice_id", "status"),
		index.Fields("voice_id").Unique().Annotations(entsql.IndexWhere("status = 'ready'")),
	}
}

func (SunoVoiceInstance) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_voice_instance_status": "status IN ('ready', 'unavailable')",
		}},
	}
}

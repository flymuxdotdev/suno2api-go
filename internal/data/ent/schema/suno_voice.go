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
		// Origin of the voice: "recording" (customer recording) or "generated_clip".
		field.String("source").Default("recording"),
		// Source Suno clip ID when source == "generated_clip".
		field.String("root_clip_id").Default(""),
		// Suno voice_recording_id of the sample the voice was created from (recording source).
		field.String("source_recording_id").Default(""),
		// Object storage key of the archived 44.1 kHz PCM WAV dry-vocal sample
		// used for cross-account rebuilds when source == "generated_clip".
		field.Text("sample_object_key").Default(""),
		// Duration in seconds of the archived sample stored at sample_object_key.
		field.Float("sample_duration_s").Default(0),
		// Portrait/cover image URL returned by Suno, when present.
		field.Text("image_url").Default(""),
		field.String("name").Default(""),
		field.Text("description").Default(""),
		// Language of the verification phrase, as a short code such as "zh".
		// A rebuild asks for its phrase in it again.
		field.String("language").Default("zh").MaxLen(3),
		field.String("state").Default("ready"),
		field.Text("error_message").Default(""),
		// Held by the replica that is rebuilding the voice; NULL when free.
		// After a rebuild that failed for the moment it is held on, as the
		// back-off before the next one.
		field.Time("bind_lease_until").Optional().Nillable(),
		// Rebuilds in a row that failed for the moment; sets the back-off.
		// Reset by the next one that succeeds.
		field.Int("bind_failure_count").Default(0),
		// When a generation last used the voice, written at most hourly. It
		// says whether the voice is active, idle or dormant.
		field.Time("last_used_at").Optional().Nillable(),
	}
}

func (SunoVoice) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("state"),
		index.Fields("last_used_at"),
	}
}

func (SunoVoice) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_voice_state":  "state IN ('ready', 'error')",
			"suno_voice_source": "source IN ('recording', 'generated_clip')",
		}},
	}
}

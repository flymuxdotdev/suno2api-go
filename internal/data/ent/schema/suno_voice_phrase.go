package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoVoicePhrase is a verification phrase Suno issued to a client key. Its
// ID is Suno's phrase_id. A phrase only counts on the account that issued
// it, so the gateway remembers that account: the other enrolment steps are
// sent there too, whatever order the client calls them in.
type SunoVoicePhrase struct {
	ent.Schema
}

func (SunoVoicePhrase) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (SunoVoicePhrase) Fields() []ent.Field {
	return []ent.Field{
		// Suno's phrase_id.
		field.String("id").Immutable(),
		field.UUID("account_id", uuid.Nil),
		field.UUID("api_key_id", uuid.Nil),
		field.String("language").Default("zh"),
		field.String("phrase_text").Default(""),
	}
}

func (SunoVoicePhrase) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
	}
}

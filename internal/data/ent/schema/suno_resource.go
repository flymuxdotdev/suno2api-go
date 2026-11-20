package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoResource tracks upstream resource ownership so follow-up reads and
// derivations route back to the owning Suno account and reject cross-key access.
type SunoResource struct {
	ent.Schema
}

func (SunoResource) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoResource) Fields() []ent.Field {
	return []ent.Field{
		field.String("resource_type"),
		field.String("resource_id"),
		field.UUID("account_id", uuid.Nil),
		field.UUID("api_key_id", uuid.Nil),
	}
}

func (SunoResource) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("resource_type", "resource_id").Unique(),
		index.Fields("api_key_id", "resource_type"),
		index.Fields("account_id"),
	}
}

func (SunoResource) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_resource_type": "resource_type IN ('clip', 'upload_session', 'midi_upload', 'stem_group', 'voice')",
		}},
	}
}

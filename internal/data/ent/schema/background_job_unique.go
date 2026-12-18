package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

type BackgroundJobUnique struct{ ent.Schema }

func (BackgroundJobUnique) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("key"),
		field.UUID("owner_job_id", uuid.Nil),
		field.Int64("until_ms"),
	}
}
func (BackgroundJobUnique) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("until_ms"),
	}
}

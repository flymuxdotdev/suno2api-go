package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

type AuthEmailToken struct{ ent.Schema }

func (AuthEmailToken) Fields() []ent.Field {
	return []ent.Field{
		field.String("kind"),
		field.String("token_hash"),
		field.UUID("user_id", uuid.Nil),
		field.Int64("issued_at"),
		field.Int64("expires_at"),
	}
}
func (AuthEmailToken) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("kind", "token_hash").Unique(),
		index.Fields("user_id"),
		index.Fields("expires_at"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

type AuthSession struct{ ent.Schema }

func (AuthSession) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("token_hash"),
		field.UUID("user_id", uuid.Nil),
		field.String("ip"),
		field.String("user_agent"),
		field.Int64("created_at"),
		field.Int64("expires_at"),
	}
}
func (AuthSession) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id"),
		index.Fields("expires_at"),
	}
}

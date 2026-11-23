package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// AdminAPIKey is a personal access token (sk-admin-...) bound to a console user
// for calling /api/ control-plane endpoints programmatically (e.g. from the
// browser extension).
type AdminAPIKey struct {
	ent.Schema
}

func (AdminAPIKey) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (AdminAPIKey) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("user_id", uuid.Nil),
		field.String("name"),
		// SHA-256 hex digest of the plaintext key; never stored in clear.
		field.String("key_hash").Unique().Sensitive(),
		field.String("masked_key"),
		field.Time("expires_at").Optional().Nillable(),
		field.Time("last_used_at").Optional().Nillable(),
	}
}

func (AdminAPIKey) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).
			Ref("admin_api_keys").
			Field("user_id").
			Unique().
			Required(),
	}
}

func (AdminAPIKey) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id"),
		index.Fields("created_at"),
	}
}

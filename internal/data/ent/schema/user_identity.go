package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// UserIdentity links an account to a single sign-on provider's subject
// (the ID token's iss and sub), so a later sign-in finds the account even
// when the email changed at the provider.
type UserIdentity struct {
	ent.Schema
}

func (UserIdentity) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}}
}

func (UserIdentity) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("user_id", uuid.Nil),
		field.String("issuer"),
		field.String("subject"),
		// The email the provider reported when the link was made.
		field.String("email").Default(""),
		field.Time("created_at").Immutable().Default(time.Now),
	}
}

func (UserIdentity) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("identities").
			Field("user_id").Unique().Required(),
	}
}

func (UserIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("issuer", "subject").Unique(),
		index.Fields("user_id"),
	}
}

package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// TotpRecoveryCode is one single-use two-factor recovery code. Unused
// since local two-factor sign-in was removed; dropped in a later release.
type TotpRecoveryCode struct {
	ent.Schema
}

func (TotpRecoveryCode) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}}
}

func (TotpRecoveryCode) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("user_id", uuid.Nil),
		// SHA-256 of a high-entropy random code; a slow hash adds nothing.
		field.String("code_hash").Unique().Sensitive(),
		field.Time("used_at").Optional().Nillable(),
		field.Time("created_at").Immutable().Default(time.Now),
	}
}

func (TotpRecoveryCode) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("recovery_codes").
			Field("user_id").Unique().Required(),
	}
}

func (TotpRecoveryCode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoAPIKey is a client API key issued for calling the /v0/ gateway data plane.
type SunoAPIKey struct {
	ent.Schema
}

func (SunoAPIKey) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoAPIKey) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
		field.String("description").Default(""),
		// SHA-256 hex digest of the plaintext key; never stored in clear.
		field.String("key_hash").Unique().Sensitive(),
		field.String("masked_key"),
		field.Bool("disabled").Default(false),
		field.UUID("group_id", uuid.Nil).Optional().Nillable(),
		field.String("billing_mode").Default("credits"),
		field.Int64("credit_limit").Optional().Nillable(),
		field.Int64("call_limit").Optional().Nillable(),
		field.Int64("total_calls").Default(0),
		field.Int64("successful_calls").Default(0),
		field.Int64("songs").Default(0),
		field.Int64("credits").Default(0),
		field.Time("last_used_at").Optional().Nillable(),
	}
}

func (SunoAPIKey) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("group_id"),
		index.Fields("disabled"),
		index.Fields("created_at"),
	}
}

func (SunoAPIKey) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_api_key_billing_mode": "billing_mode IN ('credits', 'calls')",
			"suno_api_key_credit_limit": "credit_limit IS NULL OR credit_limit >= 0",
			"suno_api_key_call_limit":   "call_limit IS NULL OR call_limit >= 0",
		}},
	}
}

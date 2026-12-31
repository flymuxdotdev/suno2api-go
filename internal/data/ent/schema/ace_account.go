package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// AceAccountModelJSON is the persisted JSON shape for one model allowed on an ACE Music account.
type AceAccountModelJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Free      bool   `json:"free,omitempty"`
	Reads     bool   `json:"reads,omitempty"`
	Lossy     bool   `json:"lossy,omitempty"`
	IsDefault bool   `json:"is_default,omitempty"`
}

// AceAccount is an upstream ACE Music account in the independent ACE account pool.
type AceAccount struct {
	ent.Schema
}

func (AceAccount) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (AceAccount) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
		field.String("note").Default(""),
		field.String("status").Default("active"),
		field.String("status_message").Optional().Nillable(),
		field.String("tier").Default("free"),
		field.String("plan_id").Default(""),
		field.JSON("models", []AceAccountModelJSON{}).Optional(),
		field.JSON("model_mapping", map[string]string{}).Optional(),
		// Sealed JSON credentials blob encrypted with secure.Box (holds ace_rt and metadata).
		field.String("credentials_encrypted").Sensitive(),
		field.Time("token_expires_at").Optional().Nillable(),
		field.Time("cooldown_until").Optional().Nillable(),
		field.String("cooldown_reason").Optional().Nillable(),
		field.Int("priority").Default(0),
		field.Int("weight").Default(1),
		field.Int("position").Default(0),
		field.UUID("group_id", uuid.Nil).Optional().Nillable(),
		field.UUID("proxy_id", uuid.Nil).Optional().Nillable(),
		field.Time("last_used_at").Optional().Nillable(),
		field.Int64("success_count").Default(0),
		field.Int64("failure_count").Default(0),
		field.Int("refresh_failure_count").Default(0),
	}
}

func (AceAccount) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("position", "created_at"),
		index.Fields("status"),
		index.Fields("group_id"),
		index.Fields("proxy_id"),
	}
}

func (AceAccount) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"ace_account_status": "status IN ('active', 'disabled', 'error')",
			"ace_account_weight": "weight >= 1",
		}},
	}
}

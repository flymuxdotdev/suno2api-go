package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoAccountModelJSON is the persisted JSON shape for one model allowed on an account.
type SunoAccountModelJSON struct {
	Name        string `json:"name"`
	MV          string `json:"mv"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	IsDefault   bool   `json:"is_default,omitempty"`
}

// SunoAccount is an upstream Suno account in the gateway pool.
type SunoAccount struct {
	ent.Schema
}

func (SunoAccount) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoAccount) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
		field.String("note").Default(""),
		field.String("auth_type").Default("oauth"),
		field.String("base_url").Default(""),
		field.String("status").Default("active"),
		field.String("status_message").Optional().Nillable(),
		field.String("tier").Default("free"),
		field.String("plan_id").Default(""),
		field.JSON("models", []SunoAccountModelJSON{}).Optional(),
		field.JSON("model_mapping", map[string]string{}).Optional(),
		// Sealed JSON credentials blob encrypted with secure.Box.
		field.String("credentials_encrypted").Sensitive(),
		field.Time("token_expires_at").Optional().Nillable(),
		field.Time("cooldown_until").Optional().Nillable(),
		field.String("cooldown_reason").Optional().Nillable(),
		field.Int("priority").Default(0),
		field.Int("weight").Default(1),
		field.Int("max_concurrency").Default(5),
		field.Int("position").Default(0),
		field.UUID("group_id", uuid.Nil).Optional().Nillable(),
		field.UUID("proxy_id", uuid.Nil).Optional().Nillable(),
		field.Time("last_used_at").Optional().Nillable(),
		field.Int64("success_count").Default(0),
		field.Int64("failure_count").Default(0),
		field.Int("refresh_failure_count").Default(0),
	}
}

func (SunoAccount) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("position", "created_at"),
		index.Fields("status"),
		index.Fields("group_id"),
		index.Fields("proxy_id"),
	}
}

func (SunoAccount) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_account_auth_type":       "auth_type IN ('oauth', 'v0')",
			"suno_account_status":          "status IN ('active', 'disabled', 'error')",
			"suno_account_tier":            "tier IN ('free', 'pro', 'premier')",
			"suno_account_weight":          "weight >= 1",
			"suno_account_max_concurrency": "max_concurrency >= 0",
		}},
	}
}

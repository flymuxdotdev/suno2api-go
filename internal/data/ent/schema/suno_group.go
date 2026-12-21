package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SunoGroup groups upstream Suno accounts with a shared dispatch policy and
// allowed model catalogue.
type SunoGroup struct {
	ent.Schema
}

func (SunoGroup) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoGroup) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").Unique(),
		field.String("description").Default(""),
		field.String("dispatch").Default("inherit"),
		field.String("priority_order").Default("inherit"),
		field.Strings("models").Optional(),
		field.Strings("allowed_tiers").Optional(),
	}
}

func (SunoGroup) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
	}
}

func (SunoGroup) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_group_dispatch":       "dispatch IN ('inherit', 'priority', 'balanced')",
			"suno_group_priority_order": "priority_order IN ('inherit', 'high', 'low')",
		}},
	}
}

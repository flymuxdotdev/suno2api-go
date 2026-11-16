package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Role is a named set of permission codes.
type Role struct {
	ent.Schema
}

func (Role) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (Role) Fields() []ent.Field {
	return []ent.Field{
		field.String("code").Unique(),
		field.String("name"),
		field.String("description").Default(""),
		// Created on startup; cannot be deleted.
		field.Bool("is_builtin").Default(false),
		// Passes every permission check; cannot be edited.
		field.Bool("is_super").Default(false),
		// Permission codes from biz's registry. Codes dropped from the
		// registry are pruned on startup.
		field.Strings("permissions").Default([]string{}),
	}
}

func (Role) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("users", User.Type).Ref("roles"),
	}
}

func (Role) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"role_code_format": "code ~ '^[a-z][a-z0-9_]{1,63}$'",
		}},
	}
}

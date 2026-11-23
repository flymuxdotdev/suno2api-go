package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// User is an account of the console: operators and staff alike, told apart
// by roles.
type User struct {
	ent.Schema
}

func (User) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (User) Fields() []ent.Field {
	return []ent.Field{
		// Stored lowercased; the check keeps the unique index meaningful.
		field.String("email").Unique(),
		// argon2id PHC string.
		field.String("password_hash").Sensitive(),
		field.String("display_name").Default(""),
		field.String("status").Default("active"),
		field.Time("email_verified_at").Optional().Nillable(),
		// Unused since local two-factor sign-in was removed; dropped in a
		// later release (old replicas still read them during a rollout).
		field.String("totp_secret_encrypted").Optional().Nillable().Sensitive(),
		field.Time("totp_enabled_at").Optional().Nillable(),
		field.Time("last_login_at").Optional().Nillable(),
	}
}

func (User) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("roles", Role.Type),
		edge.To("recovery_codes", TotpRecoveryCode.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("identities", UserIdentity.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("admin_api_keys", AdminAPIKey.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (User) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"user_status":          "status IN ('active', 'disabled')",
			"user_email_lowercase": "email = lower(email)",
		}},
	}
}

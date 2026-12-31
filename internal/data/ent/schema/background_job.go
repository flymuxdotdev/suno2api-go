package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

type BackgroundJob struct{ ent.Schema }

func (BackgroundJob) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("id", uuid.Nil).Default(newUUID),
		field.String("type"),
		field.String("queue"),
		field.Enum("status").Values("pending", "running", "retry", "finalizing", "archived", "cancelled"),
		field.Bytes("payload").Sensitive(),
		field.String("task_key").Optional().Nillable(),
		field.String("unique_key").Optional().Nillable(),
		field.Int64("unique_until").Default(0),
		field.Int64("run_at"),
		field.Int64("lease_until").Default(0),
		field.String("lease_token").Default(""),
		field.Int("attempts").Default(0),
		field.Int("max_retries"),
		field.Int64("timeout_ms"),
		field.Bool("cancel_requested").Default(false),
		field.String("last_error").Default(""),
		field.Int64("deadline_at").Optional().Nillable(),
		field.Int64("created_at"),
		field.Int64("updated_at"),
	}
}
func (BackgroundJob) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("queue", "status", "run_at", "id"),
		index.Fields("status", "lease_until"),
		index.Fields("status", "updated_at"),
		index.Fields("queue", "task_key").Unique(),
	}
}

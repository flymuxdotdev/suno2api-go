package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoFile is a file kept in the gateway's object storage (POST /v0/files).
// Its id is a random UUIDv4 set by biz, not the mixin's time-ordered v7:
// the id is the only thing that grants use of the file.
type SunoFile struct {
	ent.Schema
}

func (SunoFile) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoFile) Fields() []ent.Field {
	return []ent.Field{
		// The key that created the file, for audit only: it grants nothing.
		field.UUID("created_by_key_id", uuid.Nil),
		field.String("status"),
		field.String("source"),
		// Display name only; never part of a storage key.
		field.String("filename").Default("").MaxLen(255),
		field.Int64("size").Default(0),
		// files/{id}: made of the id alone.
		field.String("object_key"),
		// Host of the file_url; the link itself may carry a signature and
		// is not kept.
		field.String("source_host").Default(""),
		field.String("error_code").Default(""),
		field.Text("error_message").Default(""),
		// When an operation last used the file, written at most hourly.
		field.Time("last_used_at").Optional().Nillable(),
		// When the upload_url of a presigned file stops working.
		field.Time("upload_expires_at").Optional().Nillable(),
	}
}

func (SunoFile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status", "last_used_at"),
		index.Fields("status", "upload_expires_at"),
		index.Fields("status", "updated_at"),
	}
}

func (SunoFile) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_file_status": "status IN ('awaiting_upload', 'processing', 'ready', 'error')",
			"suno_file_source": "source IN ('upload', 'url', 'presigned')",
		}},
	}
}

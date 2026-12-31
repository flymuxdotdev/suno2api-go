package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// AceUpload tracks a file uploaded to ACE Music (audio library import, sheet
// music context, visual media, or ACE-Step reference audio) together with its
// owning ACE account for strict Owner Account Affinity.
type AceUpload struct {
	ent.Schema
}

func (AceUpload) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (AceUpload) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("api_key_id", uuid.Nil),
		field.UUID("account_id", uuid.Nil),
		field.String("kind").Default("audio"),
		field.String("status").Default("processing"),
		field.String("filename").Default("").MaxLen(255),
		field.String("title").Default("").MaxLen(255),
		field.String("content_type").Default("").MaxLen(128),
		field.Int64("size").Default(0),
		field.String("upstream_id").Default(""),
		field.String("upstream_url").Default(""),
		field.String("object_key").Default(""),
		field.Float("duration").Optional().Nillable(),
		field.Text("lyrics").Default(""),
		field.Text("abc").Default(""),
		field.Text("error_message").Default(""),
	}
}

func (AceUpload) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "created_at"),
		index.Fields("account_id", "created_at"),
		index.Fields("upstream_id"),
		index.Fields("status", "updated_at"),
	}
}

func (AceUpload) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"ace_upload_kind":   "kind IN ('audio', 'sheet', 'media', 'step_ref')",
			"ace_upload_status": "status IN ('uploading', 'processing', 'ready', 'error')",
		}},
	}
}

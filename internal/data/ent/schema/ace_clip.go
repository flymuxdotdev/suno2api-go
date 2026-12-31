package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// AceClip tracks an asynchronously generated ACE Music song clip across two
// decoupled dimensions (upstream_status and media_status).
type AceClip struct {
	ent.Schema
}

func (AceClip) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (AceClip) Fields() []ent.Field {
	return []ent.Field{
		field.String("clip_id").Unique(),
		field.UUID("task_id", uuid.Nil).Optional().Nillable(),
		field.UUID("account_id", uuid.Nil),
		field.UUID("api_key_id", uuid.Nil),
		field.String("request_id").Default(""),
		field.String("operation").Default("generate"),
		field.String("upstream_status").Default("submitted"),
		field.String("media_status").Default("pending"),
		field.String("error_stage").Default(""),
		field.String("error_message").Default(""),
		field.String("title").Default(""),
		field.String("model").Default(""),
		field.String("style").Default(""),
		field.Text("lyrics").Default(""),
		field.Text("description").Default(""),
		field.Float("duration").Optional().Nillable(),
		field.String("song_url").Default(""),
		field.String("upstream_created_at").Default(""),
		field.String("upstream_audio_url").Default(""),
		field.String("upstream_cover_url").Default(""),
		field.String("audio_object_key").Default(""),
		field.String("cover_object_key").Default(""),
		field.String("wav_object_key").Default(""),
		field.Int("credits_used").Default(0),
	}
}

func (AceClip) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("task_id", "created_at"),
		index.Fields("api_key_id", "created_at"),
		index.Fields("account_id", "created_at"),
		index.Fields("upstream_status", "media_status"),
	}
}

func (AceClip) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"ace_clip_upstream_status": "upstream_status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')",
			"ace_clip_media_status":    "media_status IN ('pending', 'processing', 'ready', 'failed')",
		}},
	}
}

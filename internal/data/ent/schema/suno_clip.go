package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoClip tracks an asynchronously generated Suno audio clip across two
// decoupled status dimensions (upstream_status and media_status) so polling,
// S3 media ingestion, and downstream billing reconciliation remain truthful.
type SunoClip struct {
	ent.Schema
}

func (SunoClip) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoClip) Fields() []ent.Field {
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
		field.String("clip_type").Default(""),
		field.Float("duration").Optional().Nillable(),
		field.String("song_url").Default(""),
		field.String("upstream_created_at").Default(""),
		field.String("upstream_audio_url").Default(""),
		field.String("upstream_cover_url").Default(""),
		field.String("upstream_cover_large_url").Default(""),
		field.String("audio_object_key").Default(""),
		field.String("cover_object_key").Default(""),
		field.String("cover_large_object_key").Default(""),
		field.String("shadow_clip_id").Default(""),
		field.Int("credits_used").Default(0),
	}
}

func (SunoClip) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("task_id", "created_at"),
		index.Fields("api_key_id", "created_at"),
		index.Fields("account_id", "created_at"),
		index.Fields("upstream_status", "media_status"),
	}
}

func (SunoClip) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_clip_upstream_status": "upstream_status IN ('submitted', 'queued', 'streaming', 'complete', 'error', 'unknown')",
			"suno_clip_media_status":    "media_status IN ('pending', 'processing', 'ready', 'failed')",
		}},
	}
}

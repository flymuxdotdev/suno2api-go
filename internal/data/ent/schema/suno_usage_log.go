package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// SunoUsageLogAttempt is stored in the attempts JSONB column of SunoUsageLog.
type SunoUsageLogAttempt struct {
	N           int    `json:"n"`
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	Outcome     string `json:"outcome"`
	HTTPStatus  *int   `json:"http_status,omitempty"`
	DurationMs  int64  `json:"duration_ms"`
	Error       string `json:"error,omitempty"`
}

// SunoUsageLogClip is stored in the clips JSONB column of SunoUsageLog.
type SunoUsageLogClip struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	DurationSec  *int   `json:"duration_sec,omitempty"`
	Status       string `json:"status"`
	ErrorStage   string `json:"error_stage,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// SunoUsageLogRequestParams stores sanitized generation parameters for a
// request (never binary uploads or secrets).
type SunoUsageLogRequestParams struct {
	Title          string   `json:"title,omitempty"`
	Description    string   `json:"description,omitempty"`
	Style          string   `json:"style,omitempty"`
	NegativeStyle  string   `json:"negative_style,omitempty"`
	Lyrics         string   `json:"lyrics,omitempty"`
	Instrumental   *bool    `json:"instrumental,omitempty"`
	VocalGender    string   `json:"vocal_gender,omitempty"`
	Weirdness      *float64 `json:"weirdness,omitempty"`
	StyleInfluence *float64 `json:"style_influence,omitempty"`
	AudioInfluence *float64 `json:"audio_influence,omitempty"`
	Variety        *int     `json:"variety,omitempty"`
	Duration       *int     `json:"duration,omitempty"`
	VoiceID        string   `json:"voice_id,omitempty"`
	MaxMode        *bool    `json:"max_mode,omitempty"`
}

// SunoUsageLog records every /v0/ gateway request, its upstream attempts and cost.
type SunoUsageLog struct {
	ent.Schema
}

func (SunoUsageLog) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoUsageLog) Fields() []ent.Field {
	return []ent.Field{
		field.String("request_id").Unique(),
		field.String("task_id").Optional().Nillable(),
		field.UUID("api_key_id", uuid.Nil),
		field.String("api_key_name"),
		field.String("operation"),
		field.String("model").Default(""),
		field.String("requested_model").Default(""),
		field.String("endpoint"),
		field.String("status"),
		field.String("error_type").Optional().Nillable(),
		field.String("error_message").Optional().Nillable(),
		field.UUID("account_id", uuid.Nil).Optional().Nillable(),
		field.String("account_name").Optional().Nillable(),
		field.JSON("attempts", []SunoUsageLogAttempt{}).Optional(),
		field.JSON("clips", []SunoUsageLogClip{}).Optional(),
		field.JSON("request_params", &SunoUsageLogRequestParams{}).Optional(),
		field.Int("credits").Default(0),
		field.Int64("duration_ms").Default(0),
		field.String("client_ip").Default(""),
		field.String("user_agent").Default(""),
	}
}

func (SunoUsageLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
		index.Fields("api_key_id", "created_at"),
		index.Fields("account_id", "created_at"),
		index.Fields("status", "created_at"),
	}
}

func (SunoUsageLog) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_usage_log_status": "status IN ('success', 'failed', 'running')",
		}},
	}
}

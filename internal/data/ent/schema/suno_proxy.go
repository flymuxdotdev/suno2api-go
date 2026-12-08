package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// ProxyCheckJSON is the persisted JSON shape of a proxy connectivity probe.
type ProxyCheckJSON struct {
	OK        bool      `json:"ok"`
	LatencyMs *int      `json:"latency_ms,omitempty"`
	ExitIP    string    `json:"exit_ip,omitempty"`
	Country   string    `json:"country,omitempty"`
	City      string    `json:"city,omitempty"`
	Suno      string    `json:"suno,omitempty"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// SunoProxy is an outbound proxy entry managed in the central proxy directory.
type SunoProxy struct {
	ent.Schema
}

func (SunoProxy) Mixin() []ent.Mixin {
	return []ent.Mixin{IDMixin{}, TimeMixin{}}
}

func (SunoProxy) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
		field.String("protocol").Default("http"),
		field.String("host"),
		field.Int("port"),
		field.String("username").Optional().Nillable(),
		// Sealed password encrypted with secure.Box.
		field.String("password_encrypted").Optional().Nillable().Sensitive(),
		field.String("status").Default("active"),
		field.Int("max_accounts").Optional().Nillable(),
		field.Time("expires_at").Optional().Nillable(),
		field.String("fallback").Default("none"),
		field.UUID("backup_proxy_id", uuid.Nil).Optional().Nillable(),
		field.UUID("upstream_proxy_id", uuid.Nil).Optional().Nillable(),
		field.String("note").Default(""),
		field.JSON("last_check", &ProxyCheckJSON{}).Optional(),
	}
}

func (SunoProxy) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("downstream_proxies", SunoProxy.Type).
			Annotations(entsql.OnDelete(entsql.Restrict)).
			From("upstream_proxy").
			Field("upstream_proxy_id").
			Unique(),
	}
}

func (SunoProxy) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status"),
		index.Fields("expires_at"),
		index.Fields("created_at"),
		index.Fields("upstream_proxy_id"),
	}
}

func (SunoProxy) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"suno_proxy_protocol":         "protocol IN ('http', 'https', 'socks5', 'socks5h')",
			"suno_proxy_port":             "port >= 1 AND port <= 65535",
			"suno_proxy_status":           "status IN ('active', 'disabled', 'expired')",
			"suno_proxy_fallback":         "fallback IN ('none', 'backup', 'direct')",
			"suno_proxy_max_accounts":     "max_accounts IS NULL OR max_accounts >= 1",
			"suno_proxy_no_self_upstream": "upstream_proxy_id IS NULL OR upstream_proxy_id <> id",
		}},
	}
}

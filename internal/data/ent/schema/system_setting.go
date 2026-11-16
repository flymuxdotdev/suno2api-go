package schema

import (
	"encoding/json"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// SystemSetting is one section of the runtime-editable settings, stored as
// a JSON document. biz owns each section's shape and defaults.
type SystemSetting struct {
	ent.Schema
}

func (SystemSetting) Fields() []ent.Field {
	return []ent.Field{
		// The section key, e.g. "auth".
		field.String("id").StorageKey("key").Immutable(),
		field.JSON("value", json.RawMessage{}),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

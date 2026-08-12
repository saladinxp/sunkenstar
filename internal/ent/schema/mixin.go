package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/mixin"
)

// TimeMixin 给表加上 created_at 和 updated_at。
type TimeMixin struct{ mixin.Schema }

func (TimeMixin) Fields() []ent.Field {
	return []ent.Field{
		field.Time("created_at").Default(now).Immutable(),
		field.Time("updated_at").Default(now).UpdateDefault(now),
	}
}

// now 是所有时间字段的默认值。统一存 UTC，不同时区的服务器、夏令时切换都不会把顺序弄乱。
func now() time.Time { return time.Now().UTC() }

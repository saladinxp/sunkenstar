package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ChangeLog 记录每一次数据变更，和变更本身在同一个事务里写入。
// 用于增量同步（不停机迁移）和以后的审计。id 自增，就是同步用的序号。
type ChangeLog struct{ ent.Schema }

func (ChangeLog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "change_logs"}}
}

func (ChangeLog) Fields() []ent.Field {
	return []ent.Field{
		field.String("entity").MaxLen(32).NotEmpty().Immutable(),
		field.Int("row_id").Immutable(),
		field.Enum("op").Values("create", "update", "delete").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ChangeLog) Indexes() []ent.Index {
	return []ent.Index{index.Fields("created_at")}
}

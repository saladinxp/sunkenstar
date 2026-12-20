package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ThreadRead 是一个人把一个主题读到了第几层（见 forum 包 reads.go）。只有本人用得到，别人和管理员都看不到。
// 写得很勤，和看过多少次一样不进变更日志。
type ThreadRead struct{ ent.Schema }

func (ThreadRead) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("thread_id").Immutable(),
		field.Int("floor").Positive(), // 看到过的最大的楼层号
		field.Time("read_at").Default(now),
	}
}

func (ThreadRead) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("reads").Field("user_id").Unique().Required().Immutable(),
		edge.From("thread", Thread.Type).Ref("reads").Field("thread_id").Unique().Required().Immutable(),
	}
}

func (ThreadRead) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "thread_id").Unique(),
		index.Fields("read_at"), // 清理很久没再打开的
	}
}

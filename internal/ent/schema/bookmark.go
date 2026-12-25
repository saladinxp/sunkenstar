package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Bookmark 是一个人收藏的主题。只有本人看得到自己收藏了什么，别人只看到收藏数。
// 可以定个时间提醒自己回来看（remind_at，发完就清空），顺手写一句备注（remind_note）。
type Bookmark struct{ ent.Schema }

func (Bookmark) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("thread_id").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("remind_at").Optional().Nillable(),
		field.String("remind_note").Default(""),
	}
}

func (Bookmark) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("bookmarks").Field("user_id").Unique().Required().Immutable(),
		edge.From("thread", Thread.Type).Ref("bookmarks").Field("thread_id").Unique().Required().Immutable(),
	}
}

func (Bookmark) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "thread_id").Unique(),
		index.Fields("user_id", "created_at"), // 个人主页"收藏"按收藏时间倒序
		index.Fields("thread_id"),
		index.Fields("remind_at").Annotations(entsql.IndexWhere("remind_at IS NOT NULL")), // 到点的提醒
	}
}

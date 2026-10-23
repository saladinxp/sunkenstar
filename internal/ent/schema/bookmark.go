package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Bookmark 是一个人收藏的主题。只有本人看得到自己收藏了什么，别人只看到收藏数。
type Bookmark struct{ ent.Schema }

func (Bookmark) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("thread_id").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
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
	}
}

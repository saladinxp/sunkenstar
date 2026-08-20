package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Notification 是发给一个用户的通知：有人回复了他的主题、回复了他的楼层、或者在帖子里 @ 了他。
// 一层楼对同一个人最多一条通知（几种情况同时满足时只留最重要的一种）。
// 楼层或主题被删掉后通知不显示，恢复后又会出现，所以这里不存标题和摘要，显示时现查。
type Notification struct{ ent.Schema }

func (Notification) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),  // 收通知的人
		field.Int("actor_id").Immutable(), // 触发通知的人（回帖、@ 人的作者）
		field.Int("post_id").Immutable(),
		field.Enum("kind").Values("reply", "thread_reply", "mention").Immutable(),
		field.Time("read_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Notification) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("notifications").Field("user_id").Unique().Required().Immutable(),
		edge.From("actor", User.Type).Ref("notifications_sent").Field("actor_id").Unique().Required().Immutable(),
		edge.From("post", Post.Type).Ref("notifications").Field("post_id").Unique().Required().Immutable(),
	}
}

func (Notification) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "post_id").Unique(),
		index.Fields("user_id", "read_at"),
		index.Fields("user_id", "created_at"),
	}
}

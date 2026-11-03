package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ThreadWatch 是一个人关注的主题：有新回复时收到通知（一个主题同时只有一条没读的）。
// 只有本人看得到自己关注了什么。
type ThreadWatch struct{ ent.Schema }

func (ThreadWatch) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("thread_id").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ThreadWatch) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("watches").Field("user_id").Unique().Required().Immutable(),
		edge.From("thread", Thread.Type).Ref("watches").Field("thread_id").Unique().Required().Immutable(),
	}
}

func (ThreadWatch) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "thread_id").Unique(),
		index.Fields("thread_id"),             // 回帖时找关注这个主题的人
		index.Fields("user_id", "created_at"), // 个人主页"关注"标签
	}
}

// Follow 是一个人关注了另一个人：对方发新主题时收到通知，首页"关注"里看得到对方的主题。
// 关注和粉丝的人数、名单都公开。
type Follow struct{ ent.Schema }

func (Follow) Fields() []ent.Field {
	return []ent.Field{
		field.Int("follower_id").Immutable(), // 关注的人
		field.Int("followee_id").Immutable(), // 被关注的人
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Follow) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("follower", User.Type).Ref("following").Field("follower_id").Unique().Required().Immutable(),
		edge.From("followee", User.Type).Ref("followers").Field("followee_id").Unique().Required().Immutable(),
	}
}

func (Follow) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("follower_id", "followee_id").Unique(),
		index.Fields("followee_id", "created_at"), // 粉丝名单，发新主题时找粉丝
		index.Fields("follower_id", "created_at"), // 关注名单
	}
}

// Block 是一个人屏蔽了另一个人：收不到对方的私信和通知，列表里看不到对方的主题，帖子里对方的楼层折起来。
// 只有本人知道自己屏蔽了谁。匿名帖里不起作用（不然从哪些楼被折起来就能认出是谁）。
type Block struct{ ent.Schema }

func (Block) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),    // 屏蔽的人
		field.Int("blocked_id").Immutable(), // 被屏蔽的人
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Block) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("blocking").Field("user_id").Unique().Required().Immutable(),
		edge.From("blocked", User.Type).Ref("blocked_by").Field("blocked_id").Unique().Required().Immutable(),
	}
}

func (Block) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "blocked_id").Unique(),
		index.Fields("blocked_id"), // 发通知时查收的人有没有屏蔽发的人
	}
}

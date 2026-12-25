package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Notification 是发给一个用户的通知：有人回复了他的主题、回复了他的楼层、在帖子里 @ 了他，
// 或者在楼中楼里评论了他的楼层、回复了他的评论、@ 了他（comment_id 是那条评论），或者抽楼时抽中了他的楼层（draw），
// 或者他沉下去的主题被"今日沉星"捞了起来（salvage，挂在 1 楼上，触发的人记成他自己），
// 或者有人给他的楼层打赏了星砂（tip，触发的人是最近打赏的那个，同一层楼的打赏合成一条）。
// 或者他押过的竞猜开奖了（wager_win 押中、wager_lose 没押中）或者退回了星砂（wager_refund：作废、没人押中），
// 这三种挂在竞猜帖的 1 楼上，触发的人是开奖或作废的人（自动作废时是楼主）。
// 或者他关注的主题有了新回复（watch：挂在第一条没看的新回复上，一个主题同时只有一条没读的，看过以后再有新回复才发下一条），
// 或者他关注的人发了新主题（follow_thread，挂在 1 楼上），
// 或者他的主题被版主加入了精华（featured，挂在 1 楼上，触发的人是加精的版主），
// 或者他先审后发的帖子通过了审核（approved，挂在发出去的那层楼上，触发的人是通过的版主，页面上不显示是谁；
// 求助帖挂的悬赏那时余额不够，bounty_want 是想挂多少，bounty_got 是实际挂上了多少，够的时候都是 0）。
// 或者他的回复被采纳了（accepted，挂在被采纳的那层楼上），
// 或者版主替他把求助标成已解决（solved，挂在采纳的那层楼上）、结束了他的求助（help_closed，挂在 1 楼上），
// 或者他挂的悬赏到期退回了（bounty_back，挂在 1 楼上，触发的人记成他自己），
// 或者版主把他的楼层挪到了别的主题（moved，一次挪了好几层时挂在最前面的那层上）。
// 或者他收藏时定的提醒到时间了（remind，挂在 1 楼上，触发的人记成他自己，note 是他自己写的备注）。
// 一层楼对同一个人最多一条通知（几种情况同时满足时只留最重要的一种）；楼中楼的通知会更新成最新的一条、重新算未读。
// 楼层、主题或评论被删掉后通知不显示，所以这里不存标题和摘要，显示时现查。
type Notification struct{ ent.Schema }

func (Notification) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(), // 收通知的人
		field.Int("actor_id"),            // 触发通知的人（回帖、评论、@ 人的作者）
		field.Int("post_id").Immutable(),
		field.Int("comment_id").Optional().Nillable(),
		field.Enum("kind").Values("reply", "thread_reply", "mention", "comment", "comment_reply", "comment_mention", "draw", "salvage", "tip", "wager_win", "wager_lose", "wager_refund", "watch", "follow_thread", "featured", "approved",
			"accepted", "solved", "help_closed", "bounty_back", "moved", "remind"),
		field.String("note").Default(""),
		field.Int("bounty_want").Default(0).Immutable(),
		field.Int("bounty_got").Default(0).Immutable(),
		field.Time("read_at").Optional().Nillable(),
		field.Time("created_at").Default(now),
	}
}

func (Notification) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("notifications").Field("user_id").Unique().Required().Immutable(),
		edge.From("actor", User.Type).Ref("notifications_sent").Field("actor_id").Unique().Required(),
		edge.From("post", Post.Type).Ref("notifications").Field("post_id").Unique().Required().Immutable(),
		edge.From("comment", Comment.Type).Ref("notifications").Field("comment_id").Unique(),
	}
}

func (Notification) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "post_id").Unique(),
		index.Fields("user_id", "read_at"),
		index.Fields("user_id", "created_at"),
		index.Fields("created_at"), // 提醒邮件：找最近几天的新通知
	}
}

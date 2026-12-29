package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// CoinLog 是星砂（站内虚拟币）的流水：每次加减一条，用户表上的 coins 是它们的和。
// 星砂在站里挣、在站里花，不能换回钱。开了"星砂充值"插件的站还能用充值码买（见 topup.go）。
type CoinLog struct{ ent.Schema }

func (CoinLog) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("amount").Immutable(),  // 正的是得到，负的是花掉
		field.Int("balance").Immutable(), // 这一笔之后的余额（流水页直接显示，不用往回加）
		// checkin 签到；streak 连续签到满 7 天的倍数那天另给的；level 升级；salvage 主题被捞成今日沉星；
		// tip_in 收到打赏；tip_out 打赏别人；frame 买头像框；admin 管理员调整；
		// bet 竞猜下注；bet_win 竞猜押中分到的；bet_refund 竞猜作废或没人押中退回的；featured 主题第一次被别人加精；
		// bounty 给求助帖挂悬赏；bounty_in 回复被采纳得的悬赏；bounty_refund 悬赏退回；
		// app 外接应用加减的（note 是应用的名字和它说的原因）；shop 在商城换东西，正的是退回来的（note 是换的什么）；
		// topup 用充值码充的（note 是码的最后四位）。
		field.Enum("reason").Values("checkin", "streak", "level", "salvage", "tip_in", "tip_out", "frame", "admin", "bet", "bet_win", "bet_refund", "featured", "bounty", "bounty_in", "bounty_refund", "app", "shop", "topup").Immutable(),
		// 打赏、沉星记着哪层楼；不建外键，楼层只做软删除。
		field.Int("post_id").Optional().Nillable().Immutable(),
		// 打赏的另一方，管理员调整时是哪个管理员。不建外键：注销的人留着流水。
		field.Int("other_id").Optional().Nillable().Immutable(),
		// 补充说明：升到几级、买的哪个头像框、管理员写的原因、押的哪个选项。
		field.String("note").MaxLen(600).Default(""), // 写了就不改，彻底删除竞猜帖时清空押的是哪个选项
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (CoinLog) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("coin_logs").Field("user_id").Unique().Required().Immutable(),
	}
}

func (CoinLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "created_at"),
	}
}

// Tip 是一次打赏：谁给哪层楼的作者打赏了多少星砂。楼层上缓存了总数和次数。
type Tip struct{ ent.Schema }

func (Tip) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		field.Int("from_id").Immutable(),
		field.Int("to_id").Immutable(),
		field.Int("amount").Positive().Immutable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(), // 站点时区的日期，"每天最多打赏多少"按它加
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Tip) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("tips").Field("post_id").Unique().Required().Immutable(),
		edge.From("from", User.Type).Ref("tips_sent").Field("from_id").Unique().Required().Immutable(),
		edge.From("to", User.Type).Ref("tips_received").Field("to_id").Unique().Required().Immutable(),
	}
}

func (Tip) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id"),
		index.Fields("from_id", "day"),
		index.Fields("to_id"),
	}
}

// UserFrame 是一个人买下（或者靠勋章领到）的头像框。有哪些头像框写在代码里（forum 包的 Frames），
// 戴着哪一个记在用户表的 frame 上。
type UserFrame struct{ ent.Schema }

func (UserFrame) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("frame").MaxLen(40).NotEmpty().Immutable(),
		field.Int("price").Default(0).Immutable(), // 买的时候花了多少（以后调价，已经买的人不受影响）
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (UserFrame) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("frames").Field("user_id").Unique().Required().Immutable(),
	}
}

func (UserFrame) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "frame").Unique(),
	}
}

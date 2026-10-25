package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Wager 是竞猜帖的竞猜：发帖时附带，一个主题最多一个（和投票二选一）。大家用星砂押一个选项，
// 封盘以后楼主或版主开奖，押中的人按押的多少分掉整个彩池。
// 彩池和人数缓存在这张表和选项表上，下注时在同一个事务里更新。
type Wager struct{ ent.Schema }

func (Wager) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id").Unique().Immutable(),
		// 竞猜的问题；空的时候用主题标题。字节上限，业务层限制 120 个字。
		field.String("question").Default("").MaxLen(600),
		// 封盘时间：过了这个时间不能再押。楼主或版主提前封盘时改成封盘那一刻。
		field.Time("closes_at"),
		// open 还没开奖（可能已经封盘）；settled 开过奖；void 作废，押的星砂全退回。
		field.Enum("status").Values("open", "settled", "void").Default("open"),
		// 开奖时选的选项；没人押中时也记着，只是星砂退回。
		field.Int("winner_id").Optional().Nillable(),
		// 开奖或作废的人（自动作废时为空）和时间。
		field.Int("settled_by").Optional().Nillable(),
		field.Time("settled_at").Optional().Nillable(),
		// 彩池：一共押了多少星砂；下注的人数。
		field.Int("pool").Default(0).NonNegative(),
		field.Int("bettors").Default(0).NonNegative(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Wager) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("wager").Field("thread_id").Unique().Required().Immutable(),
		edge.To("options", WagerOption.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("bets", WagerBet.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Wager) Indexes() []ent.Index {
	return []ent.Index{index.Fields("status", "closes_at")} // 每小时找封盘太久还没开奖的
}

// WagerOption 是竞猜的一个选项。position 从 0 开始，按发帖时写的顺序。
type WagerOption struct{ ent.Schema }

func (WagerOption) Fields() []ent.Field {
	return []ent.Field{
		field.Int("wager_id").Immutable(),
		field.Int("position").NonNegative().Immutable(),
		field.String("text").MaxLen(240).NotEmpty(), // 字节上限；业务层限制 60 个字
		field.Int("pool").Default(0).NonNegative(),  // 押在这个选项上的星砂
		field.Int("bettors").Default(0).NonNegative(),
	}
}

func (WagerOption) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("wager", Wager.Type).Ref("options").Field("wager_id").Unique().Required().Immutable(),
		edge.To("bets", WagerBet.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WagerOption) Indexes() []ent.Index {
	return []ent.Index{index.Fields("wager_id", "position").Unique()}
}

// WagerBet 是一个人在一个竞猜里押的注。一个人只能押一个选项，可以加注（amount 加上去）。
// payout 是开奖或作废以后拿回去的星砂（押中的分到的、退回的），没押中是 0。
type WagerBet struct{ ent.Schema }

func (WagerBet) Fields() []ent.Field {
	return []ent.Field{
		field.Int("wager_id").Immutable(),
		field.Int("option_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.Int("amount").Positive(),
		field.Int("payout").Default(0).NonNegative(),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("updated_at").Default(now),
	}
}

func (WagerBet) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("wager", Wager.Type).Ref("bets").Field("wager_id").Unique().Required().Immutable(),
		edge.From("option", WagerOption.Type).Ref("bets").Field("option_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("wager_bets").Field("user_id").Unique().Required().Immutable(),
	}
}

func (WagerBet) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("wager_id", "user_id").Unique(),
		index.Fields("user_id"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Checkin 是一次每日签到。day 是站点时区（SUNKENSTAR_TIMEZONE）里的日期，写成 2006-01-02；
// 同一个人一天只有一条。streak 是签到当天的连续天数，exp 是这次得的经验。
// 用户表上缓存了最近一次签到的日期、连续天数和累计天数，这张表留着历史（以后做签到日历、成就）。
type Checkin struct{ ent.Schema }

func (Checkin) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Int("streak").Positive().Immutable(),
		field.Int("exp").NonNegative().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Checkin) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("checkins").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Checkin) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "day").Unique(),
	}
}

// ExpLog 是经验值的流水：每次加减一条，用户表上的 exp 是它们的和。
// 有了流水才能做"发帖每天最多得多少"（按 day 加起来），以及删帖时把那一楼得的经验扣回去、恢复时还回来（按 post_id / comment_id 找）。
// post_id、comment_id 不建外键：楼层和评论都只做软删除，不会真的删掉。
type ExpLog struct{ ent.Schema }

func (ExpLog) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("amount").Immutable(),
		// checkin 签到；thread、reply、comment 发帖、回帖、楼中楼；revoke 删帖扣回；restore 恢复还回；
		// backfill 升级到有经验值的版本时，按以前发的帖一次补上。
		field.Enum("reason").Values("checkin", "thread", "reply", "comment", "revoke", "restore", "backfill").Immutable(),
		field.Int("post_id").Optional().Nillable().Immutable(),
		field.Int("comment_id").Optional().Nillable().Immutable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ExpLog) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("exp_logs").Field("user_id").Unique().Required().Immutable(),
	}
}

func (ExpLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "day"),
		index.Fields("post_id"),
		index.Fields("comment_id"),
		index.Fields("day"), // 排行榜：一段时间里涨的经验
	}
}

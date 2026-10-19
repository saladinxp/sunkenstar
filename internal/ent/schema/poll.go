package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Poll 是投票帖的投票：发帖时附带，一个主题最多一个。
// 选项在 poll_options 里，每人的选择在 poll_votes 里；票数和参与人数缓存在这两张表上，投票时在同一个事务里更新。
type Poll struct{ ent.Schema }

func (Poll) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id").Unique().Immutable(),
		// 投票的问题；空的时候用主题标题。字节上限，业务层限制 120 个字。
		field.String("question").Default("").MaxLen(600),
		// 每人最多选几项，1 是单选。
		field.Int("max_choices").Default(1).Positive(),
		// 投了才能看结果（楼主和版主随时能看；结束以后谁都能看）。
		field.Bool("hide_results").Default(true),
		// 到这个时间自动结束；空表示不限时。
		field.Time("closes_at").Optional().Nillable(),
		// 楼主或版主提前结束的时间。
		field.Time("closed_at").Optional().Nillable(),
		// 参与的人数（不是票数：多选时一个人投几票）。
		field.Int("voters").Default(0).NonNegative(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Poll) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("poll").Field("thread_id").Unique().Required().Immutable(),
		edge.To("options", PollOption.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("votes", PollVote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// PollOption 是投票的一个选项。position 从 0 开始，按发帖时写的顺序。
type PollOption struct{ ent.Schema }

func (PollOption) Fields() []ent.Field {
	return []ent.Field{
		field.Int("poll_id").Immutable(),
		field.Int("position").NonNegative().Immutable(),
		field.String("text").MaxLen(320).NotEmpty(), // 字节上限；业务层限制 80 个字
		field.Int("votes").Default(0).NonNegative(),
	}
}

func (PollOption) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("poll", Poll.Type).Ref("options").Field("poll_id").Unique().Required().Immutable(),
		edge.To("ballots", PollVote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (PollOption) Indexes() []ent.Index {
	return []ent.Index{index.Fields("poll_id", "position").Unique()}
}

// PollVote 是一个人在一个选项上的一票。多选时一个人有几条；改投时删掉旧的再写新的。
type PollVote struct{ ent.Schema }

func (PollVote) Fields() []ent.Field {
	return []ent.Field{
		field.Int("poll_id").Immutable(),
		field.Int("option_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (PollVote) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("poll", Poll.Type).Ref("votes").Field("poll_id").Unique().Required().Immutable(),
		edge.From("option", PollOption.Type).Ref("ballots").Field("option_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("poll_votes").Field("user_id").Unique().Required().Immutable(),
	}
}

func (PollVote) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("option_id", "user_id").Unique(),
		index.Fields("poll_id", "user_id"),
		index.Fields("user_id"),
	}
}

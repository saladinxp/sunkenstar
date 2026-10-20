package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Draw 是一次抽楼层：楼主或版主从回复里随机抽几层，结果公开显示在 1 楼下面，抽了不能撤销。
// 同一个主题可以抽几次（每次都留着，谁抽的、什么时候、按什么条件、从多少层里抽的都看得到）。
type Draw struct{ ent.Schema }

func (Draw) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id").Immutable(),
		field.Int("user_id").Immutable(), // 抽的人
		field.Int("count").Positive().Immutable(),
		// 只从这一层以前的回复里抽（抽的时候定下来，没填时是当时最新的一层）。
		field.Int("max_floor").NonNegative().Immutable(),
		field.Bool("one_per_user").Default(true).Immutable(),
		field.Bool("skip_author").Default(true).Immutable(), // 不算楼主自己的回复
		field.Int("candidates").NonNegative().Immutable(),   // 符合条件的有几层（每人一次时是几个人）
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Draw) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("draws").Field("thread_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("draws").Field("user_id").Unique().Required().Immutable(),
		edge.To("winners", DrawWinner.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Draw) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("thread_id"),
	}
}

// DrawWinner 是一次抽楼里被抽中的一层。position 是抽出来的先后（从 0 开始）。
type DrawWinner struct{ ent.Schema }

func (DrawWinner) Fields() []ent.Field {
	return []ent.Field{
		field.Int("draw_id").Immutable(),
		field.Int("post_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.Int("floor").Positive().Immutable(),
		field.Int("position").NonNegative().Immutable(),
	}
}

func (DrawWinner) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("draw", Draw.Type).Ref("winners").Field("draw_id").Unique().Required().Immutable(),
		edge.From("post", Post.Type).Ref("draw_wins").Field("post_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("draw_wins").Field("user_id").Unique().Required().Immutable(),
	}
}

func (DrawWinner) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("draw_id", "post_id").Unique(),
		index.Fields("post_id"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Salvage 是"今日沉星"：每天从沉下去的帖子里捞起一个好帖子，放到首页的今日看点里。一天一行。
// 谁被捞、怎么挑写在 forum 包（TodaySalvage）；这里记哪天捞了哪个、当时的分数和沉了几天。
type Salvage struct{ ent.Schema }

func (Salvage) Fields() []ent.Field {
	return []ent.Field{
		field.String("day").MaxLen(10).NotEmpty().Unique().Immutable(), // 2006-01-02，站点时区
		field.Int("thread_id").Immutable(),
		field.Int("score").Default(0).Immutable(),     // 捞起时的分数（表态、收藏、回复算出来的）
		field.Int("sunk_days").Default(0).Immutable(), // 捞起时离最后一次回复过了几天
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Salvage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("salvages").Field("thread_id").Unique().Required().Immutable(),
	}
}

func (Salvage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("thread_id", "created_at"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// ThreadView 是一个主题被看过多少次（见 forum 包 views.go）。单独放一张表：热门的主题每分钟都要写，
// 放在主题上的话，每次都要在变更日志里记一条，日志会越来越大。
type ThreadView struct{ ent.Schema }

func (ThreadView) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id").Unique().Immutable(),
		field.Int("views").Default(0).NonNegative(),
	}
}

func (ThreadView) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("view").Field("thread_id").Unique().Required().Immutable(),
	}
}

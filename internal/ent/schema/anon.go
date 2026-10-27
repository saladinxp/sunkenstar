package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AnonAlias 是一个人在一个匿名主题里的代号编号：楼主是 0，别人按第一次在这个主题里说话（回帖或楼中楼）的先后
// 从 1 往上排。页面上显示成"匿名海獭"这样的名字（编号换算成海洋生物，每个主题的顺序不一样，见 forum.AliasName）。
// 只在匿名主题里有；编号定下来就不变，楼层删了也不收回。
type AnonAlias struct{ ent.Schema }

func (AnonAlias) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.Int("number").NonNegative().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AnonAlias) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("anon_aliases").Field("thread_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("anon_aliases").Field("user_id").Unique().Required().Immutable(),
	}
}

func (AnonAlias) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("thread_id", "user_id").Unique(),
		index.Fields("thread_id", "number").Unique(),
		index.Fields("user_id"),
	}
}

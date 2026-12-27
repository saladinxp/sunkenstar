package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// OldName 是一个人改名以前用的用户名，给他留着：别人注册不了、改不成这个名字，以前的链接和 @旧名 还能找到他。
// 他改回这个名字时这一行就没了；注销、删掉账号时一起没了，名字空出来。见 forum 包 rename.go。
type OldName struct{ ent.Schema }

func (OldName) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("name").MaxLen(80).NotEmpty().Immutable(),
		field.String("name_key").MaxLen(80).NotEmpty().Unique().Immutable(), // 小写形式，和 users.username_key 一样
		field.Time("created_at").Default(now).Immutable(),                   // 什么时候不用的
	}
}

func (OldName) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("old_names").Field("user_id").Unique().Required().Immutable(),
	}
}

func (OldName) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "created_at")}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Reaction 是表情回应。同一个人对同一层楼的同一个表情只能点一次。
type Reaction struct{ ent.Schema }

func (Reaction) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id"),
		field.Int("user_id"),
		field.String("emoji").MaxLen(16).NotEmpty(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Reaction) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("reactions").Field("post_id").Unique().Required(),
		edge.From("user", User.Type).Ref("reactions").Field("user_id").Unique().Required(),
	}
}

func (Reaction) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id", "user_id", "emoji").Unique(),
		index.Fields("created_at"), // 排行榜：一段时间里的表态
	}
}

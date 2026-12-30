package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ModNote 是版主给别的版主留的一句话，写在一个人的版务卡里，本人和别人都看不到。见 forum 包 modnotes.go。
type ModNote struct{ ent.Schema }

func (ModNote) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),   // 说的是谁
		field.Int("author_id").Immutable(), // 谁写的，不建外键：他走了话还留着
		field.String("body").MaxLen(1200).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ModNote) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("staff_notes").Field("user_id").Unique().Required().Immutable(),
	}
}

func (ModNote) Indexes() []ent.Index { return []ent.Index{index.Fields("user_id")} }

package schema

import (
	"regexp"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Board 是版块。
type Board struct{ ent.Schema }

func (Board) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Board) Fields() []ent.Field {
	return []ent.Field{
		field.String("slug").MaxLen(40).Match(regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)).Unique(),
		field.String("name").MaxLen(120).NotEmpty(),
		field.String("description").MaxLen(600).Default(""),
		// color 是固定色板里的名字（见 static/app.css 的 .c-*），不存任意颜色值，这样不需要内联样式。
		field.String("color").MaxLen(16).Default("ink"),
		field.Int("position").Default(0),
		// anonymous 是匿名版块：在这里发的新主题是匿名主题（见 Thread 的 anonymous）。
		field.Bool("anonymous").Default(false),
		field.Int("thread_count").Default(0).NonNegative(),
	}
}

func (Board) Edges() []ent.Edge {
	return []ent.Edge{edge.To("threads", Thread.Type)}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// LinkCard 是一个外面的网址抓来的标题、简介和图（见 forum 包 linkcards.go）。
// 同一个网址只有一行，谁贴了都用它。title 是空的表示没抓到，照样显示成链接。
type LinkCard struct{ ent.Schema }

func (LinkCard) Fields() []ent.Field {
	return []ent.Field{
		field.String("hash").MaxLen(64).Unique().Immutable(), // 网址的 SHA-256：网址太长，不能直接建唯一索引
		field.Text("url").Immutable(),
		field.String("title").MaxLen(600).Default(""),
		field.String("about").MaxLen(1200).Default(""),
		field.String("image").MaxLen(600).Default(""), // 存在本站的小图
		field.Int("tries").Default(0),                 // 连不上试过几次
		field.Time("next_at").Optional().Nillable(),   // 连不上的，什么时候再试；空的不再试
		field.Time("created_at").Default(now).Immutable(),
		field.Time("updated_at").Default(now),
	}
}

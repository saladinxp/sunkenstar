package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Report 是用户对一层楼的举报。版主在举报队列里处理：删掉那层楼（举报变成 resolved），
// 或者忽略（dismissed）。同一个人对同一层楼只能有一条没处理的举报。
// 命中敏感词"标记"表的帖子由系统自动举报：reporter_id 为空，理由是 words，说明里写着命中的词。
// AI 觉得是广告的也由系统举报：reporter_id 为空，理由是 ai，说明里是 AI 说的话（见 forum/aicheck.go）。
// 有图片被图片审查盖住的同样由系统举报，理由是 image，说明里是哪一类（见 forum/picreview.go）。
type Report struct{ ent.Schema }

func (Report) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		field.Int("reporter_id").Optional().Nillable().Immutable(),
		field.Enum("reason").Values("spam", "abuse", "illegal", "other", "words", "ai", "image").Immutable(),
		field.String("note").MaxLen(600).Default(""), // 写了就不改，彻底删除那层楼时清空
		field.Enum("status").Values("open", "resolved", "dismissed").Default("open"),
		// handled_by 是处理的人（版主，或者自己删帖的作者），不建外键。
		field.Int("handled_by").Optional().Nillable(),
		field.Time("handled_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Report) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("reports").Field("post_id").Unique().Required().Immutable(),
		edge.From("reporter", User.Type).Ref("reports").Field("reporter_id").Unique().Immutable(),
	}
}

func (Report) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status", "created_at"),
		index.Fields("post_id"),
		index.Fields("reporter_id", "post_id"),
	}
}

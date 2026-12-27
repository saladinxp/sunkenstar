package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// HeldPost 是先审后发时压下来、等版主看的帖子：新主题（kind=thread）、回帖（kind=reply）或者楼中楼（kind=comment）。
// 版主通过时照常发出去，这一行跟着删掉（帖子本身就是记录，管理日志里也有一条）；
// 驳回时留着，作者能看到理由、拿回原文，过一段时间由后台清掉。
// 内容只有作者和管得了的版主看得到，不进搜索、不算帖子数。
type HeldPost struct{ ent.Schema }

func (HeldPost) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "held_posts"}}
}

func (HeldPost) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("kind").Values("thread", "reply", "comment").Immutable(),
		field.Int("author_id").Immutable(),
		// board_id 是新主题要发到的版块；回帖和楼中楼记下提交时主题所在的版块，管辖范围按主题现在在哪个版块算。
		// 不建外键：删版块时跟着主题一起改（见 forum/boardgone.go）；空版块直接删的，驳回了的还留着原来的编号。
		field.Int("board_id"),
		field.Int("thread_id").Optional().Nillable().Immutable(),
		field.String("title").MaxLen(480).Default("").Immutable(),
		field.Text("body").Immutable(),
		// extra 是发帖页上别的东西（投票、竞猜、今日话题、回复哪一楼、楼中楼在哪层楼下面），JSON，格式见 forum/review.go。
		field.Text("extra").Default("").Immutable(),
		// flagged 是提交时命中的"标记"敏感词，逗号隔开。
		field.String("flagged").MaxLen(600).Default("").Immutable(),
		field.Enum("status").Values("pending", "rejected").Default("pending"),
		field.String("reason").MaxLen(600).Default(""),
		// handled_by 是驳回的版主，不建外键。
		field.Int("handled_by").Optional().Nillable(),
		field.Time("handled_at").Optional().Nillable(),
		// seen_at 是作者看到驳回的时间，没看过的在页面顶上提醒。
		field.Time("seen_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (HeldPost) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("author", User.Type).Ref("held_posts").Field("author_id").Unique().Required().Immutable(),
		edge.From("thread", Thread.Type).Ref("held_posts").Field("thread_id").Unique().Immutable(),
	}
}

func (HeldPost) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status", "created_at"),
		index.Fields("author_id", "status"),
		index.Fields("thread_id", "status"),
	}
}

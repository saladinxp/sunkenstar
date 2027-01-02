package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AICheck 是"让 AI 看看是不是广告"的一条记录：新人发的一层楼对应一行，和发帖在同一个事务里建好，后台一条一条拿去问。
// 帖子内容不抄在这里，问的时候现读；作者改了帖子就重新排队（rev 加一，前一次的回答作废）。规则见 forum/aicheck.go。
//
// 举报够多先藏起来的楼层也记在这里（hidden_by 是 reports，见 forum/reporthide.go）：藏起来以后的事和 AI 藏的一样，
// 没问过 AI 的楼层这时才有这一行。因为图片藏的也一样（hidden_by 是 images，见 forum/picreview.go）。
type AICheck struct{ ent.Schema }

func (AICheck) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "ai_checks"}}
}

func (AICheck) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		// author_id 是楼层的作者，查"我有没有帖子被藏起来"用，不建外键。
		field.Int("author_id").Immutable(),
		// pending 排着队；ok 没事；hidden 藏起来了、等版主看；flagged 没藏、只放进了举报队列；
		// removed 版主看过，删掉了；restored 版主看过，没问题；skipped 不用查了（已经删了、放太久、今天查够了）；failed 没查成。
		field.Enum("status").Values("pending", "ok", "hidden", "flagged", "removed", "restored", "skipped", "failed").Default("pending"),
		// hidden_by 是谁藏的：ai，举报的人够多（reports），或者图片审查（images）。没藏过的都是 ai。
		field.Enum("hidden_by").Values("ai", "reports", "images").Default("ai"),
		field.Int("rev").Default(0),
		field.Int("tries").Default(0),
		// reason 是 AI 说的理由。
		field.String("reason").MaxLen(600).Default(""),
		// 一共用了多少 token（改过帖子、查过几次的加在一起）。
		field.Int("in_tokens").Default(0),
		field.Int("out_tokens").Default(0),
		// handled_by 是处理的版主，不建外键。
		field.Int("handled_by").Optional().Nillable(),
		field.Time("handled_at").Optional().Nillable(),
		// seen_at 是作者知道帖子被藏起来（或者被删掉）的时间，没看过的在页面顶上提醒。
		field.Time("seen_at").Optional().Nillable(),
		field.Time("checked_at").Optional().Nillable(),
		// queued_at 是排进队里的时间，放太久就不查了；due_at 决定先问哪条，问不成的挪到最后，不挡着后面的。
		field.Time("queued_at").Default(now),
		field.Time("due_at").Default(now),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AICheck) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("ai_checks").Field("post_id").Unique().Required().Immutable(),
	}
}

func (AICheck) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id").Unique(),
		index.Fields("status", "due_at"),
		index.Fields("author_id", "status"),
		index.Fields("queued_at"),
	}
}

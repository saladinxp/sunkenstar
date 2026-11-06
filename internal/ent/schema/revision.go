package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PostRevision 是一层楼被改掉的旧版本：每次编辑把改之前的内容（1 楼连标题一起）存一条，楼层上始终是最新的。
// editor_id 是做这次编辑的人（作者自己或版主），created_at 是改的时间，也就是这一版被换掉的时间。
// 发帖后几分钟内作者自己改错字不存（见 forum.EditGrace）。编辑历史只有作者和管得了这个版块的版主看得到。
type PostRevision struct{ ent.Schema }

func (PostRevision) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		// 不建外键，和楼层的 deleted_by 一样：用户本来就不会被删除。
		field.Int("editor_id").Immutable(),
		// 改之前的主题标题；只有 1 楼有，回复楼层是空的。
		field.String("title").MaxLen(480).Default("").Immutable(),
		field.Text("body").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (PostRevision) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("revisions").Field("post_id").Unique().Required().Immutable(),
	}
}

func (PostRevision) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id", "created_at"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Thread 是主题帖。1 楼的内容存在 posts 表里，和回复一样。
type Thread struct{ ent.Schema }

func (Thread) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Thread) Fields() []ent.Field {
	return []ent.Field{
		field.String("title").MaxLen(480).NotEmpty(), // 字节上限；业务层限制 120 个字符
		field.Int("board_id"),
		field.Int("author_id"),
		field.Int("reply_count").Default(0).NonNegative(),
		field.Int("reaction_count").Default(0).NonNegative(),
		field.Float("hot_score").Default(0),
		field.Bool("pinned").Default(false),
		field.Bool("locked").Default(false),
		field.Time("last_post_at").Default(now),
		field.Int("last_poster_id").Optional().Nillable(),
		// 1 楼里第一个变成播放器的视频（规范化以后的地址），有它就是视频帖；发帖、改 1 楼时更新。
		field.String("video_url").Default("").MaxLen(2048),
		// 删除主题也是软删除：列表里不再出现，版主和管理员还能看到、能恢复。
		field.Time("deleted_at").Optional().Nillable(),
		field.Int("deleted_by").Optional().Nillable(),
	}
}

func (Thread) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("board", Board.Type).Ref("threads").Field("board_id").Unique().Required(),
		edge.From("author", User.Type).Ref("threads").Field("author_id").Unique().Required(),
		edge.From("last_poster", User.Type).Ref("last_posted_threads").Field("last_poster_id").Unique(),
		edge.To("posts", Post.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Thread) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("board_id", "last_post_at"),
		index.Fields("hot_score"),
		index.Fields("last_post_at"),
		index.Fields("created_at"),
		index.Fields("author_id"),
	}
}

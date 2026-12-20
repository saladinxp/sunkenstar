package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Attachment 是帖子里的一个附件（ZIP、PDF 这些）：谁传的、叫什么、存在哪、跟着哪层楼（见 forum 包 attachments.go）。
type Attachment struct{ ent.Schema }

func (Attachment) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		// code 是地址 /files/<code> 里的那一段，随机的，猜不出来。
		field.String("code").MaxLen(32).NotEmpty().Unique().Immutable(),
		// key 是 年/月/内容哈希.扩展名，和图片放在同一个目录里。
		field.String("key").MaxLen(64).NotEmpty().Immutable(),
		field.String("name").MaxLen(400).NotEmpty().Immutable(), // 原来的文件名
		field.Int("size").NonNegative().Immutable(),
		// post_id 是写着它的那一层楼：看得到那层楼的人才能下载。还没发出去、从帖子里删掉了的是空的，只有传的人自己能下载。
		field.Int("post_id").Optional().Nillable(),
		// loose_at 是从什么时候起没有哪层楼写着它（post_id 是空的）：传上来还没发、从帖子里删掉了。
		// 太久没人用的后台会删掉。v0.9.3 以前传的是空的，第一次清理时从那一刻算起。
		field.Time("loose_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Attachment) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("attachments").Field("user_id").Unique().Required().Immutable(),
		edge.From("post", Post.Type).Ref("attachments").Field("post_id").Unique(),
	}
}

func (Attachment) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "created_at"),
		index.Fields("post_id"),
	}
}

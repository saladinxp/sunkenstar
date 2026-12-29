package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Comment 是楼中楼：挂在某一层楼下面的短评论，只有一行，不能编辑。
// reply_to_user_id 是回复楼中楼里的某个人时那个人的 ID，显示成"回复 @某某"。
// 删除是软删除（留着给管理日志和备份），删掉的评论不再显示。
type Comment struct{ ent.Schema }

func (Comment) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		field.Int("author_id").Immutable(),
		field.Int("reply_to_user_id").Optional().Nillable().Immutable(),
		field.Text("body").NotEmpty(), // 发出去以后不能改，只有彻底删除时清空（见 forum/purge.go）
		// body_html 在写入时渲染好（只有行内格式、链接和 @），读取时直接输出。
		field.Text("body_html"),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("deleted_at").Optional().Nillable(),
		field.Int("deleted_by").Optional().Nillable(),
	}
}

func (Comment) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("comments").Field("post_id").Unique().Required().Immutable(),
		edge.From("author", User.Type).Ref("comments").Field("author_id").Unique().Required().Immutable(),
		edge.From("reply_to_user", User.Type).Ref("comment_replies").Field("reply_to_user_id").Unique().Immutable(),
		edge.To("notifications", Notification.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Comment) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id", "created_at"),
		index.Fields("author_id", "created_at"),
		index.Fields("created_at"), // 数据统计：一段时间里的楼中楼
	}
}

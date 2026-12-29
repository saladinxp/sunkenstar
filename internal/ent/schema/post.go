package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Post 是楼层。floor=1 是楼主的正文。
type Post struct{ ent.Schema }

func (Post) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Post) Fields() []ent.Field {
	return []ent.Field{
		field.Int("thread_id"),
		field.Int("author_id"),
		field.Int("floor").Positive(),
		field.Text("body").NotEmpty(),
		// body_html 在写入时渲染好，读取时直接输出，不再跑 Markdown。
		field.Text("body_html"),
		field.Int("reply_to_floor").Optional().Nillable(),
		field.Time("edited_at").Optional().Nillable(),
		// 删除是软删除：楼层号连续、按楼层号分页，所以不能真的删掉这一行。
		// deleted_by 是删除的人（作者自己或版主），不建外键，用户本来就不会被删除。
		field.Time("deleted_at").Optional().Nillable(),
		field.Int("deleted_by").Optional().Nillable(),
		// 彻底删除的时间（见 forum/purge.go）：内容清空了，不能恢复，这一行留着是为了楼层号连得上。deleted_by 换成彻底删除的人。
		field.Time("purged_at").Optional().Nillable(),
		// 挪楼层（见 forum/moveposts.go）。moved_to 不为空的一行是挪走以后留在原处的空位：它自己没有内容，算删掉的，
		// 记着挪走的是哪层楼（楼层 ID，以后再挪也找得到）。moved_from 是从哪个主题挪过来的。都不建外键。
		field.Int("moved_to").Optional().Nillable(),
		field.Int("moved_from").Optional().Nillable(),
		// 收到的打赏：一共多少星砂、打赏了几次（tips 表的和，楼层底部直接显示）。
		field.Int("tip_total").Default(0),
		field.Int("tip_count").Default(0),
		// 图片放不放进星图（见 forum/pics.go）：0 照常放，1 作者不让放，2 版主拿掉的（作者放不回来）。
		field.Int("pics_off").Default(0),
	}
}

func (Post) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("thread", Thread.Type).Ref("posts").Field("thread_id").Unique().Required(),
		edge.From("author", User.Type).Ref("posts").Field("author_id").Unique().Required(),
		edge.To("reactions", Reaction.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("reports", Report.Type),
		edge.To("ai_checks", AICheck.Type),
		edge.To("notifications", Notification.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("comments", Comment.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("dice_rolls", DiceRoll.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("draw_wins", DrawWinner.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tips", Tip.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("revisions", PostRevision.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("pics", Pic.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("attachments", Attachment.Type).Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

func (Post) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("thread_id", "floor").Unique(),
		index.Fields("author_id"),
		index.Fields("created_at"), // 排行榜：一段时间里的新回复
		// 后台的回收站按删掉的先后排
		index.Fields("deleted_at", "id").StorageKey("post_bin").Annotations(entsql.IndexWhere("deleted_at IS NOT NULL")),
		// 挪回来的时候找原来的空位
		index.Fields("moved_to").StorageKey("post_moved_to").Annotations(entsql.IndexWhere("moved_to IS NOT NULL")),
	}
}

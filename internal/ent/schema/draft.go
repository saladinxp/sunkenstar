package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Draft 是一个人写到一半、没发出去的东西（见 forum 包 drafts.go）。只有本人看得到，后台也没有地方看。私信的不存。
// 写得很勤，和读到哪了一样不进变更日志。
type Draft struct{ ent.Schema }

func (Draft) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("key"),      // 写在哪：new 是发新帖，reply-主题 ID 是回帖，edit-楼层 ID 是编辑
		field.String("rev"),      // 哪一版，每存一次换一个，页面脚本随机取的
		field.Text("content"),    // 改过的输入框，JSON：[[同名的第几个, 名字, 内容], ...]
		field.Time("updated_at"), // 最后一次存的时间
	}
}

func (Draft) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("drafts").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Draft) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("key", "user_id").Unique(), // 拆出来的主题放回去时按 key 找
		index.Fields("user_id", "updated_at"),   // 草稿箱按时间倒序
		index.Fields("updated_at"),              // 清理很久没动过的
	}
}

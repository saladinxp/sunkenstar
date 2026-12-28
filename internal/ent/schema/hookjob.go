package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// HookJob 是排着要发的一条群通知（Webhook）：发给哪个地址、什么事、写好的内容。发出去就删，怎么试都没送到的也删，
// 所以平时是空的。论坛重启、升级时没发完的留在这里，起来以后接着发，见 web 包 webhooks.go。
type HookJob struct{ ent.Schema }

func (HookJob) Fields() []ent.Field {
	return []ent.Field{
		field.String("hook_id").MaxLen(20).NotEmpty().Immutable(), // 设置里那个地址的编号（forum.Webhook 的 ID），设置不是表，没有外键
		field.String("event").MaxLen(40).NotEmpty().Immutable(),
		field.String("delivery").MaxLen(40).NotEmpty().Immutable(), // 发出去的编号，重发时不变，收的一方拿它去重
		field.Text("payload").Immutable(),                          // 给程序的 JSON
		field.Text("message").Immutable(),                          // 给群机器人的一段话
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (HookJob) Indexes() []ent.Index {
	return []ent.Index{index.Fields("hook_id")} // 一个地址最多两百条，按编号排不用另外建
}

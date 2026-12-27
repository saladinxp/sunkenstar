package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Conversation 是两个人之间的私信对话。一对人只有一个对话：user_a 是 ID 小的那个，user_b 是大的。
// 每一边各记自己读到哪条（a_read、b_read，存消息 ID）和"删除对话"时清到哪条（a_cleared、b_cleared）：
// 删掉的只是自己这边看不到，对方那边还在；以后有新消息时对话会重新出现，只显示清空以后的。
type Conversation struct{ ent.Schema }

func (Conversation) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Conversation) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_a").Immutable(),
		field.Int("user_b").Immutable(),
		field.Int("starter_id").Immutable(), // 先开口的人
		field.Int("last_message_id").Default(0),
		field.Time("last_message_at").Default(now),
		field.Int("message_count").Default(0),
		field.Int("a_read").Default(0),
		field.Int("b_read").Default(0),
		field.Int("a_cleared").Default(0),
		field.Int("b_cleared").Default(0),
		// welcome_by 是自动发的欢迎私信用的是谁的名义（见 forum 包 welcome.go），空的是没发过。对方回话以前，不在他的收件箱里列出来。
		field.Int("welcome_by").Optional().Nillable(),
	}
}

func (Conversation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("peer_a", User.Type).Ref("conversations_a").Field("user_a").Unique().Required().Immutable(),
		edge.From("peer_b", User.Type).Ref("conversations_b").Field("user_b").Unique().Required().Immutable(),
		edge.To("messages", Message.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Conversation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_a", "user_b").Unique(),
		index.Fields("user_a", "last_message_at"), // 收件箱按最后一条消息倒序
		index.Fields("user_b", "last_message_at"),
		index.Fields("starter_id", "created_at"), // 每天开新对话的次数限制
		index.Fields("welcome_by").StorageKey("conversation_welcome").Annotations(entsql.IndexWhere("welcome_by IS NOT NULL")),
	}
}

// Message 是对话里的一条私信。发出去以后不能改，也不能单条撤回（要撤回只能"删除对话"清掉自己这边）。
type Message struct{ ent.Schema }

func (Message) Fields() []ent.Field {
	return []ent.Field{
		field.Int("conversation_id").Immutable(),
		field.Int("sender_id").Immutable(),
		field.Text("body").Immutable(),
		field.Text("body_html").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Message) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("conversation", Conversation.Type).Ref("messages").Field("conversation_id").Unique().Required().Immutable(),
		edge.From("sender", User.Type).Ref("messages").Field("sender_id").Unique().Required().Immutable(),
	}
}

func (Message) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("conversation_id", "id"),
		index.Fields("sender_id", "created_at"), // 发送频率限制
	}
}

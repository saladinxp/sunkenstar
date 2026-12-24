package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PushSub 是一台开了推送的设备：浏览器给的地址和密钥（见 forum 包 push.go、webpush 包）。
// 跟着登录走：退出登录、让这台设备退出，这一行就没了，以后不会再推到那台设备上。
type PushSub struct{ ent.Schema }

func (PushSub) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("push_subs")}
}

func (PushSub) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id"),
		field.Int("session_id"),
		// 有了地址就能往这台设备上推东西（还要有我们的私钥），当凭据看待，不写进日志。
		field.String("endpoint").MaxLen(2000).Unique().Immutable().Sensitive(),
		field.Bytes("key").MaxLen(65).Sensitive(),
		field.Bytes("auth").MaxLen(16).Sensitive(),
		field.String("lang").MaxLen(10).Default(""), // 开的时候页面是什么语言，推的字就用什么语言
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (PushSub) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("push_subs").Field("user_id").Unique().Required(),
		edge.From("session", Session.Type).Ref("push_subs").Field("session_id").Unique().Required(),
	}
}

func (PushSub) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id"), index.Fields("session_id")}
}

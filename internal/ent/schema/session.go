package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Session 是登录会话。数据库只保存令牌的 SHA-256，令牌原文只在 Cookie 里。
type Session struct{ ent.Schema }

func (Session) Fields() []ent.Field {
	return []ent.Field{
		field.String("token_hash").NotEmpty().Unique().Immutable().Sensitive(),
		field.Int("user_id"),
		field.Time("expires_at"),
		// ip、user_agent 登录时记一次，以后跟着 last_seen_at 一起更新（换了网络、升级了浏览器）。
		field.String("ip").MaxLen(64).Default(""),
		field.String("user_agent").MaxLen(512).Default(""),
		// last_seen_at 是最近一次用这个登录打开页面的时间，给"登录设备"看的，最多十分钟更新一次。
		// 有这个功能之前登录的，下次打开页面以前是空的。
		field.Time("last_seen_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Session) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("sessions").Field("user_id").Unique().Required(),
		edge.To("push_subs", PushSub.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Session) Indexes() []ent.Index {
	return []ent.Index{index.Fields("expires_at"), index.Fields("user_id")}
}

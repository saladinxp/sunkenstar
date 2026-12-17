package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// MailNote 记着上一封提醒邮件：什么时候给这个人发的、讲到了什么时候的事（见 forum 包 mailnotes.go）。没发过的人没有这一行。
type MailNote struct{ ent.Schema }

func (MailNote) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Unique().Immutable(),
		field.Time("sent_at"),                          // 上一次发（试着发也算）是什么时候
		field.Time("told_until").Optional().Nillable(), // 这个时间以前的事已经写进信里发出去了
		field.Bool("failed").Default(false),            // 上一封没发出去
	}
}

func (MailNote) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("mail_note").Field("user_id").Unique().Required().Immutable(),
	}
}

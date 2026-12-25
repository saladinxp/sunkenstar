package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Digest 记着一个用户上次是什么时候来的、他不在的时候发过几封热帖邮件（见 forum 包 digest.go）。
// 站长打开热帖邮件时才有，关掉就全部删掉。
type Digest struct{ ent.Schema }

func (Digest) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Unique().Immutable(),
		field.Time("seen_at"),                        // 上次来是什么时候，差一个小时以内
		field.Time("tried_at").Optional().Nillable(), // 他走了以后，上一次发（或者凑不够帖子没发）是什么时候
		field.Int("times").Default(0),                // 他走了以后发出去几封了
		field.Bool("skipped").Default(false),         // 上一次没发成：没发出去，或者帖子不够
	}
}

func (Digest) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("digest").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Digest) Indexes() []ent.Index {
	return []ent.Index{index.Fields("seen_at")}
}

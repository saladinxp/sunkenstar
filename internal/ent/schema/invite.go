package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Invite 是一个邀请码。站长把注册方式设成"凭邀请码"时，注册要填一个还能用的邀请码；
// 开放注册时带着邀请链接来的人也记下用的哪个（用户表的 invite_id），看得出是谁带来的。
// 每用一次 uses 加一，到 max_uses 就用完了；过了 expires_at 或者被作废（revoked_at）也不能再用。
// 邀请码不删除，作废了还留着，看得到以前谁用它注册过。
type Invite struct{ ent.Schema }

func (Invite) Fields() []ent.Field {
	return []ent.Field{
		field.String("code").MaxLen(32).NotEmpty().Unique().Immutable(),
		field.Int("created_by").Immutable(),
		// 备注：发给谁、发在哪儿，只有后台看得到。
		field.String("note").MaxLen(400).Default(""),
		field.Int("max_uses").Positive().Default(1),
		field.Int("uses").NonNegative().Default(0),
		field.Time("expires_at").Optional().Nillable(),
		field.Time("revoked_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Invite) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("creator", User.Type).Ref("invites").Field("created_by").Unique().Required().Immutable(),
	}
}

func (Invite) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
	}
}

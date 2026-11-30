package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// UserToken 是发到邮箱里的一次性令牌：找回密码、验证邮箱、邮件登录。
// 和会话一样，数据库只保存令牌的 SHA-256，令牌原文只在邮件的链接里。
type UserToken struct{ ent.Schema }

func (UserToken) Fields() []ent.Field {
	return []ent.Field{
		field.String("token_hash").NotEmpty().Unique().Immutable().Sensitive(),
		field.Int("user_id").Immutable(),
		field.Enum("kind").Values("reset_password", "verify_email", "login_link").Immutable(),
		// email 是令牌发到的地址。以后能改邮箱了，改过邮箱以后发到旧邮箱的链接就作废。
		field.String("email").MaxLen(254).Immutable(),
		field.Time("expires_at").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (UserToken) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("tokens").Field("user_id").Unique().Required().Immutable(),
	}
}

func (UserToken) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "kind", "created_at"),
		index.Fields("expires_at"),
	}
}

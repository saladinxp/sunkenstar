package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Identity 是绑定到用户的第三方账号（QQ、微信、GitHub、Google、Discord 的 OAuth 登录）。
// subject 是对方网站上不会变的用户 ID（QQ 和微信的 openid、GitHub 和 Discord 的数字 ID、Google 的 sub），
// 手机号也存在这里：provider 是 phone，subject 是 +86 开头的号码，login 是打了码的。
// 站长自己的统一登录（OpenID Connect）provider 是 oidc，subject 前面带着是哪一家的（见 forum.OIDCSubject）。
// login 是对方网站上的名字，只用来在账号设置里显示"已绑定 @octocat"，每次登录时更新。
// 一个第三方账号只能绑定一个用户，一个用户在每个网站只能绑定一个账号。
type Identity struct{ ent.Schema }

func (Identity) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("provider").MaxLen(20).NotEmpty().Immutable(),
		field.String("subject").MaxLen(255).NotEmpty().Immutable(),
		field.String("login").MaxLen(255).Default(""),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("last_used_at").Optional().Nillable(),
	}
}

func (Identity) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("identities").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Identity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("provider", "subject").Unique(),
		index.Fields("user_id", "provider").Unique(),
	}
}

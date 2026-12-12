package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// APIToken 是管理员给程序（AI 助手、脚本）的一把钥匙：带着它能调用 /api/v1 的接口，以这个管理员的身份做事。
// 建版块、处理帖子都算在这个管理员头上；发帖、回帖可以用一个单独的账号（poster，见 User 的 bot），不填就用管理员自己的名字。
// 令牌本身只在生成时显示一次，库里只存 SHA-256；tail 是最后 4 位，后台列表里认得出是哪一个。作废就是删掉这一行。
type APIToken struct{ ent.Schema }

func (APIToken) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("poster_id").Optional().Nillable().Immutable(),
		field.String("name").MaxLen(120).NotEmpty(),
		field.String("token_hash").MaxLen(64).NotEmpty().Unique().Immutable(),
		field.String("tail").MaxLen(8).Default("").Immutable(),
		// 能做哪些事，逗号分开（见 forum/apitokens.go 的 APIScopes）。看东西不用写，都能看。
		field.String("scopes").MaxLen(200).Default(""),
		field.Time("expires_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("last_used_at").Optional().Nillable(),
		field.String("last_ip").MaxLen(64).Default(""),
	}
}

func (APIToken) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("api_tokens").Field("user_id").Unique().Required().Immutable(),
		edge.From("poster", User.Type).Ref("poster_tokens").Field("poster_id").Unique().Immutable(),
	}
}

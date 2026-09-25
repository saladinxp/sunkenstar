package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Passkey 是用户登记的一个 Passkey（WebAuthn 凭据）。网站只存公钥，私钥在用户的设备或密码管理器里。
// credential_id 是凭据 ID 的 base64url（登录时浏览器发回来，用它找到是谁），data 是 go-webauthn 的
// Credential 序列化成的 JSON（公钥、签名计数、传输方式、备份标记……）。都存成文本，备份和换数据库不用特殊处理。
type Passkey struct{ ent.Schema }

func (Passkey) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("credential_id").MaxLen(1400).NotEmpty().Unique().Immutable(),
		field.String("name").MaxLen(60).NotEmpty(),
		field.Text("data").NotEmpty(),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("last_used_at").Optional().Nillable(),
	}
}

func (Passkey) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("passkeys").Field("user_id").Unique().Required().Immutable(),
	}
}

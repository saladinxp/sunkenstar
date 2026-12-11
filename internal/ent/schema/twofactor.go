package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// TwoFactor 是一个人的两步验证（手机验证器上的 6 位数，TOTP）。一人最多一行，有这一行就是打开了；关掉就删掉。
// 单独放一张表，不放在用户表上：每次打开页面都会读用户，密钥没必要跟着到处走。
type TwoFactor struct{ ent.Schema }

func (TwoFactor) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "two_factors"}}
}

func (TwoFactor) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Unique().Immutable(),
		// secret 是和验证器共用的密钥（base32）。要用它算出验证码来核对，没法像密码那样只存哈希。
		field.String("secret").MaxLen(64).NotEmpty().Sensitive().Immutable(),
		// last_step 是最近一次用掉的验证码是第几个 30 秒的。同一个验证码只能用一次，
		// 被人从背后看到、或者被钓鱼页面骗走的，本人用过以后就没用了。
		field.Int64("last_step").Default(0),
		// recovery 是还没用过的恢复码的 SHA-256，逗号隔开。恢复码原文只在生成的时候显示一次。
		field.String("recovery").MaxLen(2000).Default("").Sensitive(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (TwoFactor) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("two_factor").Field("user_id").Unique().Required().Immutable(),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// TopupBatch 是一批充值码（官方插件"星砂充值"，默认关闭，见 forum/topup.go）：一次生成的，每个值一样多。
type TopupBatch struct{ ent.Schema }

func (TopupBatch) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").MaxLen(180).Default("").Immutable(), // 站长自己看的备注，比如放在哪家店卖
		field.Int("amount").Positive().Immutable(),               // 一个码值多少星砂
		field.Int("count").Positive().Immutable(),                // 一共几个
		field.Bool("off").Default(false),                         // 停用了，没用过的都不能再用
		field.Time("expires_at").Optional().Nillable().Immutable(),
		// 哪个管理员生成的。不建外键：注销的人留着。
		field.Int("created_by").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (TopupBatch) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("codes", TopupCode.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// TopupCode 是一个充值码，只能用一次。存的是原样的码：站长要能随时再把没卖掉的抄出来。
type TopupCode struct{ ent.Schema }

func (TopupCode) Fields() []ent.Field {
	return []ent.Field{
		field.Int("batch_id").Immutable(),
		field.String("code").MaxLen(32).NotEmpty().Unique().Immutable(), // 大写，不带横线
		// 谁用的。不建外键：注销的人留着，用过的码不能因为他走了又能用。
		field.Int("used_by").Optional().Nillable(),
		field.Time("used_at").Optional().Nillable(),
	}
}

func (TopupCode) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("batch", TopupBatch.Type).Ref("codes").Field("batch_id").Unique().Required().Immutable(),
	}
}

func (TopupCode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("batch_id", "used_at"),
	}
}

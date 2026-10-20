package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// DiceRoll 是楼层里一个骰子掷出来的结果：发帖时由服务器掷，之后不再改。
// seq 是这一层里第几个骰子（从 0 开始），渲染时按顺序把结果填进 /roll 那几行。
type DiceRoll struct{ ent.Schema }

func (DiceRoll) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		field.Int("seq").NonNegative().Immutable(),
		// 规范的写法，例如 2d6+3。
		field.String("expr").MaxLen(40).NotEmpty().Immutable(),
		// 每个骰子的点数，空格隔开，例如 "4 1"。
		field.String("faces").MaxLen(200).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (DiceRoll) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("dice_rolls").Field("post_id").Unique().Required().Immutable(),
	}
}

func (DiceRoll) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id", "seq").Unique(),
	}
}

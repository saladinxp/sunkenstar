package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// UserBadge 是一个人拿到的一枚勋章。有哪些勋章、怎么拿写在代码里（forum 包的 Badges），
// 这里只记谁在什么时候拿到了哪一枚。拿到了就不收回，删帖也不收。
type UserBadge struct{ ent.Schema }

func (UserBadge) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		// 勋章的代号，例如 sofa。代码里删掉的勋章，表里留着的记录不显示。
		field.String("badge").MaxLen(40).NotEmpty().Immutable(),
		// 在哪层楼拿到的（抢到沙发的那层、被抽中的那层……），和楼层无关的勋章为空。
		// 不建外键：楼层被彻底删掉时勋章照样留着，只是没有链接。
		field.Int("post_id").Optional().Nillable().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
		// 本人看到了没有（通知页的"新勋章"），没看到的算进铃铛上的数字。
		field.Time("seen_at").Optional().Nillable(),
	}
}

func (UserBadge) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("badges").Field("user_id").Unique().Required().Immutable(),
	}
}

func (UserBadge) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "badge").Unique(),
	}
}

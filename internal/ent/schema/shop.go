package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ShopItem 是星砂商城上架的一件东西（官方插件，默认关闭，见 forum/shop.go）。
type ShopItem struct{ ent.Schema }

func (ShopItem) Fields() []ent.Field {
	return []ent.Field{
		// badge 本站的勋章，换到马上戴上；code 一人一个的兑换码，换到马上给；manual 要管理员动手的（寄东西、改头衔）；
		// vip 会员，换到马上开通（官方插件，见 forum/vip.go）；bump、tint 是用在自己帖子上的道具：顶上去、标题上颜色（见 forum/props.go）。
		field.Enum("kind").Values("badge", "code", "manual", "vip", "bump", "tint").Immutable(),
		field.String("name").MaxLen(180).NotEmpty(),
		field.String("about").MaxLen(1200).Default(""),
		field.Int("badge").Default(0),     // kind 是 badge 时：site_badges 的 ID，不建外键，勋章删了这件就换不了
		field.Int("days").Default(0),      // kind 是 vip 时开通几天，是 tint 时亮几天
		field.Int("price").Default(0),     // 多少星砂，0 是免费领
		field.Int("stock").Default(-1),    // 还剩几件，-1 是不限；code 不看它，看还有几个码没发出去
		field.Int("per_user").Default(0),  // 每人最多换几件，0 是不限（勋章总是一枚）
		field.Int("min_level").Default(0), // 几级才能换
		// 自己传的图，空的是用自带的图案。image_full 为真时铺满卡片的上半块（照片），不然当图标放在中间。
		field.String("image").MaxLen(500).Default(""),
		field.Bool("image_full").Default(false),
		field.String("ask").MaxLen(400).Default(""), // manual：换的时候让人填什么（收货地址、想要的头衔）
		field.Int("sold").Default(0),                // 换出去几件，退掉的不算
		field.Bool("off").Default(false),            // 下架了
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ShopItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("codes", ShopCode.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("orders", ShopOrder.Type).Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

// ShopCode 是一个还没发出去的兑换码。发出去以后写进订单里，这一行就删掉。
type ShopCode struct{ ent.Schema }

func (ShopCode) Fields() []ent.Field {
	return []ent.Field{
		field.Int("item_id").Immutable(),
		field.String("code").MaxLen(800).NotEmpty().Immutable(),
	}
}

func (ShopCode) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("item", ShopItem.Type).Ref("codes").Field("item_id").Unique().Required().Immutable(),
	}
}

func (ShopCode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("item_id", "code").Unique(),
	}
}

// ShopOrder 是一个人换的一件。名字、价钱都抄一份：东西以后改了、删了，这一单还看得明白。
type ShopOrder struct{ ent.Schema }

func (ShopOrder) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("item_id").Optional().Nillable(),
		field.String("key").MaxLen(40).NotEmpty().Immutable(), // 点一次确定一个，连点两下只算一次
		field.Enum("kind").Values("badge", "code", "manual", "vip", "bump", "tint").Immutable(),
		field.String("name").MaxLen(180).NotEmpty().Immutable(),
		field.Int("price").Immutable(),
		field.Int("badge").Default(0).Immutable(),
		field.Int("days").Default(0).Immutable(), // 会员开通了几天、标题亮几天，退的时候照着减
		// 道具用在哪个主题上。不建外键，和 badge 一样。
		field.Int("thread_id").Default(0).Immutable(),
		field.String("code").MaxLen(800).Default("").Immutable(),
		field.String("input").MaxLen(1200).Default("").Immutable(), // 换的人填的
		field.Enum("status").Values("wait", "done", "refunded").Default("done"),
		field.String("reply").MaxLen(1200).Default(""), // 管理员处理时写的
		// 哪个管理员处理的。不建外键：注销的人留着。
		field.Int("handled_by").Optional().Nillable(),
		field.Time("handled_at").Optional().Nillable(),
		field.Bool("unseen").Default(false), // 处理完了本人还没看过，算进铃铛
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (ShopOrder) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("shop_orders").Field("user_id").Unique().Required().Immutable(),
		edge.From("item", ShopItem.Type).Ref("orders").Field("item_id").Unique(),
	}
}

func (ShopOrder) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "key").Unique(),
		index.Fields("status", "id"),
		index.Fields("item_id"),
	}
}

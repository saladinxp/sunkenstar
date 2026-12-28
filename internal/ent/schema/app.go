package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// App 是站长接上的一个外部程序：商城、抽奖、同步机器人。它在外面跑，只能靠一把密钥调用接口、让用户用论坛账号登录它，
// 碰不到数据库。能做什么、每天最多加多少星砂，都是站长定的（见 forum/apps.go）。
// 密钥只在生成时显示一次，库里只存 SHA-256；作废以后 key_hash 换成一个对不上任何密钥的值，tail 是空的，换一把就能接着用。
type App struct{ ent.Schema }

func (App) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id"),                         // 管它的管理员，密钥是谁生成的就是谁
		field.Int("poster_id").Optional().Nillable(), // 勾了发帖时，用哪个机器人账号发
		field.String("name").MaxLen(120).NotEmpty(),
		field.String("about").MaxLen(300).Default(""), // 用户点同意之前看到的一句话
		field.String("home_url").MaxLen(500).NotEmpty(),
		field.String("callbacks").MaxLen(2600).Default(""), // 登录完跳回哪些地址，一行一个；空的是不能用论坛账号登录
		field.String("client_id").MaxLen(40).NotEmpty().Unique().Immutable(),
		field.String("key_hash").MaxLen(64).NotEmpty().Unique(),
		field.String("tail").MaxLen(8).Default(""),
		field.String("scopes").MaxLen(200).Default(""), // 能做哪些事，逗号分开
		field.Int("coin_cap").Default(0),               // 每天最多加多少星砂，0 是只能扣
		field.Int("vip_cap").Default(0),                // 每天最多给几天会员，所有人加起来，0 是给不了
		field.String("badges").MaxLen(600).Default(""), // 只能发这几枚勋章（site_badges 的 ID，逗号分开），空的是都能发
		field.Bool("disabled").Default(false),
		// 在论坛里露面（见 forum/appcards.go）。
		field.String("places").MaxLen(60).Default(""),      // 能在哪几个地方放卡片：home、thread、user，逗号分开
		field.String("audience").MaxLen(10).Default("all"), // 谁看得到：all、members、staff
		field.Int("home_pos").Default(1),                   // 在首页排第几
		field.Bool("away").Default(false),                  // 先收起来：哪里都不显示，别的照常
		field.String("card_url").MaxLen(500).Default(""),   // 卡片上的按钮按下去，论坛去问它的哪个地址
		field.Time("created_at").Default(now).Immutable(),
		field.Time("last_used_at").Optional().Nillable(),
		field.String("last_ip").MaxLen(64).Default(""),
	}
}

func (App) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("apps").Field("user_id").Unique().Required(),
		edge.From("poster", User.Type).Ref("poster_apps").Field("poster_id").Unique(),
		edge.To("grants", AppGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("coins", AppCoin.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("vips", AppVIP.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("notes", AppNote.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("cards", AppCard.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("hides", AppHide.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// AppGrant 是一个用户同意了用论坛账号登录这个应用，scopes 是他同意的另外几样（扣星砂、发通知、看邮箱）。
// 应用后来多要了一样，下次登录要重新问；他在设置里取消，这一行就删掉。
type AppGrant struct{ ent.Schema }

func (AppGrant) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("app_id").Immutable(),
		field.String("scopes").MaxLen(200).Default(""),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("used_at").Default(now), // 上次登录
	}
}

func (AppGrant) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("app_grants").Field("user_id").Unique().Required().Immutable(),
		edge.From("app", App.Type).Ref("grants").Field("app_id").Unique().Required().Immutable(),
	}
}

func (AppGrant) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "app_id").Unique(),
		index.Fields("app_id"),
	}
}

// AppCoin 是应用加减的一笔星砂。key 是应用给这一笔起的名字：同一个 key 再来一次不重复算，原样说上次的结果。
// 用户看的流水照样写在 coin_logs 里，和这一行在同一个事务。
type AppCoin struct{ ent.Schema }

func (AppCoin) Fields() []ent.Field {
	return []ent.Field{
		field.Int("app_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.String("key").MaxLen(80).NotEmpty().Immutable(),
		field.Int("amount").Immutable(),
		field.Int("balance").Immutable(), // 这一笔之后的余额
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AppCoin) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("app", App.Type).Ref("coins").Field("app_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("app_coins").Field("user_id").Unique().Required().Immutable(),
	}
}

func (AppCoin) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("app_id", "key").Unique(),
		index.Fields("app_id", "day"),
		index.Fields("user_id"),
	}
}

// AppVIP 是应用给的一笔会员天数，或者退掉的一笔（days 是负数或者 0）。key 和 AppCoin 的一样。
//
// starts_at 到 ends_at 是给的这几天排在什么时候：会员是一笔接一笔往后排的，退的时候只收得回这一段里没用完的，
// 别的应用、商城、站长给的都不动。前面有一笔退掉了，排在后面的要跟着往前挪（见 forum/appvip.go）。
type AppVIP struct{ ent.Schema }

func (AppVIP) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("app_vips")}
}

func (AppVIP) Fields() []ent.Field {
	return []ent.Field{
		field.Int("app_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.String("key").MaxLen(80).NotEmpty().Immutable(),
		field.Int("days").Immutable(),
		field.Time("until").Immutable(), // 做完这一笔，他的会员到什么时候
		field.Time("starts_at").Optional().Nillable(),
		field.Time("ends_at").Optional().Nillable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AppVIP) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("app", App.Type).Ref("vips").Field("app_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("app_vips").Field("user_id").Unique().Required().Immutable(),
	}
}

func (AppVIP) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("app_id", "key").Unique(),
		index.Fields("app_id", "day"),
		index.Fields("user_id"),
	}
}

// AppNote 是应用发给用户的一条通知。它和帖子没有关系，所以不放在 notifications 里（那里一条对着一层楼）。
type AppNote struct{ ent.Schema }

func (AppNote) Fields() []ent.Field {
	return []ent.Field{
		field.Int("app_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.String("key").MaxLen(80).Optional().Nillable().Immutable(), // 和 AppCoin 的一样，不写就不查重
		field.String("text").MaxLen(1200).NotEmpty().Immutable(),
		field.String("link").MaxLen(1000).Default("").Immutable(), // 站内的根路径，或者应用自己网站上的完整地址
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.Time("read_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AppNote) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("app", App.Type).Ref("notes").Field("app_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("app_notes").Field("user_id").Unique().Required().Immutable(),
	}
}

func (AppNote) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("app_id", "key").Unique(),
		index.Fields("user_id", "created_at"),
		index.Fields("user_id", "read_at"),
	}
}

// AppCard 是应用在论坛里放的一张卡片。应用只给内容（body，一段 JSON，格式见 forum/cardbody.go），长什么样由论坛画。
//
// slot 说的是放在哪：home 是首页，t12 是 12 号主题里，u5 是 5 号用户的主页上；后面带 @7 的只给 7 号用户看
// （比如他答完了题，看到的和别人不一样），过了 until 就不算数了。没有 @ 的给大家看，过了 until 是太久没更新，画成灰的。
type AppCard struct{ ent.Schema }

func (AppCard) Fields() []ent.Field {
	return []ent.Field{
		field.Int("app_id").Immutable(),
		field.String("slot").MaxLen(40).NotEmpty().Immutable(),
		field.Int("thread_id").Optional().Nillable().Immutable(), // 放在哪个主题里
		field.Int("user_id").Optional().Nillable().Immutable(),   // 在谁的主页上；放在主题里的，是谁放进来的
		field.Int("viewer_id").Optional().Nillable().Immutable(), // 只给谁看，空的是给大家看
		field.Text("body").Default(""),                           // 空的是放进来了，应用还没给内容
		field.Bool("hidden").Default(false),                      // 主页上的：本人不想露出来
		field.Time("until").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
		field.Time("updated_at").Default(now),
	}
}

func (AppCard) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("app", App.Type).Ref("cards").Field("app_id").Unique().Required().Immutable(),
		edge.From("thread", Thread.Type).Ref("app_cards").Field("thread_id").Unique().Immutable(),
		edge.From("user", User.Type).Ref("app_cards").Field("user_id").Unique().Immutable(),
	}
}

func (AppCard) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("app_id", "slot").Unique(),
		index.Fields("thread_id"),
		index.Fields("user_id"),
		index.Fields("viewer_id", "until"),
	}
}

// AppHide 是一个用户不想看到这个应用的卡片。
type AppHide struct{ ent.Schema }

func (AppHide) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.Int("app_id").Immutable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (AppHide) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("app_hides").Field("user_id").Unique().Required().Immutable(),
		edge.From("app", App.Type).Ref("hides").Field("app_id").Unique().Required().Immutable(),
	}
}

func (AppHide) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "app_id").Unique(),
		index.Fields("app_id"),
	}
}

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// 是不是同一个人（见 forum 包 same.go）。

// Footprint 是哪天、哪个浏览器、哪个网络上登录着谁，只用来比两个号是不是一个人，留 SameKeep 那么久。
// 同一个浏览器上换了号、换了网络、换了一天才写新的一行，所以一个浏览器的几行按先后排，就是它上面登录过谁。
type Footprint struct{ ent.Schema }

func (Footprint) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		// browser 是浏览器编号的哈希，编号是随机的，只在那个浏览器的 Cookie 里。
		field.String("browser").MaxLen(32).NotEmpty().Immutable(),
		// ip 是网络地址的哈希（IPv6 只看前 64 位），密钥在 settings 里：只比一不一样，看不出是哪里。
		field.String("ip").MaxLen(32).Default("").Immutable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(), // 站点时区的哪天，2006-01-02
		field.Time("created_at").Default(now).Immutable(),
		field.Time("last_at").Default(now), // 不建索引：十分钟更新一次，建了每次都要改索引
	}
}

func (Footprint) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("footprints").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Footprint) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id"), index.Fields("browser"), index.Fields("ip"), index.Fields("day")}
}

// SamePair 是版主看过的两个号：是同一个人，或者不是（以后别再提醒）。user_a 的 ID 小。
type SamePair struct{ ent.Schema }

func (SamePair) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_a").Immutable(),
		field.Int("user_b").Immutable(),
		field.Bool("same"),
		field.Bool("shown").Default(false), // 在帖子里标出来，让大家都看得到
		field.Int("decided_by"),            // 谁定的，不建外键
		field.Time("created_at").Default(now),
	}
}

func (SamePair) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("a", User.Type).Ref("same_a").Field("user_a").Unique().Required().Immutable(),
		edge.From("b", User.Type).Ref("same_b").Field("user_b").Unique().Required().Immutable(),
	}
}

func (SamePair) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_a", "user_b").Unique(), index.Fields("user_b")}
}

// SameCheck 是一个人今天查过什么，用来限次数：同一样东西一天里再查不另外算。过两天就删。
type SameCheck struct{ ent.Schema }

func (SameCheck) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		field.String("day").MaxLen(10).NotEmpty().Immutable(),
		field.String("what").MaxLen(48).NotEmpty().Immutable(), // p:3-7 是两个人，t:15 是一个帖子
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (SameCheck) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("same_checks").Field("user_id").Unique().Required().Immutable(),
	}
}

func (SameCheck) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "day", "what").Unique(), index.Fields("day")}
}

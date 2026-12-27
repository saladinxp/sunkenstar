package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SiteNote 是站长发给大家的一条通知，出现在收到的人的铃铛里。和帖子没有关系，所以不放在 notifications 里（那里一条对着一层楼）。
// kind 是 name 的不是站长写的，是站长替人改了用户名时告诉他的那一条：title 是新名字，body 是旧名字，显示时按看的人的语言写成一句话。
// 见 forum 包 sitenotes.go。
type SiteNote struct{ ent.Schema }

func (SiteNote) Fields() []ent.Field {
	return []ent.Field{
		field.Int("actor_id").Immutable(), // 谁发的，不建外键
		field.String("kind").MaxLen(10).Default("").Immutable(),
		field.String("title").MaxLen(200).NotEmpty().Immutable(),
		field.String("body").MaxLen(1000).Default("").Immutable(),
		field.String("link").MaxLen(1000).Default("").Immutable(),
		field.String("audience").MaxLen(20).Default("").Immutable(), // 发给谁：all、vip、mods、recent、some
		field.String("names").MaxLen(4000).Default("").Immutable(),  // 指定几个人时填的名字
		// 人多时一批一批地写，upto 是写到第几个用户了，done_at 是写完的时间：中途重启了接着写。
		field.Int("upto").Default(0),
		field.Int("total").Default(0), // 发给了几个人
		field.Int("seen").Default(0),  // 看过的有几个
		field.Time("done_at").Optional().Nillable(),
		field.Time("recalled_at").Optional().Nillable(), // 收回的时间：没看的都收不到了
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (SiteNote) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("tos", SiteNoteTo.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (SiteNote) Indexes() []ent.Index {
	return []ent.Index{index.Fields("kind", "created_at")}
}

// SiteNoteTo 是一个人收到的一条站长通知。收回时没看的那些直接删掉；看过很久的定期清掉，数字留在 site_notes 上。
type SiteNoteTo struct{ ent.Schema }

func (SiteNoteTo) Fields() []ent.Field {
	return []ent.Field{
		field.Int("note_id").Immutable(),
		field.Int("user_id").Immutable(),
		field.Time("read_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (SiteNoteTo) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("note", SiteNote.Type).Ref("tos").Field("note_id").Unique().Required().Immutable(),
		edge.From("user", User.Type).Ref("site_notes").Field("user_id").Unique().Required().Immutable(),
	}
}

func (SiteNoteTo) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("note_id", "user_id").Unique(),
		index.Fields("user_id", "read_at"),
		index.Fields("created_at"), // 定期清理
	}
}

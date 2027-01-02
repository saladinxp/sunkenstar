package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PicCheck 是图片审查的一条记录：一张图对应一行，不管它用在几个帖子里。看过一次的不再花钱看，
// 版主说没问题、说要移除，所有用到它的地方一起变。规则见 forum/picreview.go。
//
// 被盖住的是哪几张图，都由这张表说了算：帖子和头像里的地址一个字也不改，放回来就是改这一行。
type PicCheck struct{ ent.Schema }

func (PicCheck) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "pic_checks"}}
}

func (PicCheck) Fields() []ent.Field {
	return []ent.Field{
		// key 认的是哪张图：论坛自己存的是文件名里的内容哈希，别的网站上的是 x 加地址的哈希。
		field.String("key").MaxLen(40).NotEmpty().Immutable(),
		// src 是图片的地址，去取图用。太长的记不下，是空的，用的时候到帖子里找。
		field.String("src").MaxLen(2048).Default(""),
		// post_id 是还没放进举报队列的那些楼层里最早的一个，没有帖子用它时是 0。不建外键。
		field.Int("post_id").Default(0),
		// avatar_of 是最近把它当头像的人，没有时是 0。不建外键。
		field.Int("avatar_of").Default(0),
		// pending 排着队；ok 没事；veiled 盖住了、等版主看；cleared 版主看过，没问题；removed 版主移除了；
		// dropped 版主删了帖子，图跟着算移除；failed 没看成；skipped 不用看了（帖子删了、放太久）。
		field.Enum("status").Values("pending", "ok", "veiled", "cleared", "removed", "dropped", "failed", "skipped").Default("pending"),
		// kind 是因为什么盖住的，sure 是把握大不大（拿不准的是 false）。
		field.Enum("kind").Values("none", "porn", "sexy", "violence").Default("none"),
		field.Bool("sure").Default(false),
		// found 是服务商说的各类把握（picscan.Verdict 的 JSON）：以后改了要查什么，用过的图照它重新判断，不用再问一次。
		field.String("found").MaxLen(200).Default(""),
		// blur 是盖住时显示的那团颜色，十几个像素的小图，写成 data: 地址。只有盖过的才有。
		field.String("blur").MaxLen(4000).Default(""),
		field.Int("width").Default(0),
		field.Int("height").Default(0),
		// told 表示用到它的楼层都放进举报队列了（该藏的也藏了）。
		field.Bool("told").Default(true),
		field.Int("tries").Default(0),
		// handled_by 是处理的版主，不建外键。
		field.Int("handled_by").Optional().Nillable(),
		field.Time("handled_at").Optional().Nillable(),
		field.Time("checked_at").Optional().Nillable(),
		// queued_at 是排进队里的时间，放太久就不看了；due_at 是最早什么时候看，没取到图的过一会儿再试。
		field.Time("queued_at").Default(now),
		field.Time("due_at").Default(now),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (PicCheck) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("key").Unique(),
		index.Fields("status", "due_at"),
		index.Fields("queued_at"),
	}
}

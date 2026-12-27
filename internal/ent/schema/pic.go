package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Pic 是楼层里能放进星图的一张图（见 forum/pics.go）。丢了会从正文里重新找出来，不记变更日志。
// 这里只记图本身的事；这层楼删没删、版块让不让谁看、作者让不让放，看的时候再查，不用跟着改。
type Pic struct{ ent.Schema }

func (Pic) Fields() []ent.Field {
	return []ent.Field{
		field.Int("post_id").Immutable(),
		field.Int("n").NonNegative().Immutable(), // 这层楼的第几张，从 0 起
		// 谁发的、在哪个主题、哪个版块：按人、按帖子、按版块看时用。移版、拆帖时跟着改；0 是老版本记的，还没补（见 FillPics）。
		field.Int("author_id").Default(0),
		field.Int("thread_id").Default(0),
		field.Int("board_id").Default(0),
		field.Int("total").Default(1), // 这层楼一共几张
		field.Text("src").Immutable(), // 正文里写的地址
		// state：0 还没做小图，1 能放，2 不能放（太小、太长、坏了、是别的网站的），3 和别处的一样，那张不在了就由它顶上。
		field.Int("state").Default(0),
		field.String("thumb").MaxLen(1024).Default(""),
		field.String("big").MaxLen(1024).Default(""), // 大一号的，放在大格子里；原图不够大时是空的
		field.String("hash").MaxLen(32).Default(""),  // 小图内容的哈希：同一张图转来转去只放一次
		field.Int("width").Default(0),
		field.Int("height").Default(0),
		field.String("tone").MaxLen(7).Default(""), // 整张图的平均颜色，图还没下载好时垫在底下
		field.Bool("moving").Default(false),        // 是动图
		field.Int("shuffle").Immutable(),           // 随机数，"随手翻"按它排
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Pic) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("post", Post.Type).Ref("pics").Field("post_id").Unique().Required().Immutable(),
	}
}

func (Pic) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("post_id", "n").Unique(),
		index.Fields("state", "post_id"),
		index.Fields("state", "shuffle"),
		index.Fields("hash"),
		index.Fields("author_id", "state", "post_id"),
		index.Fields("thread_id", "state", "post_id"),
		index.Fields("board_id", "state", "post_id"),
		index.Fields("board_id", "state", "shuffle"),
	}
}

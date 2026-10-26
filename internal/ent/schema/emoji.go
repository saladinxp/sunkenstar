package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EmojiPack 是一个表情包。表情跟着文字一样大（一段里只有表情时放大），贴纸单独显示成大图。
// 内置的表情包（builtin 不为空，比如 "star"）启动时自动写进来，名字按界面语言显示，不能删、不能往里传图，只能停用。
type EmojiPack struct{ ent.Schema }

func (EmojiPack) Fields() []ent.Field {
	return []ent.Field{
		// 名字（字节上限，业务层限制 30 个字）。内置的表情包显示语言包里的名字。
		field.String("name").MaxLen(120),
		field.Enum("kind").Values("emoji", "sticker").Default("emoji"),
		// 内置表情包的代号；自己建的为空。
		field.String("builtin").Default("").MaxLen(20),
		// 在表情面板里排第几（小的在前，一样时先建的在前）。
		field.Int("position").Default(0),
		// 停用的不出现在表情面板里，写了它的代码也不换成图片（已经发出去的帖子不变）。
		field.Bool("enabled").Default(true),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (EmojiPack) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("emojis", Emoji.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// Emoji 是表情包里的一张图。正文里写 :code: 就换成这张图；代码全站唯一，不分表情包。
// 删掉表情只删这一行，图片文件留着：已经发出去的帖子里存的是渲染好的 HTML，还指着这张图。
type Emoji struct{ ent.Schema }

func (Emoji) Fields() []ent.Field {
	return []ent.Field{
		field.Int("pack_id"),
		// 代码：字母（可以是中文）、数字、下划线，最多 24 个字，不能全是数字；英文字母存成小写。
		field.String("code").Unique().MaxLen(100).NotEmpty(),
		// 图片地址：内置的是 /static/emoji/…，传上来的是上传的地址（本地、对象存储或者图床）。
		field.String("image").MaxLen(1000).NotEmpty(),
		// 图片的宽高（像素），用来在图片加载出来以前留好位置；不知道时为 0。
		field.Int("width").Default(0).NonNegative(),
		field.Int("height").Default(0).NonNegative(),
		field.Int("position").Default(0),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Emoji) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("pack", EmojiPack.Type).Ref("emojis").Field("pack_id").Unique().Required(),
	}
}

func (Emoji) Indexes() []ent.Index {
	return []ent.Index{index.Fields("pack_id", "position")}
}

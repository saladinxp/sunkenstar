package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Upload 是一次图片上传的记录：谁传的、存在哪、帖子里用的地址。
// 图片文件本身在本地目录、对象存储或外部图床里，这里只记信息，用来限制每天上传的数量、备份时找到文件。
type Upload struct{ ent.Schema }

func (Upload) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Immutable(),
		// key 是 年/月/内容哈希.扩展名。
		field.String("key").MaxLen(64).NotEmpty().Immutable(),
		// hash 是处理后图片内容的哈希（key 里的那段）。同一张图片换个月份再传，hash 也一样。
		field.String("hash").MaxLen(32).NotEmpty().Immutable(),
		// url 是帖子里引用图片的地址：本地和对象存储是 /uploads/key，外部图床是图床给的地址。
		field.String("url").MaxLen(1024).NotEmpty().Immutable(),
		field.Int("size").NonNegative().Immutable(),
		field.Int("width").NonNegative().Immutable(),
		field.Int("height").NonNegative().Immutable(),
		// token_id 是用哪个 API 令牌传的，外接应用是负的编号（见 forum.AppToken）；网页上传的是空的。用来数它一天传了几张。
		field.Int("token_id").Optional().Nillable().Immutable(),
		// aside_at 是从什么时候起放一边等着删（没用上的图自动清，见 forum 包 picclean.go），空的是没放。图还在原来的地方，照样打得开。
		field.Time("aside_at").Optional().Nillable(),
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (Upload) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("uploads").Field("user_id").Unique().Required().Immutable(),
	}
}

func (Upload) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "created_at"),
		index.Fields("hash"),
		index.Fields("key"), // 自动清图时一张一张地数
		index.Fields("token_id", "created_at").StorageKey("upload_token").Annotations(entsql.IndexWhere("token_id IS NOT NULL")),
	}
}

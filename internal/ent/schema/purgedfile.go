package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PurgedFile 是彻底删除帖子时要一起删掉的一张图或者一个附件（见 forum/purgefiles.go）。先记在这里再去删文件：
// 对象存储一时连不上、删到一半重启了，后台接着删。
//
// 删掉以后这一行留着：别的帖子里还写着这张图的地方，靠它知道要显示"图片已删除"；搬家、放回旧的图片目录时又带回来的文件，
// 靠它再删一次。同样的图、附件又传上来时这一行就没了。
type PurgedFile struct{ ent.Schema }

func (PurgedFile) Fields() []ent.Field {
	return []ent.Field{
		field.String("hash").MaxLen(32).NotEmpty().Unique().Immutable(), // 内容的哈希，文件名里的那段
		field.Text("keys"), // 存在哪：年/月/哈希.扩展名，一行一个。同一张图换个月份再传是另一个文件
		// force 是别处用着也删（确认页上勾了的）。
		field.Bool("force").Default(false),
		// state：0 还没看别处用不用它，1 要删，2 删掉了。
		field.Int("state").Default(0),
		field.Int("tries").Default(0),
		field.Time("next_at").Default(now), // 没删掉的什么时候再试
		field.Time("created_at").Default(now).Immutable(),
	}
}

func (PurgedFile) Indexes() []ent.Index {
	return []ent.Index{index.Fields("state", "next_at")}
}

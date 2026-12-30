package schema

import (
	"regexp"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Board 是版块。
type Board struct{ ent.Schema }

func (Board) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Board) Fields() []ent.Field {
	return []ent.Field{
		field.String("slug").MaxLen(40).Match(regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)).Unique(),
		field.String("name").MaxLen(120).NotEmpty(),
		field.String("description").MaxLen(600).Default(""),
		// color 是固定色板里的名字（见 static/app.css 的 .c-*），不存任意颜色值，这样不需要内联样式。
		field.String("color").MaxLen(16).Default("ink"),
		// icon 是版块的图标，forum.BoardIcons 里的名字；空着是按地址和名字自动配（见 forum/boardicon.go）。
		field.String("icon").MaxLen(16).Default(""),
		field.Int("position").Default(0),
		// section_id 是在哪个分区，0 是没有（见 Section）。
		field.Int("section_id").Default(0),
		// anonymous 是匿名版块：在这里发的新主题是匿名主题（见 Thread 的 anonymous）。
		field.Bool("anonymous").Default(false),
		// help 是求助版：在这里发的新主题都是求助帖（见 Thread 的 help）。
		field.Bool("help").Default(false),
		// reply_to_view 是能用"回复可见"：楼主可以圈一段内容，回过帖的人才看得到（见 forum/replyonly.go）。
		field.Bool("reply_to_view").Default(false),
		// trade 是交易版块：楼主很像还有别的号、也在交易版块说过话的，帖子上面自动提醒大家（见 forum/same.go）。
		field.Bool("trade").Default(false),
		// 谁能看、谁能发主题、谁能回帖（见 forum/access.go）。版主和管理员不受限制。
		// view_access：all 所有人，members 登录的人，vip 会员（官方插件，见 forum/vip.go），guests 指定的人（见 forum/boardguests.go），staff 只有版主。
		field.Enum("view_access").Values("all", "members", "vip", "guests", "staff").Default("all"),
		// thread_access、reply_access：all 所有人，trusted 达到下面两条门槛的人，staff 只有版主。
		field.Enum("thread_access").Values("all", "trusted", "staff").Default("all"),
		field.Enum("reply_access").Values("all", "trusted", "staff").Default("all"),
		// 门槛：等级至少多少、注册满多少天，两条都要够；0 表示不看这一条。
		field.Int("min_level").Default(0).NonNegative(),
		field.Int("min_days").Default(0).NonNegative(),
		// hours 是发言时段（见 forum/hours.go）：空的跟全站一样，always 是一直能发言，别的是自己的时段（JSON）。
		field.String("hours").MaxLen(400).Default(""),
		// tags 是这个版块的标签（JSON，见 forum/boardtags.go）：发帖时选一个，列表能只看一类。从来没有过标签的是空的。
		field.String("tags").MaxLen(4000).Default(""),
		field.Int("thread_count").Default(0).NonNegative(),
	}
}

func (Board) Edges() []ent.Edge {
	return []ent.Edge{edge.To("threads", Thread.Type)}
}

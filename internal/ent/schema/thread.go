package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Thread 是主题帖。1 楼的内容存在 posts 表里，和回复一样。
type Thread struct{ ent.Schema }

func (Thread) Mixin() []ent.Mixin { return []ent.Mixin{TimeMixin{}} }

func (Thread) Fields() []ent.Field {
	return []ent.Field{
		field.String("title").MaxLen(480).NotEmpty(), // 字节上限；业务层限制 120 个字符
		field.Int("board_id"),
		field.Int("author_id"),
		field.Int("reply_count").Default(0).NonNegative(),
		field.Int("reaction_count").Default(0).NonNegative(),
		// 被收藏了多少次（bookmarks 表里这个主题的行数），帖子页的收藏按钮和"沉星"打分用。
		field.Int("bookmark_count").Default(0).NonNegative(),
		field.Float("hot_score").Default(0),
		field.Bool("pinned").Default(false),
		field.Bool("locked").Default(false),
		// 慢速模式（见 forum/slowmode.go）：每个人隔几分钟才能再回一条，0 是没开；过了 slow_until 就算关了，空的是一直开着。
		field.Int("slow").Default(0).NonNegative(),
		field.Time("slow_until").Optional().Nillable(),
		// 定时锁定：到了 turn_at，开着的锁上，锁着的解开，都清空。turn_by 是谁定的。
		field.Time("turn_at").Optional().Nillable(),
		field.Int("turn_by").Optional().Nillable(),
		// 精华：版主加精的时间和是谁加的。featured_at 不为空就是精华帖，取消精华时两个都清空。
		// 版块页和首页的"精华"标签按 featured_at 从新到旧排。
		field.Time("featured_at").Optional().Nillable(),
		field.Int("featured_by").Optional().Nillable(),
		// 列表按它排：最后一次有人发言，或者楼主拿道具把它顶上去的时间（见 forum/props.go），哪个晚算哪个。
		field.Time("last_post_at").Default(now),
		field.Int("last_poster_id").Optional().Nillable(),
		// 楼主拿星砂换的两样道具。bumped_at 是上次顶上去的时间，bump_points 是那一下给的热度，跟着时间往下掉。
		// replied_at 只在顶过以后还没人发言时有：真正最后一次发言的时间，页面上写的是它。
		field.Time("bumped_at").Optional().Nillable(),
		field.Float("bump_points").Default(0),
		field.Time("replied_at").Optional().Nillable(),
		// 标题的颜色（forum.Tints 里的第几种，0 是没有）和亮到什么时候，过了就当没有。
		field.Int("tint").Default(0).NonNegative(),
		field.Time("tint_until").Optional().Nillable(),
		// 1 楼里第一个变成播放器的视频（规范化以后的地址），有它就是视频帖；发帖、改 1 楼时更新。
		field.String("video_url").Default("").MaxLen(2048),
		// 视频封面：服务器从视频网站抓来、存在上传目录（或对象存储、图床）里的两张图，
		// video_cover 是帖子页大播放器用的大图，video_thumb 是列表用的小图；video_duration 是时长（秒），0 表示不知道。
		field.String("video_cover").Default("").MaxLen(1024),
		field.String("video_thumb").Default("").MaxLen(1024),
		field.Int("video_duration").Default(0).NonNegative(),
		// 抓封面时顺便拿到的视频标题和上传的人（UP 主、频道），帖子页大播放器下面的信息栏用。拿不到时为空。
		field.String("video_title").Default("").MaxLen(600),
		field.String("video_author").Default("").MaxLen(200),
		// video_cover_for 是上面的封面按哪个视频地址处理过（抓到了，或者确定拿不到）。
		// 和 video_url 不一样时说明还没抓，启动时和每小时会补抓；换了视频时封面跟着清空。
		field.String("video_cover_for").Default("").MaxLen(2048),
		// 1 楼的图片（剧透和回复可见里的不算），纳米风格的列表用。image_url 是要拿来做缩略图的那张：
		// 论坛自己存的第一张，没有就是第一张 https 的外链；image_thumb 是缩好的小图，没有时是空的；image_count 是一共几张。
		field.String("image_url").Default("").MaxLen(2048),
		field.String("image_thumb").Default("").MaxLen(2048),
		field.Int("image_count").Default(0).NonNegative(),
		// 后台还要做什么（见 forum/images.go）：0 做完了，1 要做缩略图，2 还没看过 1 楼有没有视频和图片。
		// 默认是 2：升级以前的帖子、从别的论坛搬来的，后台会一批批补上。
		field.Int("image_todo").Default(2),
		// 有没有投票（polls 表里有这个主题的一行）。列表里标"投票"用，不用再查一次投票表。
		field.Bool("is_poll").Default(false),
		// 有没有竞猜（wagers 表里有这个主题的一行），列表里标"竞猜"用。
		field.Bool("is_wager").Default(false),
		// 求助帖（见 forum/help.go）：0 不是求助帖，1 等着解决，2 解决了，3 没有采纳就结束了。
		// 用数字，下面索引的条件在两种数据库里写法才一样：文字的条件 PostgreSQL 会改写成带类型的，
		// 迁移时每次启动都当成改过了，删掉重建。
		field.Int("help").Default(0),
		// 悬赏多少星砂。等着解决时是从楼主那里扣下、托管在这里的；解决了时是发给答的人的数，退回给楼主了就是 0。
		// 到了 bounty_until 还没采纳，每小时的后台任务退给楼主。
		field.Int("bounty").Default(0).NonNegative(),
		field.Time("bounty_until").Optional().Nillable(),
		// 采纳的是哪层楼。不建外键：楼层只做软删除。
		field.Int("answer_id").Optional().Nillable(),
		// 谁采纳、结束的（不是楼主就是版主），什么时候。
		field.Int("help_by").Optional().Nillable(),
		field.Time("help_at").Optional().Nillable(),
		// 标签（见 forum/boardtags.go）：版块自己那组标签里的编号，0 是没有。
		field.Int("tag").Default(0).NonNegative(),
		// 从首页"今日话题"发的帖：哪一天（站点时区，2006-01-02）的哪个话题。不是话题帖时都是空的。
		// anonymous 是匿名主题：在匿名版块发的帖子，主题里所有楼层和楼中楼都用代号显示（见 AnonAlias）。
		// 发帖时定下来，以后改版块设置、移动主题都不变，免得已经匿名发的东西露出名字。
		field.Bool("anonymous").Default(false).Immutable(),
		// anon_seq 是匿名主题里最后分出去的代号编号，新来一个人就原子地加一（楼主是 0）。
		field.Int("anon_seq").Default(0).NonNegative(),
		field.String("topic_day").Default("").MaxLen(10),
		field.String("topic").Default("").MaxLen(240), // 字节上限；业务层限制 60 个字
		// 删除主题也是软删除：列表里不再出现，版主和管理员还能看到、能恢复。
		field.Time("deleted_at").Optional().Nillable(),
		field.Int("deleted_by").Optional().Nillable(),
		// 拆出来又放回去了，或者 v0.9.4 并到别的主题去了（见 forum/moveposts.go）：原来的 1 楼现在的楼层 ID 没变，按它找到现在在哪。
		// 这样的主题算删掉的，不能恢复，打开它的地址会转过去。
		field.Int("moved_to").Optional().Nillable(),
	}
}

func (Thread) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("board", Board.Type).Ref("threads").Field("board_id").Unique().Required(),
		edge.From("author", User.Type).Ref("threads").Field("author_id").Unique().Required(),
		edge.From("last_poster", User.Type).Ref("last_posted_threads").Field("last_poster_id").Unique(),
		edge.To("posts", Post.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("poll", Poll.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("wager", Wager.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("draws", Draw.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("bookmarks", Bookmark.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("salvages", Salvage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("anon_aliases", AnonAlias.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("watches", ThreadWatch.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("held_posts", HeldPost.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("reads", ThreadRead.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("view", ThreadView.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Thread) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("board_id", "last_post_at"),
		index.Fields("hot_score"),
		index.Fields("last_post_at"),
		index.Fields("created_at"),
		index.Fields("author_id"),
		index.Fields("topic_day"),
		index.Fields("board_id", "featured_at"),
		index.Fields("featured_at"),
		// 首页的三种排序：置顶的在前，再按热度、最后回复、发帖时间。
		// 顺着索引倒着读一页就够，不用把所有主题排一遍。
		index.Fields("pinned", "hot_score", "id"),
		index.Fields("pinned", "last_post_at", "id"),
		index.Fields("pinned", "created_at", "id"),
		// 版块页的三种排序。没有的话 SQLite 会把整个版块取出来再排：17 万个主题的版块，一页要 0.8 秒。
		// 只收没删的：带着"没删"这个条件，两种数据库都会顺着它读。
		index.Fields("board_id", "pinned", "hot_score", "id").StorageKey("thread_board_hot").Annotations(entsql.IndexWhere("deleted_at IS NULL")),
		index.Fields("board_id", "pinned", "last_post_at", "id").StorageKey("thread_board_active").Annotations(entsql.IndexWhere("deleted_at IS NULL")),
		index.Fields("board_id", "pinned", "created_at", "id").StorageKey("thread_board_new").Annotations(entsql.IndexWhere("deleted_at IS NULL")),
		// "待解决"：只收还没解决的求助帖，别的主题不占地方，回帖时也不用跟着改。第二个给单个版块用，
		// 带上删除时间，数据库才会挑它：不带的话 SQLite 会去用别的按版块的索引，把整个版块翻一遍。
		index.Fields("last_post_at", "id").StorageKey("thread_help_open").Annotations(entsql.IndexWhere("help = 1")),
		index.Fields("board_id", "deleted_at", "last_post_at", "id").StorageKey("thread_help_board").Annotations(entsql.IndexWhere("help = 1")),
		// "已解决"也一样，按解决的时间：回帖不会改它。
		index.Fields("help_at", "id").StorageKey("thread_solved").Annotations(entsql.IndexWhere("help = 2")),
		index.Fields("board_id", "deleted_at", "help_at", "id").StorageKey("thread_solved_board").Annotations(entsql.IndexWhere("help = 2")),
		// 定了时间要锁上、解开的，每分钟看一眼，一般是空的。
		index.Fields("turn_at", "id").StorageKey("thread_turn_at").Annotations(entsql.IndexWhere("turn_at IS NOT NULL")),
		// 后台要补缩略图的，一般是空的。
		index.Fields("image_todo", "id").StorageKey("thread_image_todo").Annotations(entsql.IndexWhere("image_todo > 0")),
		// 版块页只看一个标签时的三种排序。只收有标签的主题，不用标签的站不占地方。
		index.Fields("board_id", "tag", "deleted_at", "pinned", "hot_score", "id").StorageKey("thread_tag_hot").Annotations(entsql.IndexWhere("tag > 0")),
		index.Fields("board_id", "tag", "deleted_at", "pinned", "last_post_at", "id").StorageKey("thread_tag_active").Annotations(entsql.IndexWhere("tag > 0")),
		index.Fields("board_id", "tag", "deleted_at", "pinned", "created_at", "id").StorageKey("thread_tag_new").Annotations(entsql.IndexWhere("tag > 0")),
	}
}

package views

import (
	"context"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// TopData 是排行榜页。
type TopData struct {
	R    *forum.Rankings
	Sunk []forum.Salvaged // 往日沉星：最近几天捞起来的帖子（不含今天）
}

// TodayData 是首页第一页顶上的"今日看点"：今天的话题、最近 24 小时的最佳楼层和今日沉星，
// 至少有一样（都没有时 ListData.Today 为 nil）。
type TodayData struct {
	Topic    forum.Topic
	HasTopic bool
	Threads  []*ent.Thread // 今天最新的几个话题帖（带作者）
	Count    int           // 今天一共几个话题帖
	Best     *forum.BestPost
	Sunk     *forum.Salvaged // 今日沉星，今天没有够格的帖子时为 nil
}

// whale 说今日看点里有没有能画鲸鱼的卡（潮汐风格）：今日沉星，或者只有一张卡。都没有时首页在两张卡下面另外放一条横幅。
func (d *TodayData) whale() bool {
	return d != nil && (d.Sunk != nil || d.HasTopic != (d.Best != nil))
}

// TopicsForm 是后台"每日话题"区块：文本框里的内容（一行一个），已经保存了几个，今天轮到哪个。
type TopicsForm struct {
	Text     string
	Count    int
	Own      bool // 是后台写的，不是自带的
	Today    forum.Topic
	HasToday bool
	Errors   map[string]string
}

// bestTitle 是最佳楼层那张卡的标题：最近 24 小时里没有、往前找的，不能还叫"今日"。
func bestTitle(days int) string {
	if days > 1 {
		return "today.best_recent"
	}
	return "today.best"
}

// bestMore 是那张卡右上角的"排行榜"：去看得到它的那个时间段。
func bestMore(days int) templ.SafeURL {
	if days > 1 { // "本周"从周一算起，前几天的不一定在里面，本月的多半在
		return templ.SafeURL(topURL(forum.PeriodMonth))
	}
	return templ.SafeURL(topURL(forum.PeriodDay))
}

// topURL 是排行榜某个时间段的地址，本周是默认的，不带参数。
func topURL(p forum.Period) string {
	if p == forum.PeriodWeek {
		return "/top"
	}
	return "/top?period=" + string(p)
}

// topicNewURL 是"聊两句"：去发帖页，标题填好今天的话题。
func topicNewURL(day string) string { return "/new?topic=" + url.QueryEscape(day) }

// monthDay 是"12月14日" / "Dec 14"。
func monthDay(ctx context.Context, t time.Time) string {
	if isEN(ctx) {
		return t.Format("Jan 2")
	}
	return t.Format("1月2日")
}

// topicDay 是话题那天的"12月20日" / "Dec 20"。
func topicDay(ctx context.Context, day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return monthDay(ctx, t)
}

// sinceText 是排行榜从什么时候开始算。
func sinceText(ctx context.Context, r *forum.Rankings) string {
	switch r.Period {
	case forum.PeriodDay:
		return i18n.T(ctx, "top.since_day")
	case forum.PeriodMonth:
		return i18n.T(ctx, "top.since_month", monthDay(ctx, r.Since))
	}
	return i18n.T(ctx, "top.since_week", monthDay(ctx, r.Since))
}

// inTitle 把标题里的书名号换成单的：外面要再套一层书名号，"《《沉星》重制版》"看着像写错了。
var inTitle = strings.NewReplacer("《", "〈", "》", "〉")

// bestFloor 是最佳楼层的出处："《标题》 3 楼"。
func bestFloor(ctx context.Context, b forum.BestPost) string {
	title := b.Post.Edges.Thread.Title
	if !isEN(ctx) { // 英文界面外面不套
		title = inTitle.Replace(title)
	}
	return i18n.T(ctx, "top.best_at", title, b.Post.Floor)
}

// rankClass 是名次的类：前三名显眼一点。
func rankClass(i int) string {
	switch i {
	case 0:
		return "rk-n rk-1"
	case 1:
		return "rk-n rk-2"
	case 2:
		return "rk-n rk-3"
	}
	return "rk-n"
}

// topicCountText 是今日话题下面的一行："已有 3 个帖子" / 还没人发时的邀请。
func topicCountText(ctx context.Context, d *TodayData) string {
	if d.Count == 0 {
		return i18n.T(ctx, "topic.none_yet")
	}
	return i18n.T(ctx, "topic.count", d.Count)
}

// newThreadNoTopic 是发帖页上"不算话题帖"：回到普通的发帖页，选好的版块带着。
func newThreadNoTopic(d NewThreadData) string {
	for _, b := range d.Boards {
		if b.ID == d.BoardID {
			return "/new?board=" + url.QueryEscape(b.Slug)
		}
	}
	return "/new"
}

// bestExcerpt 是最佳楼层的摘要：渲染以后的纯文字（不带 Markdown 记号），跳过引用别人的部分和视频（不然正文中间
// 冒出一个"bilibili.com"，那是播放器上写的网站名），最多 140 个字。
// 整层只有引用或图片时退回到个人主页回复列表的摘要（图片显示成标记）。
func bestExcerpt(ctx context.Context, p *ent.Post) string {
	s := forum.PlainText(dropVideos(dropQuotes(p.BodyHTML)))
	if s == "" {
		return replyExcerpt(ctx, p)
	}
	if utf8.RuneCountInString(s) <= 140 {
		return s
	}
	return string([]rune(s)[:140]) + "…"
}

// dropVideos 去掉 HTML 里的视频播放器。
func dropVideos(h string) string {
	for {
		next := markdown.StripFirstVideo(h)
		if next == h {
			return h
		}
		h = next
	}
}

// dropQuotes 去掉 HTML 里的引用块（可能套着好几层）。
func dropQuotes(h string) string {
	const open, end = "<blockquote", "</blockquote>"
	var b strings.Builder
	depth := 0
	for {
		o, c := strings.Index(h, open), strings.Index(h, end)
		if depth == 0 {
			if o < 0 {
				b.WriteString(h)
				return b.String()
			}
			b.WriteString(h[:o])
			h, depth = h[o+len(open):], 1
			continue
		}
		switch {
		case c < 0:
			return b.String()
		case o >= 0 && o < c:
			h, depth = h[o+len(open):], depth+1
		default:
			h, depth = h[c+len(end):], depth-1
		}
	}
}

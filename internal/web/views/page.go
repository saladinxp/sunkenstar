// Package views 是页面模板（templ）。*.templ 是源文件，*_templ.go 由 templ generate 生成。
package views

import (
	"context"
	"fmt"
	"hash/fnv"
	"html"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/update"
	"sunkenstar/internal/video"
)

// AssetURL 返回静态资源带版本号的地址，由 web 包在启动时设置。
var AssetURL = func(name string) string { return "/static/" + name }

// htmxConfig 关掉 htmx 自己注入的样式和 eval，配合严格的 CSP。
const htmxConfig = `{"includeIndicatorStyles":false,"allowEval":false,"allowScriptTags":false}`

// Page 是每个页面都需要的公共数据。
type Page struct {
	Title    string
	SiteName string
	SiteDesc string
	Path     string // 当前请求的路径和查询串，用于登录后跳回、切换语言后跳回
	Version  string
	User     *ent.User
	Skin     string       // 风格，见 theme.Skins；用着风格包时是它基于的那一种
	Pack     *theme.Pack  // 用着的风格包，没有时为 nil
	Packs    []theme.Pack // 装上的全部风格包，外观菜单里列出来
	Theme    string       // 配色，见 theme.Names
	Mode     string       // auto、light、dark
	Sky      bool         // 这一页是星图：黑夜的底是夜空，白天的底是纸
	Density  string       // 列表密度：comfortable、compact，见 theme.Densities

	UpdateReady bool   // 有新版本（只对管理员为 true，导航栏上显示一个小点）
	Moving      string // 同步转移："frozen" 正在切换、"moved" 已经搬走（都只读），页头下面显示一条提示

	Ban         *forum.Restriction // 当前用户被禁言时不为空：页头下面显示一条提示
	IPRead      bool               // 当前用户的 IP 被限制成只能看：页头下面显示一条提示
	Unverified  bool               // 当前用户还没验证邮箱：页头下面显示一条提示，不能发帖
	OpenReports int                // 待处理的举报（按楼层算），只对版主和管理员有值
	HeldOpen    int                // 管得了的待审核帖子，只对版主和管理员有值
	HeldPending int                // 当前用户自己还在等审核的帖子
	HeldUnseen  int                // 当前用户被驳回了、还没看过的帖子：页头下面提醒一下
	HiddenNew   int                // 当前用户刚被 AI 先藏起来、他还不知道的帖子：也在页头下面提醒
	Unread      int                // 当前用户的未读通知数
	DMUnread    int                // 当前用户有几个未读的私信对话
	UploadMax   int64              // 能上传图片时是单张图片的大小上限（字节），不能上传（没登录、上传关闭）时是 0
	FileMax     int64              // 能传附件时是一个附件的大小上限（字节），不能传时是 0
	CanCheckin  bool               // 当前用户今天还没签到：页头显示签到按钮
	LiveThread  int                // 帖子页的主题 ID：订阅这个主题的新回复
	LiveOff     bool               // 站长关掉了实时推送
	LiveMe      string             // 看的人在这个主题里的推送记号（认出自己发的回帖），见 web 包的 liveAuthor

	// 站长在后台配的门面（见 web 包 look.go）。
	Look      forum.Look
	ColorCSS  string          // 自选颜色的样式地址，没选过是空的
	StyleCSS  string          // 自定义样式的地址，没写过是空的
	IconURL   string          // 没传网站图标时，跟着站点配色的站标的地址；安装向导里是空的，用 favicon.svg
	TouchIcon string          // 苹果的"添加到主屏幕"用的图标，没传网站图标时才有
	NoStyle   bool            // 这一页不加载自定义样式：在后台改它的那一页，写坏了也改得回来
	Links     forum.SiteLinks // 导航、页脚加的链接，备案号，友情链接
	Notice    *forum.Notice   // 现在要显示的公告
	Closed    bool            // 正在关站维护（只对管理员为 true，别人进不来）
	Points    forum.Points    // 经验和星砂给多少
	Pics      bool            // 星图开着：发帖时能选不放
	PicsNav   bool            // 图够多了，放"看图"的入口
	Shop      bool            // 星砂商城开着，放它的入口
	Topup     bool            // 星砂能买：钱包里能充值，竞猜停用
	VIP       bool            // 会员插件开着，放它的入口

	Bare bool // 安装向导：页头只有站标，没有导航和外观菜单

	Base string // 装在子路径下时的前缀（比如 /forum），写在 <html data-base> 里给 app.js 拼地址；页面里的地址由 web 包统一加前缀

	Community *forum.Stats // 登录、注册、找回密码页左边的社区数字（一分钟缓存），别的页面是 nil

	RegisterClosed bool // 本站关闭了注册（只对没登录的人有值）：藏起所有"注册"入口

	// 这一页的表单要过人机验证时（见 captchaBox）：
	Captcha    string // Turnstile 的 site key，页面最后加载 Cloudflare 的脚本；不用 Turnstile 时为空
	CaptchaImg string // 图形验证码的令牌。两个都有时先放 Turnstile，加载不出来再换成图

	// 给搜索引擎和分享用的（见 seo.go），页面上看不见。
	Origin    string     // 站点对外的地址（结尾没有 /），拼绝对地址用
	Canonical string     // 这一页的规范地址（站内路径和查询串），空表示不写
	Desc      string     // 这一页的描述，空时用站点介绍
	Feeds     []FeedLink // 这一页能订阅的 Atom，第一个放在页脚
	Share     Share      // 分享卡片的配图和类型
	NoIndex   bool       // 不让搜索引擎收录（删掉的主题只有版主看得到）
}

// density 是 <html> 上的列表密度，没设置时是舒适。
func (p Page) density() string {
	if p.Density == "" {
		return "comfortable"
	}
	return p.Density
}

// bodyAttrs 是 <body> 上给 app.js 用的属性：data-live 是实时推送的地址（帖子页订阅这个主题，
// 登录了还订阅自己的通知；游客在别的页面上不连），data-me 是看的人在这个主题里的推送记号（自己发的回帖不提示）。
func (p Page) bodyAttrs() templ.Attributes {
	a := templ.Attributes{}
	if p.Bare {
		return a
	}
	switch {
	case p.LiveOff:
	case p.LiveThread > 0:
		a["data-live"] = "/live?t=" + strconv.Itoa(p.LiveThread)
	case p.User != nil:
		a["data-live"] = "/live"
	}
	if p.LiveMe != "" {
		a["data-me"] = p.LiveMe
	}
	if p.User != nil {
		// 草稿按登录的人分开存（app.js），退出登录时清掉这个人的。
		a["data-uid"] = strconv.Itoa(p.User.ID)
	}
	return a
}

// Stage 是品牌的"苏醒阶段"，跟着版本走：星星先沉在海平线下（蛰伏），慢慢浮出透光（微光），
// 1.0 之后完全升起（闪耀）。站标和页脚都会跟着变。
type Stage string

const (
	StageDormant Stage = "dormant" // dev 和 0.0.x
	StageGlimmer Stage = "glimmer" // 0.1 – 0.x
	StageAwake   Stage = "awake"   // 1.0 及以后
)

// StageOf 根据版本号判断阶段。
func StageOf(version string) Stage {
	v := strings.TrimPrefix(version, "v")
	switch {
	case v == "" || v == "dev" || strings.HasPrefix(v, "0.0."):
		return StageDormant
	case strings.HasPrefix(v, "0."):
		return StageGlimmer
	}
	return StageAwake
}

func (p Page) stage() Stage { return StageOf(p.Version) }

func (p Page) IsAdmin() bool { return p.User != nil && p.User.Role == user.RoleAdmin }

// IsMod 表示版主（全站的或者哪个版块的，不是管理员）。
func (p Page) IsMod() bool {
	return p.User != nil && p.User.Role != user.RoleAdmin && forum.IsModerator(p.User)
}

// CanMod 表示版主（包括版块版主）或管理员：导航栏上显示"版务"入口。
func (p Page) CanMod() bool { return forum.IsModerator(p.User) }

// SiteMod 表示全站版主或管理员：版务页里还有处罚名单和管理日志。
func (p Page) SiteMod() bool { return forum.CanModerate(p.User) }

// canPost 表示导航栏上显示"发新帖"：登录了、没被禁言，邮箱也验证过了（或者不用验证）。
func (p Page) canPost() bool { return p.User != nil && p.Ban == nil && !p.Unverified }

// verifyBar 表示页头下面显示"请验证邮箱"：验证邮箱的几个页面自己会说，不用再提示。
func (p Page) verifyBar() bool { return p.Unverified && !strings.HasPrefix(p.Path, "/verify") }

func (p Page) desc(ctx context.Context) string {
	if p.SiteDesc != "" {
		return p.SiteDesc
	}
	return i18n.T(ctx, "site.desc")
}

func pageTitle(p Page) string {
	t := p.SiteName
	if p.Title != "" {
		t = p.Title + " · " + p.SiteName
	}
	if n := p.Unread + p.DMUnread; n > 0 {
		// 有未读通知、私信时标题前面带上数字，切到别的标签页也看得到。
		t = "(" + countText(n) + ") " + t
	}
	return t
}

// ListData 是首页和版块页的主题列表。
type ListData struct {
	Board    *ent.Board  // 首页为 nil
	Locked   bool        // 会员版块给不是会员的人看：只有标题，点进去才拦
	Mods     []*ent.User // 版块页：这个版块的版块版主
	Boards   []*ent.Board
	Sections []*ent.Section // 版块用到的分区
	Threads  []*ent.Thread
	Tags     forum.BoardTags // 版块页：这个版块的标签
	Tag      int             // 只看哪个标签，0 是全部
	Sort     forum.Sort
	Page     int
	HasMore  bool
	Stats    *forum.Stats  // 社区数字（一分钟缓存）
	Hero     bool          // 首页第一页，显示欢迎区
	Art      forum.HeroArt // 首屏插画，Image 为空时用默认的图案

	Hot     []*ent.Thread      // 潮汐风格侧栏的本周热议（一分钟缓存），别的风格是空
	Checkin forum.CheckinState // 潮汐风格侧栏签到卡用的签到情况，没登录时是零值

	Today *TodayData // "今日看点"（一分钟缓存），没有话题也没有最佳楼层时为 nil。首页第一页放在顶上，别的页只在三栏时放在右边

	Apps []*AppCard // 外接应用的卡片，只有首页第一页有，最多两张

	LoggedIn bool // 登录了：排序多一个"关注"
	HelpTab  bool // 这里有求助帖，或者是求助版：排序多一个"求助"

	Denied *forum.BoardDenied // 版块页：看的人为什么不能在这个版块发主题，能发时为 nil
}

// tri 是窗口够宽时排不排三栏：右边那栏是今日看点，没有可放的就照窄一点时的样子排，不空着一栏。
// 潮汐的右栏还有签到、社区概况和本周热议，一直有东西。
func (d ListData) tri(skin string) bool { return d.Today != nil || len(d.Apps) > 0 || skin == "tide" }

// sorts 是列表上的排序标签：有求助帖的地方多一个"求助"，登录了多一个"关注"。
func (d ListData) sorts() []forum.Sort { return forum.SortsFor(d.LoggedIn, d.HelpTab) }

// tab 是现在在哪个标签页："已解决"算在"求助"里（见 helpSwitch）。
func (d ListData) tab() forum.Sort {
	if d.Sort == forum.SortSolved {
		return forum.SortHelp
	}
	return d.Sort
}

// emptyText 是列表空着时的话："关注"空着时告诉人怎么关注，"精华"空着时说是版主加的。
func (d ListData) emptyText(ctx context.Context) string {
	switch d.Sort {
	case forum.SortFollow:
		return i18n.T(ctx, "follow.feed_empty")
	case forum.SortFeatured:
		return i18n.T(ctx, "featured.empty")
	case forum.SortHelp:
		return i18n.T(ctx, "help.empty")
	case forum.SortSolved:
		return i18n.T(ctx, "help.empty_solved")
	}
	if d.Tag != 0 {
		return i18n.T(ctx, "tag.empty")
	}
	return i18n.T(ctx, "thread.empty")
}

// bare 说列表空着是真的没有东西（全站、这个版块、我的关注），不是筛出来没有。
func (d ListData) bare() bool {
	switch d.Sort {
	case forum.SortFeatured, forum.SortHelp, forum.SortSolved:
		return false
	}
	return d.Tag == 0 && d.Page <= 1
}

// CheckinNote 是侧栏签到卡上刚签完到的提示：Done 表示刚签到成功，ErrKey 不为空时是没签上的原因。
type CheckinNote struct {
	Done   bool
	Result forum.CheckinResult
	ErrKey string
}

// headed 说这一页上有没有看得见的大标题（h1）：版块页是版块的名字，首页第一页是欢迎区里的站名。
// 都没有的（首页第二页起；潮汐风格的首页画了鲸鱼卡片时）另外放一个只给读屏软件和搜索引擎看的。
func (d ListData) headed(skin string) bool {
	if d.Board != nil {
		return true
	}
	if skin == "tide" {
		return d.Hero && !d.Today.whale()
	}
	return d.Hero && d.Stats != nil
}

// heroClass 是缪斯首屏的类：底色跟着白天黑夜时加上 tone-auto，有插画时加上布局和焦点。
func (d ListData) heroClass(base string) string {
	if d.Art.Follow {
		base += " tone-auto"
	}
	if !d.Art.On() {
		return base
	}
	return base + " has-art art-" + d.Art.Layout + " focus-" + d.Art.Focus
}

func (d ListData) base() string {
	if d.Board != nil {
		return boardURL(d.Board.Slug)
	}
	return "/"
}

// ThreadData 是帖子页。
type ThreadData struct {
	Thread      *ent.Thread
	Posts       []*ent.Post
	Reactions   map[int][]forum.ReactionCount
	Page        int
	Pages       int
	ReplyBody   string
	ReplyError  string
	ReplySolve  bool // 回帖出错重新显示时，"同时标为已解决"是勾着的
	ReplyNoPics bool // 同上，"不放进星图"
	Viewer      Viewer
	Boards      []*ent.Board         // 版主移动主题时选版块用，其他人为空
	Sections    []*ent.Section       // 上面这些版块用到的分区
	People      int                  // 发过言的人数（楼主也算）
	ReplyTo     *ent.Post            // 回复框正在回复的楼层（没开 JS 时点"回复""引用"，或者回帖出错重新显示时）
	Comments    map[int]CommentBlock // 楼层 ID → 楼中楼
	OPFloors    []int                // 楼主发过言的楼层，只有潮汐风格查（侧栏的楼层深度尺用）
	Poll        *forum.PollView      // 投票帖的投票，显示在 1 楼正文下面
	Wager       *forum.WagerView     // 竞猜帖的竞猜，也在 1 楼正文下面
	Revote      bool                 // 没开 JS 时点了"改投"（?revote=1），投票卡显示成表单
	App         *AppCard             // 楼主放进来的外接应用卡片，跟在 1 楼后面
	Draws       []*ent.Draw          // 抽过的楼（第一页才查），显示在 1 楼正文下面
	SunkDay     string               // 最近一次被"今日沉星"捞起来是哪天，没捞过为空
	OP          *ent.Post            // 1 楼（没删时），给搜索引擎的结构化数据用；第一页以外也查
	Held        []HeldView           // 看的人自己在这个主题里等审核、被驳回的回帖（最后一页才查）
	Only        *OnlyView            // 只看某人；看全部时为 nil
	ReadAt      int                  // 看的人上次读到了第几层，没打开过、没登录时是 0（见 reads.go）
	More        []*ent.Thread        // 底下"接着看"推荐的帖子（最后一页才挑）
	Props       PropsData            // 楼主自己能用的道具，别人的是空的

	CanShill bool              // 能查有没有托
	Shills   *forum.ShillCheck // 查出来的，没查时为 nil
	ShillErr string            // 没查成的文案键
}

// OnlyView 是帖子页"只看某人"（?by=楼层号，1 是楼主）：Posts、Page、Pages 都只算他写的楼层。
type OnlyView struct {
	By      int       // 他写过的一层楼，也就是地址里的 ?by=
	User    *ent.User // 这个人
	Total   int       // 他一共写了几层
	Deleted bool      // 删掉的楼层也列出来（看的人是版主）
	Live    string    // 他在这个主题里的推送记号：别人的新回复不提示
}

// threadByURL 是只看写第 by 层楼的人的第 page 页。
func threadByURL(id, by, page int) string {
	u := fmt.Sprintf("/t/%d?by=%d", id, by)
	if page > 1 {
		u += "&page=" + strconv.Itoa(page)
	}
	return u
}

// pageURL 是正在看的这个主题的第 page 页，只看某人时还是只看他。
func (d ThreadData) pageURL(page int) string {
	if d.Only != nil {
		return threadByURL(d.Thread.ID, d.Only.By, page)
	}
	return threadPageURL(d.Thread.ID, page)
}

// onlyOP 表示正在只看楼主。
func (d ThreadData) onlyOP() bool { return d.Only != nil && d.Only.User.ID == d.Thread.AuthorID }

// onlyTitle 是回复区的标题："楼主的发言""匿名海獭的发言"。
func (d ThreadData) onlyTitle(ctx context.Context) string {
	if d.onlyOP() {
		return i18n.T(ctx, "only.op_title")
	}
	return i18n.T(ctx, "only.title", who(ctx, d.Thread, d.Only.User).Name)
}

// replyPage 是回复框里记的"正在看第几页"：回帖落在这一页时就地追加，否则跳过去。
// 只看某人时是 0，发完总是跳到完整的帖子里。
func (d ThreadData) replyPage() int {
	if d.Only != nil {
		return 0
	}
	return d.Page
}

// SearchData 是搜索页。
type SearchData struct {
	Query     string
	Terms     []string // 拆出来的关键词，用来高亮
	BoardID   int
	TitleOnly bool
	When      forum.SearchSpan // 时间范围，空的是不限
	Tag       forum.BoardTag   // 只搜 BoardID 那个版块里这个标签的，ID 是 0 时不限
	Author    string           // 填的作者
	Who       *ent.User        // 填的是谁，没有这个人时是 nil
	Page      int
	Results   []*ent.Post // 楼层，带着主题、版块和作者
	HasMore   bool

	Users      bool        // 在找人，不是找帖子
	People     []*ent.User // 找到的人；找帖子时是上面顺带列的几个名字对得上的
	MorePeople bool        // 找帖子时：名字对得上的不止这几个

	Boards   []*ent.Board
	Sections []*ent.Section // 版块用到的分区
	Err      string
}

// searchURL 是搜索结果第 page 页的地址，带着同样的条件。
func searchURL(d SearchData, page int) string {
	v := url.Values{"q": {d.Query}}
	if d.Users {
		v.Set("type", "user")
		if page > 1 {
			v.Set("page", strconv.Itoa(page))
		}
		return "/search?" + v.Encode()
	}
	if d.BoardID > 0 {
		v.Set("board", strconv.Itoa(d.BoardID))
	}
	if d.Tag.ID > 0 {
		v.Set("tag", forum.TagValue(d.BoardID, d.Tag.ID))
	}
	if d.Author != "" {
		v.Set("author", d.Author)
	}
	if d.TitleOnly {
		v.Set("in", "title")
	}
	if d.When != "" {
		v.Set("when", string(d.When))
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	return "/search?" + v.Encode()
}

// searchTab 是搜索页上"帖子"、"用户"两个标签的地址，带着现在的搜索词。
func searchTab(d SearchData, users bool) string {
	d.Users = users
	if d.Query == "" {
		if users {
			return "/search?type=user"
		}
		return "/search"
	}
	return searchURL(d, 1)
}

// searchAnyTime 是去掉时间范围再搜一次的地址，别的条件不变。
func searchAnyTime(d SearchData) string {
	d.When = ""
	return searchURL(d, 1)
}

// searchGroup 是搜索结果里的一个帖子和它在这一页命中的楼层。
type searchGroup struct {
	Thread *ent.Thread
	Hits   []*ent.Post
}

// searchShown 是每个帖子直接显示几层命中，其余的收起来。
const searchShown = 3

func (g searchGroup) shown() []*ent.Post { return g.Hits[:min(len(g.Hits), searchShown)] }
func (g searchGroup) rest() []*ent.Post  { return g.Hits[min(len(g.Hits), searchShown):] }

// searchGroups 把一页结果按帖子归在一起：帖子按第一次出现的顺序排，楼层保持原来的顺序。
func searchGroups(rs []*ent.Post) []searchGroup {
	var gs []searchGroup
	at := map[int]int{}
	for _, r := range rs {
		i, ok := at[r.ThreadID]
		if !ok {
			i = len(gs)
			at[r.ThreadID] = i
			gs = append(gs, searchGroup{Thread: r.Edges.Thread})
		}
		gs[i].Hits = append(gs[i].Hits, r)
	}
	return gs
}

func searchPrev(d SearchData) string {
	if d.Page <= 1 {
		return ""
	}
	return searchURL(d, d.Page-1)
}

func searchNext(d SearchData) string {
	if !d.HasMore {
		return ""
	}
	return searchURL(d, d.Page+1)
}

// searchSegs 是命中楼层的摘要。只有图片、表情的楼层没有文字，换成个人主页上那种带标记的摘要，
// 免得留下一个没有字的链接。
func searchSegs(ctx context.Context, p *ent.Post, terms []string) []forum.Seg {
	if segs := forum.SearchExcerpt(p.BodyHTML, terms); len(segs) > 0 {
		return segs
	}
	return forum.Highlight(replyExcerpt(ctx, p), terms)
}

// segHTML 把切好的文字拼成 HTML，命中的关键词包在 <mark> 里。直接拼字符串，
// 免得模板在 <mark> 前后插空格。
func segHTML(segs []forum.Seg) string {
	var b strings.Builder
	for _, s := range segs {
		if s.Hit {
			b.WriteString("<mark>" + html.EscapeString(s.Text) + "</mark>")
		} else {
			b.WriteString(html.EscapeString(s.Text))
		}
	}
	return b.String()
}

// CommentBlock 是一层楼下面的楼中楼。
type CommentBlock struct {
	Comments []*ent.Comment
	Total    int
	Page     int          // 0：只显示最早的几条；大于 0：展开以后的第几页
	FormOpen bool         // 评论框直接显示出来（没开 JS 时点了"评论"，或者出错重新显示）
	Body     string       // 评论框里预先填好的内容
	Err      string       // 评论框下面的错误
	ReplyTo  *ent.Comment // 评论框正在回复的评论
	NewID    int          // 刚发的评论，闪一下
	Held     []HeldView   // 看的人自己在这层楼下面等审核（或者被驳回了）的，别人看不到
	NewHeld  int          // 刚压下来的那条，闪一下
}

func (b CommentBlock) pages() int { return forum.CommentPages(b.Total) }

// more 是预览时没显示出来的条数。
func (b CommentBlock) more() int {
	if b.Page > 0 {
		return 0
	}
	return b.Total - len(b.Comments)
}

// pager 表示展开以后要不要显示翻页和"收起"。
func (b CommentBlock) pager() bool { return b.Page > 0 && b.Total > forum.CommentsPreview }

func (b CommentBlock) replyToValue() string {
	if b.ReplyTo == nil {
		return ""
	}
	return strconv.Itoa(b.ReplyTo.ID)
}

// commentPlaceholder 是评论框的提示文字：回复某人时是"回复 某某："。
func commentPlaceholder(ctx context.Context, t *ent.Thread, b CommentBlock) string {
	if b.ReplyTo != nil {
		return strings.ReplaceAll(i18n.T(ctx, "cm.reply_placeholder"), "{name}", who(ctx, t, b.ReplyTo.Edges.Author).Name)
	}
	return i18n.T(ctx, "cm.placeholder")
}

// 楼中楼的地址。带 #cm 的是整页（没开 JS 时用），/p/{id}/comments 是 HTMX 取的片段。
func commentsURL(threadID int, p *ent.Post, page int) string {
	u := threadPageURL(threadID, forum.PageOfFloor(p.Floor))
	if page > 0 {
		u = fmt.Sprintf("/t/%d?page=%d&open=%d&cpage=%d", threadID, forum.PageOfFloor(p.Floor), p.ID, page)
	}
	return u + "#cm" + strconv.Itoa(p.ID)
}

// CommentsURL 是 commentsURL 给网页层用的版本。
func CommentsURL(threadID int, p *ent.Post, page int) string { return commentsURL(threadID, p, page) }
func commentsPart(postID, page int) string {
	return fmt.Sprintf("/p/%d/comments?page=%d", postID, page)
}
func commentPostURL(postID int) string { return fmt.Sprintf("/p/%d/comments", postID) }
func commentDeleteURL(id int) string   { return fmt.Sprintf("/c/%d/delete", id) }

// commentFormURL 是没开 JS 时"评论"和评论里"回复"的链接：打开那一页，评论框直接显示，to 是回复的评论。
func commentFormURL(threadID int, p *ent.Post, to int) string {
	u := fmt.Sprintf("/t/%d?page=%d&sub=%d", threadID, forum.PageOfFloor(p.Floor), p.ID)
	if to > 0 {
		u += "&rc=" + strconv.Itoa(to)
	}
	return u + "#cf" + strconv.Itoa(p.ID)
}

// CommentURL 是一条评论的地址：帖子页把那一楼的楼中楼展开到它所在的页。
func CommentURL(threadID, floor, commentID int) string {
	return fmt.Sprintf("/t/%d?page=%d&c=%d#c%d", threadID, forum.PageOfFloor(floor), commentID, commentID)
}

// HeldCommentURL 是自己等审核的一条评论在帖子页上的位置。
func HeldCommentURL(threadID, floor, heldID int) string {
	return threadPageURL(threadID, forum.PageOfFloor(floor)) + "#held-" + strconv.Itoa(heldID)
}

// replyToValue 是回复框里隐藏字段 reply_to 的值。
func (d ThreadData) replyToValue() string {
	if d.ReplyTo == nil {
		return ""
	}
	return strconv.Itoa(d.ReplyTo.Floor)
}

// replyChip 是回复框上面"回复 谁 · 几楼"的提示，和脚本里用的是同一个模板。
func replyChip(ctx context.Context, t *ent.Thread, p *ent.Post) string {
	if p == nil {
		return ""
	}
	return strings.NewReplacer("{name}", who(ctx, t, p.Edges.Author).Name, "{floor}", floorLabel(ctx, p.Floor)).
		Replace(i18n.T(ctx, "reply.to"))
}

// Quote 是点"引用"时放进回复框的 Markdown：作者、楼层号（链接到那一楼）和原文摘要。
// 匿名主题里写的是代号（加粗，不带 @，免得变成提到某个真实的用户）；注销了的人写"已注销用户"。
func Quote(ctx context.Context, t *ent.Thread, p *ent.Post) string {
	l, body := quoteLabels(ctx), forum.ShowRolls(p.Body, p.BodyHTML)
	if w := who(ctx, t, p.Edges.Author); w.Anon || w.Gone {
		return forum.QuoteTextAnon(w.Name, p.Floor, floorURL(t.ID, p.Floor), body, l)
	}
	return forum.QuoteText(authorName(p.Edges.Author), p.Floor, floorURL(t.ID, p.Floor), body, l)
}

// replyActURL 是楼层上"回复""引用"的链接，给没开 JS 的浏览器用：打开这一楼所在的页，
// 回复框预先填好（kind 是 reply 或 quote）。开了 JS 时脚本直接把内容放进回复框，不跳转。
func replyActURL(threadID, floor int, kind string) string {
	return fmt.Sprintf("/t/%d?page=%d&%s=%d#reply", threadID, forum.PageOfFloor(floor), kind, floor)
}

// op 是 1 楼，只有第一页有，其他页为 nil。帖子页把它单独放一张卡片。
func (d ThreadData) op() *ent.Post {
	if len(d.Posts) > 0 && d.Posts[0].Floor == 1 {
		return d.Posts[0]
	}
	return nil
}

// threadVideo 是视频帖的视频；不是视频帖时第二个返回值为假。
func threadVideo(t *ent.Thread) (video.Video, bool) {
	if t == nil || t.VideoURL == "" {
		return video.Video{}, false
	}
	return video.Parse(t.VideoURL)
}

// videoSiteName 是信息栏里视频网站的名字；直链没有网站，写它的域名。
func videoSiteName(ctx context.Context, v video.Video) string {
	if v.Site == video.File {
		return v.Host()
	}
	return i18n.T(ctx, "video.site."+string(v.Site))
}

// videoOpenLabel 是信息栏右边"去原网站看"的链接文字。
func videoOpenLabel(ctx context.Context, v video.Video) string {
	if v.Site == video.File {
		return i18n.T(ctx, "video.open_file")
	}
	return i18n.T(ctx, "video.open", i18n.T(ctx, "video.site."+string(v.Site)))
}

// pollURL 是投票卡提交、取卡片的地址。
func pollURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/poll" }

// pollQuestion 是投票卡的标题：写了问题用问题，没写用主题标题。
func pollQuestion(t *ent.Thread, pv *forum.PollView) string {
	if pv.Poll.Question != "" {
		return pv.Poll.Question
	}
	return t.Title
}

// pollKind 是"单选"或"多选，最多 N 项"。
func pollKind(ctx context.Context, pv *forum.PollView) string {
	if pv.Single() {
		return i18n.T(ctx, "poll.single")
	}
	return i18n.T(ctx, "poll.multi", pv.Poll.MaxChoices)
}

// pollMaxLabel 是发帖页"最多选几项"的选项文字。
func pollMaxLabel(ctx context.Context, n int) string {
	if n <= 1 {
		return i18n.T(ctx, "poll.single")
	}
	return i18n.T(ctx, "poll.pick_up_to", n)
}

// pollDaysLabel 是发帖页"多久结束"的选项文字。
func pollDaysLabel(ctx context.Context, n int) string {
	switch n {
	case 0:
		return i18n.T(ctx, "poll.days_none")
	case 1:
		return i18n.T(ctx, "poll.days_1")
	}
	return i18n.T(ctx, "poll.days_n", n)
}

// pollVotes 是"N 票"。
func pollVotes(ctx context.Context, n int) string {
	if n == 1 {
		return i18n.T(ctx, "poll.votes_1")
	}
	return i18n.T(ctx, "poll.votes", n)
}

// pollLeft 是离截止还有多久："还剩 3 天""还剩 5 小时""不到 1 小时"。
func pollLeft(ctx context.Context, until time.Time) string {
	d := time.Until(until)
	switch {
	case d >= 24*time.Hour:
		return i18n.T(ctx, "poll.left_days", int(math.Round(d.Hours()/24)))
	case d >= time.Hour:
		return i18n.T(ctx, "poll.left_hours", int(math.Ceil(d.Hours())))
	}
	return i18n.T(ctx, "poll.left_soon")
}

// pollPct 是一个选项占参与人数的百分比（多选时加起来超过 100%）。
func pollPct(votes, voters int) string {
	if voters <= 0 {
		return "0%"
	}
	return strconv.Itoa(int(math.Round(float64(votes)*100/float64(voters)))) + "%"
}

// pollNote 是投票卡底下的一句说明：没登录、不能投、投了才能看结果、结束了谁都能看……
func pollNote(ctx context.Context, pv *forum.PollView, v Viewer, revote bool) string {
	switch {
	case !pv.Open:
		return ""
	case v.User == nil:
		return i18n.T(ctx, "poll.need_login")
	case !pv.CanVote:
		return i18n.T(ctx, "poll.cant_vote")
	case pv.Voted && !revote:
		return i18n.T(ctx, "poll.voted")
	case pv.Poll.HideResults && !pv.Results:
		return i18n.T(ctx, "poll.hidden")
	}
	return ""
}

// pollErr 表示发帖表单里投票部分有错（展开"加个投票"）。
func pollErr(errs map[string]string) bool {
	for k := range errs {
		if strings.HasPrefix(k, "poll") {
			return true
		}
	}
	return false
}

// hasCover 表示列表里要不要给这个主题显示视频封面：是视频帖，也抓到了封面。
func hasCover(t *ent.Thread) bool { return t != nil && t.VideoURL != "" && t.VideoThumb != "" }

// heroVideo 是帖子页标题下面的大播放器：视频帖的第一页，1 楼没被删的时候才有。
func (d ThreadData) heroVideo() (video.Video, bool) {
	if op := d.op(); op == nil || op.DeletedAt != nil {
		return video.Video{}, false
	}
	return threadVideo(d.Thread)
}

// opShown 是页面上显示的 1 楼：视频帖的视频已经放大放在标题下面了，正文里就不再放一遍。
func (d ThreadData) opShown() *ent.Post { return shownPost(d.Thread, d.op()) }

func shownPost(t *ent.Thread, p *ent.Post) *ent.Post {
	if p == nil || p.Floor != 1 || p.DeletedAt != nil {
		return p
	}
	if _, ok := threadVideo(t); !ok {
		return p
	}
	cp := *p
	cp.BodyHTML = markdown.StripFirstVideo(p.BodyHTML)
	return &cp
}

// replies 是这一页除了 1 楼以外的楼层。
func (d ThreadData) replies() []*ent.Post {
	if d.op() != nil {
		return d.Posts[1:]
	}
	return d.Posts
}

// maxParticipants 是侧栏"参与讨论"最多显示几个头像。
const maxParticipants = 12

// participants 是这一页回过帖的人（去重，楼主和已删除的楼层不算），侧栏显示成一排头像。
func (d ThreadData) participants() []*ent.User {
	seen := map[int]bool{d.Thread.AuthorID: true}
	var us []*ent.User
	for _, p := range d.Posts {
		if p.DeletedAt != nil || seen[p.AuthorID] || p.Edges.Author == nil {
			continue
		}
		seen[p.AuthorID] = true
		us = append(us, p.Edges.Author)
		if len(us) == maxParticipants {
			break
		}
	}
	return us
}

// Viewer 是渲染楼层时"谁在看"：决定显示哪些按钮，以及删除楼层的人叫什么。
type Viewer struct {
	User       *ent.User
	Users      map[int]*ent.User         // 用户 ID → 用户，只装删除了楼层或主题的人
	Muted      bool                      // 被禁言了，或者还没验证邮箱：不显示回复、编辑、回应、举报
	Reported   map[int]bool              // 自己举报过、还没处理的楼层
	Drawn      map[int]bool              // 这一页里抽楼时被抽中过的楼层（不只是看的人自己的）
	Badges     map[int][]forum.Badge     // 楼层作者 ID → 楼层头部显示的小勋章（银和金，最多 PostBadges 枚）
	Mark       SavedMark                 // 看的人对这个主题的收藏和定的提醒
	Watching   bool                      // 看的人关注了这个主题
	Blocked    map[int]bool              // 看的人屏蔽的人：他们的楼层、楼中楼折起来（匿名主题除外）
	Page       int                       // 正在看第几页（收藏按钮没开 JS 时提交完回到这一页）
	Tippers    map[int][]forum.Tipper    // 楼层 ID → 给这层楼打赏过的人（打赏多的在前）
	TipLeft    int                       // 看的人今天还能打赏多少星砂
	Denied     *forum.BoardDenied        // 这个版块现在不让他回帖的原因，让回时为 nil
	Resting    bool                      // 现在是休息时间，他不能编辑（见 forum 包 hours.go）
	RestAt     time.Time                 // 马上就到休息时间了：什么时候开始，还早时是零值
	RestIn     time.Duration             // 离休息时间还有多久
	By         int                       // 正在只看谁（他写过的一层楼），看全部时为 0
	SideCard   bool                      // 右边有写着回复数的卡片（潮汐风格没有）
	Help       *forum.HelpView           // 求助帖的情况和看的人能做什么，不是求助帖时为 nil
	SeesHidden bool                      // 看得到这个主题里回复可见的内容（回过帖、是楼主、是版主）
	Waiting    bool                      // 回过帖了，还在等审核，通过以后才看得到
	Hidden     map[int]forum.HiddenCheck // 楼层号 → 先藏起来的楼层（1 是整个主题），只有版主有
	Rules      forum.Rules               // 发出去多久以后不能再改
	Now        time.Time
	Moved      MovedMarks // 挪走、挪来的楼层（见 moveposts.go）
	Pace       forum.Pace // 慢速模式和定时锁定（见 slowmode.go）
	Pics       bool       // 星图开着：楼层菜单里能选放不放（见 pics.go）
	CanCard    bool       // 是楼主，1 楼后面还能放一张外接应用的卡片

	Same   map[int][]*ent.User     // 楼层作者 ID → 版主确认过、公开了的同一个人的别的号
	Shills map[int]forum.SameLevel // 查过有没有托：像楼主自己的号
	Trade  *forum.TradeWatch       // 交易版块里要提醒的
}

// canOnly 表示楼层上放"只看 TA"：有回复、没在只看某人、没删也没折起来。注销了的人不放（见 forum.FloorAuthor）。
func (v Viewer) canOnly(t *ent.Thread, p *ent.Post) bool {
	return v.By == 0 && t.ReplyCount > 0 && p.DeletedAt == nil && !v.hides(t, p.AuthorID) &&
		(t.Anonymous || p.AuthorID == t.AuthorID || !forum.IsDeleted(p.Edges.Author))
}

// canContext 表示楼层上放"前后楼层"：正在只看某人，去完整的帖子里看这一层前后别人说了什么。
func (v Viewer) canContext(p *ent.Post) bool { return v.By > 0 && p.Floor > 1 }

// onlyURL 是楼层上"只看 TA"的地址，楼主写的楼层都是只看楼主。
func onlyURL(t *ent.Thread, p *ent.Post) string {
	if p.AuthorID == t.AuthorID {
		return threadByURL(t.ID, 1, 1)
	}
	return threadByURL(t.ID, p.Floor, 1)
}

// onlyKey 是楼层上"只看楼主""只看 TA"的文案键。
func onlyKey(t *ent.Thread, p *ent.Post) string {
	if p.AuthorID == t.AuthorID {
		return "only.op"
	}
	return "only.ta"
}

// floorHref 是楼层号的链接：平时是这一页上的锚点；只看某人时去完整的帖子里看前后楼层。
func (v Viewer) floorHref(t *ent.Thread, floor int) string {
	if v.By > 0 {
		return floorURL(t.ID, floor)
	}
	return "#f" + strconv.Itoa(floor)
}

// PostBadges 是楼层头部最多显示几枚小勋章。
const PostBadges = 3

func (v Viewer) LoggedIn() bool { return v.User != nil }

// modIn 表示能管理主题 t 里的帖子：管得了这个版块的版主（包括版块版主）和管理员。
func (v Viewer) modIn(t *ent.Thread) bool { return forum.CanModerateThread(v.User, t) }

// canDelete 表示能删除这层楼（被禁言也能删自己的，被采纳了的不行）。
func (v Viewer) canDelete(t *ent.Thread, p *ent.Post) bool { return forum.CanDelete(v.User, t, p) }

func (v Viewer) canEdit(t *ent.Thread, p *ent.Post) bool {
	return !v.Muted && !v.Resting && forum.CanEdit(v.User, t, p) && !v.Rules.EditLate(v.User, t, p, v.Now)
}

// canReact 表示能点表情回应。
func (v Viewer) canReact(t *ent.Thread) bool { return v.User != nil && !v.Muted && t.DeletedAt == nil }

// canComment 表示能在这层楼下面发楼中楼：能回复，而且楼层没删除。
func (v Viewer) canComment(t *ent.Thread, p *ent.Post) bool {
	return v.canReply(t) && p.DeletedAt == nil
}

// showCommentForm 表示楼中楼下面放评论框。写着的时候到了休息时间，没开 JS 时整页重新显示，写的东西留在框里。
func (v Viewer) showCommentForm(t *ent.Thread, p *ent.Post, b CommentBlock) bool {
	return v.canComment(t, p) || v.Resting && b.FormOpen && b.Err != ""
}

// canDeleteComment 表示能删这条评论：作者本人或者管得了这个版块的版主。
func (v Viewer) canDeleteComment(t *ent.Thread, c *ent.Comment) bool {
	return forum.CanDeleteComment(v.User, t, c)
}

// canReplyComment 表示评论后面显示"回复"：能评论，而且不是自己的评论。
func (v Viewer) canReplyComment(t *ent.Thread, p *ent.Post, c *ent.Comment) bool {
	return v.canComment(t, p) && c.AuthorID != v.User.ID
}

// canReply 表示能回复：登录了、没被禁言、版块让他回、主题没删除，而且没锁定或者自己是版主。
func (v Viewer) canReply(t *ent.Thread) bool {
	return v.User != nil && !v.Muted && v.Denied == nil && t.DeletedAt == nil && (!t.Locked || v.modIn(t))
}

// canReport 表示显示"举报"：登录的普通成员看别人还在的楼层。版主直接处理，不用举报。
func (v Viewer) canReport(t *ent.Thread, p *ent.Post) bool {
	return v.User != nil && !v.Muted && !v.modIn(t) && p.AuthorID != v.User.ID && p.DeletedAt == nil && t.DeletedAt == nil
}

// hasActs 表示楼层底部要不要显示操作区。
func (v Viewer) hasActs(t *ent.Thread, p *ent.Post) bool {
	return v.canDelete(t, p) || v.canReply(t) || v.canReport(t, p) || v.canDrawAt(t, p) || v.canTip(t, p) || v.canOnly(t, p) || v.canContext(p) || v.canAccept(t, p) || v.canPics(t, p) || v.canCardAt(p)
}

// canDraw 表示能在这个主题里抽楼（楼主或版主；被禁言了不行）。
func (v Viewer) canDraw(t *ent.Thread) bool { return !v.Muted && forum.CanDraw(v.User, t) }

// canDrawAt 表示这层楼的操作里放"抽楼"：只放在 1 楼，有回复才放。
func (v Viewer) canDrawAt(t *ent.Thread, p *ent.Post) bool {
	return p.Floor == 1 && t.ReplyCount > 0 && v.canDraw(t)
}

// canCardAt 表示这层楼的操作里放"放一张卡片"：只有楼主自己的 1 楼，有能放的应用、还没放过。
func (v Viewer) canCardAt(p *ent.Post) bool { return p.Floor == 1 && v.CanCard }

// hasMoreActs 表示这层楼有没有平时收起来的操作（编辑、删除、举报、引用）。
// 触屏上它们收在"⋯"后面，有才显示"⋯"。
func (v Viewer) hasMoreActs(t *ent.Thread, p *ent.Post) bool {
	return v.canEdit(t, p) || v.canDelete(t, p) || v.canReply(t) || (!v.Reported[p.ID] && v.canReport(t, p)) || v.canDrawAt(t, p) || v.canOnly(t, p) || v.canPics(t, p) || v.canCardAt(p)
}

// deleteNeedsReason 表示删除时要不要填原因：版主删别人的帖子会写管理日志。
func (v Viewer) deleteNeedsReason(t *ent.Thread, p *ent.Post) bool {
	return v.modIn(t) && v.User.ID != p.AuthorID
}

func (v Viewer) name(ctx context.Context, id *int) string {
	if id == nil {
		return ""
	}
	if u := v.Users[*id]; u != nil {
		return userName(ctx, u)
	}
	return "#" + strconv.Itoa(*id)
}

// deletedKey 是已删除楼层的提示：作者自己删的，管理员删的，还是先藏起来、等版主看的，还是彻底删除了的。
func deletedKey(p *ent.Post) string {
	if p.PurgedAt != nil {
		return "purge.post_gone"
	}
	if p.DeletedBy == nil {
		return "aihide.post"
	}
	if p.DeletedBy != nil && *p.DeletedBy == p.AuthorID {
		return "post.deleted_self"
	}
	return "post.deleted_mod"
}

// replyDenied 是回复框那里要说的"为什么不能回"。返回 nil 时照常显示回复框，或者请游客登录。
func (d ThreadData) replyDenied() *forum.BoardDenied {
	no := d.Viewer.Denied
	if no == nil || d.Viewer.User == nil && !no.Staff && !no.Resting {
		return nil
	}
	if no.Resting && d.ReplyError != "" && d.ReplyBody != "" {
		return nil // 写着的时候到了休息时间，没开 JS 时整页重新显示：写的东西要留着，回复框下面有原因
	}
	return no
}

// canShowReply 表示侧栏和底部要不要显示回复入口（游客也显示，点了去登录）。版块现在不让他回帖时不显示。
func (d ThreadData) canShowReply() bool {
	if d.replyDenied() != nil {
		return false
	}
	return d.Thread.DeletedAt == nil && (!d.Thread.Locked || d.Viewer.modIn(d.Thread))
}

// EditData 是编辑帖子页。
type EditData struct {
	Thread *ent.Thread
	Post   *ent.Post
	Title  string
	Body   string
	Tag    int  // 1 楼：主题的标签
	ByMod  bool // 版主在改别人的帖子
	CanAsk bool // 是自己的普通帖子的 1 楼：最下面能标成求助
	Errors map[string]string
}

// ModTab 是版务页顶部的标签：举报、待审核、封禁名单、管理日志。
type ModTab string

const (
	TabReports ModTab = "reports"
	TabReview  ModTab = "review"
	TabBans    ModTab = "bans"
	TabLog     ModTab = "log"
	TabPosts   ModTab = "posts"
	TabSame    ModTab = "same"
)

// ReportsData 是举报队列页。
type ReportsData struct {
	Groups      []forum.ReportGroup
	Page, Pages int
	Total       int // 一共几层楼

	Punished map[int]forum.Punished     // 作者以前被处罚过几次，没有过的、看的人管不着的不在里面
	Wrong    map[int]forum.ReportRecord // 老是报错的举报人
	Skip     bool                       // 老是报错的人不算人数（后台"多人举报"开着）
	Avatars  []forum.PicAvatar          // 图片审查盖住的头像，只有全站版主、管理员有，放在第一页最上面
}

// ReportsURL 是举报队列第 page 页的地址。
func ReportsURL(page int) templ.SafeURL {
	if page <= 1 {
		return "/admin/reports"
	}
	return templ.SafeURL("/admin/reports?page=" + strconv.Itoa(page))
}

func (d ReportsData) prev() string {
	if d.Page <= 1 {
		return ""
	}
	return string(ReportsURL(d.Page - 1))
}

func (d ReportsData) next() string {
	if d.Page >= d.Pages {
		return ""
	}
	return string(ReportsURL(d.Page + 1))
}

// anyHidden 表示队列里有先藏起来的。
func (d ReportsData) anyHidden() bool { return slices.ContainsFunc(d.Groups, forum.ReportGroup.Hidden) }

func (d ReportsData) intro(ctx context.Context) string {
	if d.anyHidden() {
		return sentences(ctx, i18n.T(ctx, "reports.intro"), i18n.T(ctx, "reports.intro_hidden"))
	}
	return i18n.T(ctx, "reports.intro")
}

// reportsShown 是每层楼在队列里最多列出几条举报，其余的折叠成"还有 N 条"。
const reportsShown = 5

func shownReports(g forum.ReportGroup) []*ent.Report {
	return g.Reports[:min(len(g.Reports), reportsShown)]
}

func hiddenReports(g forum.ReportGroup) int { return max(len(g.Reports)-reportsShown, 0) }

// reportReasons 是举报理由的选项。
func reportReasons() []report.Reason { return forum.ReportReasons }

func reasonKey(r report.Reason) string { return "report.reason." + string(r) }

// reasonText 是队列里一种理由的标签。图片审查的写出是哪一类，pics 是这层楼里等着看的图。
func reasonText(ctx context.Context, r report.Reason, pics []VeiledPic) string {
	if k := picKindOf(pics); r == report.ReasonImage && k != "" {
		return i18n.T(ctx, "picreview.tag_pic", i18n.T(ctx, "picreview.k."+k))
	}
	return i18n.T(ctx, reasonKey(r))
}

// onlyPics 表示这层楼在队列里只因为图片：没有别的举报，"忽略"就是把图放回来。
func onlyPics(g forum.ReportGroup) bool {
	return !slices.ContainsFunc(g.Reports, func(r *ent.Report) bool { return r.Reason != report.ReasonImage })
}

// judgeURL 是版主处理楼层里盖着的图的地址。
func judgeURL(postID int) string { return fmt.Sprintf("/p/%d/images", postID) }

// reportDeleteReason 是在举报队列里删除时预填的原因：最多的那种举报理由。
func reportDeleteReason(ctx context.Context, g forum.ReportGroup) string {
	rc := g.Reasons()
	if len(rc) == 0 {
		return ""
	}
	best := rc[0]
	for _, c := range rc[1:] {
		if c.Count > best.Count {
			best = c
		}
	}
	return i18n.T(ctx, "reports.delete_reason", i18n.T(ctx, reasonKey(best.Reason)))
}

// ownPicRe 是贴在帖子里的本站的图：地址没什么好看的，举报队列里写成"[图片]"。别的网站的照原样，可能就是要看它。
var ownPicRe = regexp.MustCompile(`!\[[^\]\n]*\]\(/uploads/[\w./-]+\)`)

// postExcerpt 是队列里显示的楼层摘要：Markdown 原文去掉多余空白，截取前 240 个字。
func postExcerpt(ctx context.Context, p *ent.Post) string {
	s := strings.Join(strings.Fields(ownPicRe.ReplaceAllLiteralString(p.Body, i18n.T(ctx, "quote.image"))), " ")
	if utf8.RuneCountInString(s) <= 240 {
		return s
	}
	return string([]rune(s)[:240]) + "…"
}

// NotificationsData 是通知页。
type NotificationsData struct {
	Items   []*ent.Notification // 带着触发的人、楼层和主题
	Page    int
	HasMore bool
	Unread  bool                // 只看未读（?filter=unread）
	Me      string              // 看的人的用户名（"全部勋章"的链接）
	Badges  []forum.EarnedBadge // 顶上的新勋章（只在第一页）
	Apps    []*ent.AppNote      // 顶上应用发来的（只在第一页）
	Site    []*ent.SiteNoteTo   // 顶上站长发来的、没看过的（只在第一页）
	SiteOld []*ent.SiteNoteTo   // 看过的，按时间和别的通知排在一起
	Orders  []*ent.ShopOrder    // 顶上商城处理好了、还没看过的（只在第一页）
	VIP     string              // 顶上会员的提醒：开通了、快到期、到期了（只在第一页）
	Push    bool                // 能开推送、一台设备都还没开，底下提一句
	Loc     *time.Location      // 站点时区，按天分段用
}

// notifDay 是通知页上的一天。
type notifDay struct {
	Label string // 今天、昨天、12月20日
	Items []notifRow
}

// notifRow 是通知页上的一条：论坛里的事，或者站长发来的（site）。
type notifRow struct {
	n    *ent.Notification
	site *ent.SiteNoteTo
}

func (r notifRow) at() time.Time {
	if r.site != nil {
		return r.site.CreatedAt
	}
	return r.n.CreatedAt
}

// days 把这一页的通知按天分开，顺序不变（新的在前）。
func (d NotificationsData) days(ctx context.Context) []notifDay {
	var out []notifDay
	last := ""
	rows := make([]notifRow, 0, len(d.Items)+len(d.SiteOld))
	for _, n := range d.Items {
		rows = append(rows, notifRow{n: n})
	}
	for _, n := range d.SiteOld {
		rows = append(rows, notifRow{site: n})
	}
	slices.SortStableFunc(rows, func(a, b notifRow) int { return b.at().Compare(a.at()) })
	for _, n := range rows {
		if k := dmDay(n.at(), d.Loc); k != last {
			out, last = append(out, notifDay{Label: dmDayLabel(ctx, n.at(), d.Loc)}), k
		}
		g := &out[len(out)-1]
		g.Items = append(g.Items, n)
	}
	return out
}

func notifPrev(d NotificationsData) string {
	if d.Page <= 1 {
		return ""
	}
	return notifPageURL(d, d.Page-1)
}

func notifNext(d NotificationsData) string {
	if !d.HasMore {
		return ""
	}
	return notifPageURL(d, d.Page+1)
}

// notifPageURL 是通知页的第几页，翻页时保留"未读"筛选。
func notifPageURL(d NotificationsData, page int) string {
	if d.Unread {
		return "/notifications?filter=unread&page=" + strconv.Itoa(page)
	}
	return "/notifications?page=" + strconv.Itoa(page)
}

// notifURL 是点通知去的地方：楼层，或者楼中楼里的那条评论。
func notifURL(n *ent.Notification) string {
	p := n.Edges.Post
	if c := n.Edges.Comment; c != nil {
		return CommentURL(p.ThreadID, p.Floor, c.ID)
	}
	return floorURL(p.ThreadID, p.Floor)
}

// notifKindKey 是"做了什么"的文案：审核通过的是楼中楼时说"评论"。
func notifKindKey(n *ent.Notification) string {
	if n.Kind == notification.KindApproved && n.CommentID != nil {
		return "notif.approved_comment"
	}
	return "notif." + string(n.Kind)
}

// notifExcerpt 是通知里内容的一小段（Markdown 原文，压成一行，剧透盖住）：楼中楼的通知是那条评论，
// 收藏的提醒是自己写的备注（写了的话），其他是楼层。
func notifExcerpt(ctx context.Context, n *ent.Notification) string {
	if c := n.Edges.Comment; c != nil {
		return commentExcerpt(ctx, c)
	}
	if n.Kind == notification.KindRemind && n.Note != "" {
		return n.Note
	}
	return forum.NotifyExcerpt(forum.ShowRolls(n.Edges.Post.Body, n.Edges.Post.BodyHTML), 120, quoteLabels(ctx))
}

// commentExcerpt 是一条楼中楼的摘要，剧透盖住。
func commentExcerpt(ctx context.Context, c *ent.Comment) string {
	body := c.Body
	if strings.Contains(body, "||") || strings.Contains(body, "]{") { // 可能有剧透、颜色：楼中楼的写法和楼层不完全一样，从渲染好的里面取
		body = forum.PlainText(c.BodyHTML)
	}
	return forum.NotifyExcerpt(body, 120, quoteLabels(ctx))
}

func quoteLabels(ctx context.Context) forum.QuoteLabels {
	return forum.QuoteLabels{Image: i18n.T(ctx, "quote.image"), Code: i18n.T(ctx, "quote.code")}
}

// bellTitle 是铃铛的提示文字：有未读时带上数字。
func bellTitle(ctx context.Context, n int) string {
	if n > 0 {
		return i18n.T(ctx, "notif.bell_unread", n)
	}
	return i18n.T(ctx, "notif.heading")
}

// countText 是角标上的数字，太多时显示 99+。
func countText(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

// BansData 是封禁名单页。
type BansData struct {
	Users []*ent.User
	By    map[int]*ent.User // 处理人
	Me    *ent.User
}

func (d BansData) canLift(u *ent.User) bool { return forum.CanRestrict(d.Me, u) }

func (d BansData) by(u *ent.User) *ent.User {
	if u.BanBy == nil {
		return nil
	}
	return d.By[*u.BanBy]
}

func banOf(u *ent.User) *forum.Restriction { return forum.RestrictionOf(u, time.Now()) }

// banKindKey 是处罚类型的文字：禁言、封禁。
func banKindKey(r *forum.Restriction) string { return "ban.kind." + string(r.Kind) }

// banUntil 是处罚到什么时候："永久"或者具体时间。
func banUntil(ctx context.Context, r *forum.Restriction) string {
	if r.Until == nil {
		return i18n.T(ctx, "ban.forever")
	}
	return fullTime(*r.Until)
}

// banUntilShort 是处罚面板标题上的一句话："到 2026-12-22 10:43 UTC"或"永久"。
func banUntilShort(ctx context.Context, r *forum.Restriction) string {
	if r.Until == nil {
		return i18n.T(ctx, "ban.forever")
	}
	return i18n.T(ctx, "ban.until_at", fullTime(*r.Until))
}

// banNotice 是被禁言的人在页头下面看到的提示。
func banNotice(ctx context.Context, r *forum.Restriction) string {
	var s string
	if r.Until == nil {
		s = i18n.T(ctx, "ban.notice_forever")
	} else {
		s = i18n.T(ctx, "ban.notice_until", fullTime(*r.Until))
	}
	if r.Reason != "" {
		s = sentences(ctx, s, i18n.T(ctx, "ban.reason_is", r.Reason))
	}
	return s
}

// bannedText 是被封禁的人登录时看到的提示。
func bannedText(ctx context.Context, e *forum.BannedError) string {
	var s string
	if e.Until == nil {
		s = i18n.T(ctx, "err.banned_forever")
	} else {
		s = i18n.T(ctx, "err.banned_until", fullTime(*e.Until))
	}
	if e.Reason != "" {
		s = sentences(ctx, s, i18n.T(ctx, "ban.reason_is", e.Reason))
	}
	return s
}

// sentences 把几句话接起来：英文中间空一格，中文句号后面直接接。
func sentences(ctx context.Context, parts ...string) string {
	sep := ""
	if isEN(ctx) {
		sep = " "
	}
	return strings.Join(parts, sep)
}

func banDurations() []string { return forum.BanDurations }

// NewThreadData 是发帖页。
type NewThreadData struct {
	Boards   []*ent.Board
	Sections []*ent.Section             // 版块用到的分区
	Denied   map[int]*forum.BoardDenied // 版块 ID → 现在不能在那里发主题的原因，能发的不在里面
	Rests    map[int]time.Time          // 版块 ID → 马上就到休息时间了，什么时候开始；还早的不在里面
	BoardID  int
	Tag      int // 选的版块标签
	Title    string
	Body     string
	Errors   map[string]string
	// 投票（发帖页折起来的"加个投票"）：出错重新显示时把填过的带回来
	PollOpen     bool
	PollQuestion string
	PollOptions  string // 一行一个
	PollMax      int
	PollDays     int
	PollShow     bool
	// 竞猜（"加个竞猜"）：同上；WagerCloses 是封盘时间输入框的值（站点时区）
	WagerOpen     bool
	WagerQuestion string
	WagerOptions  string
	WagerCloses   string
	// 求助：勾上了没有，悬赏填的什么
	Help   bool
	Bounty string
	// 从今日话题点进来时是今天的话题，发出去算话题帖
	Topic  *forum.Topic
	NoPics bool // 勾了"不放进星图"
}

// DrawData 是抽楼层的页面。出错重新显示时把填过的带回来。
type DrawData struct {
	Thread     *ent.Thread
	Draws      []*ent.Draw
	Viewer     Viewer
	Count      string
	MaxFloor   string
	OnePerUser bool
	SkipAuthor bool
	Errors     map[string]string
}

func drawURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/draw" }

// drawBy 是抽楼的人的名字。
// drawBy 是抽楼的人，drawWinnerName 是被抽中的人（匿名主题里是代号）。
func drawBy(ctx context.Context, t *ent.Thread, d *ent.Draw) string {
	if u := d.Edges.User; u != nil {
		return who(ctx, t, u).Name
	}
	return ""
}

func drawWinnerName(ctx context.Context, t *ent.Thread, w *ent.DrawWinner) string {
	if u := w.Edges.User; u != nil {
		return who(ctx, t, u).Name
	}
	return ""
}

// drawSummary 是"从 2–58 楼的 41 人里抽了 3 位"这一句。
func drawSummary(ctx context.Context, d *ent.Draw) string {
	n := len(d.Edges.Winners)
	if d.OnePerUser {
		return i18n.T(ctx, "draw.summary_people", d.MaxFloor, d.Candidates, n)
	}
	return i18n.T(ctx, "draw.summary_floors", d.MaxFloor, d.Candidates, n)
}

// AuthData 是登录和注册页。
type AuthData struct {
	Login     string
	Username  string
	Email     string
	Next      string
	FirstUser bool
	Errors    map[string]string
	Banned    *forum.BannedError // 登录的账号被封禁了
	Passkey   bool               // 这个地址上能用 Passkey 登录（HTTPS 加域名，或者 localhost）
	OAuth     []OAuthButton      // 配好了的第三方登录
	ForBoard  bool               // 游客打开了登录可见的版块：说明登录以后就能看
	ForFile   bool               // 没登录就来下载附件
	Moved     bool               // 安装向导刚从旧站搬完数据：提示用原来的账号登录
	Mode      string             // 注册方式：open、invite、closed，见 forum.RegisterModes
	Invite    string             // 邀请码：从邀请链接带来的，或者填过的
	MailLink  bool               // 配好了邮件：登录页有"用邮件登录"
}

// OAuthButton 是登录页、注册页上的一个第三方登录按钮。
type OAuthButton struct {
	Provider string // 见 forum.Providers
	URL      string
}

// OAuthRow 是账号设置里的一个第三方网站。
type OAuthRow struct {
	Provider string
	Enabled  bool          // 站点配着这个网站的登录（没配了只能解绑）
	Linked   *ent.Identity // 绑定的账号，没绑时为 nil
	Moved    bool          // 统一登录：绑的是站长以前接的那一家，现在登不进来，要重新绑
}

// OAuthSignupData 是用第三方账号注册的页面。
type OAuthSignupData struct {
	Provider   string
	Login      string // 对方网站上的名字
	Username   string
	Email      string // 对方确认过的邮箱，直接用
	NeedEmail  bool   // 对方没给确认过的邮箱，要自己填
	EmailValue string
	Next       string
	Errors     map[string]string
	NeedInvite bool   // 本站凭邀请码注册：要填邀请码
	Invite     string // 从邀请链接带来的，或者填过的
}

type oidcKey struct{}

// WithOIDC 在渲染前放进统一登录叫什么（站长起的，按钮上写的就是它）。
func WithOIDC(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, oidcKey{}, name)
}

// ProviderLabel 是第三方网站的名字（品牌名，只有微信在英文界面里叫 WeChat）。统一登录是站长起的名字，没起就写"统一登录"。
func ProviderLabel(ctx context.Context, p string) string {
	switch p {
	case forum.OIDC:
		if name, ok := ctx.Value(oidcKey{}).(string); ok {
			return name
		}
		return i18n.T(ctx, "oauth.oidc")
	case forum.QQ:
		return "QQ"
	case forum.WeChat:
		return i18n.T(ctx, "oauth.wechat")
	case forum.GitHub:
		return "GitHub"
	case forum.Google:
		return "Google"
	case forum.Discord:
		return "Discord"
	case forum.Phone:
		return i18n.T(ctx, "oauth.phone")
	}
	return p
}

// providerText 是带着网站名的一句话，网站名是第一个参数。
// 中文文案里网站名两边留着空格（"用 GitHub 登录"），名字是汉字时去掉（"用微信登录"）。
// 手机号不是网站，套不进这些句子，用键后面加 _phone 的另一句。统一登录的名字是站长起的（"公司账号"、"统一认证"），
// 也套不进去（"用统一登录登录"、"绑定公司账号账号"），用加 _oidc 的另一句，名字放在引号里。
func providerText(ctx context.Context, key, provider string, args ...any) string {
	if provider == forum.Phone {
		return i18n.T(ctx, key+"_phone", args...)
	}
	if provider == forum.OIDC {
		return i18n.T(ctx, key+"_oidc", append([]any{ProviderLabel(ctx, provider)}, args...)...)
	}
	const mark = "\x00"
	out := i18n.T(ctx, key, append([]any{mark}, args...)...)
	name := ProviderLabel(ctx, provider)
	if r, _ := utf8.DecodeRuneInString(name); unicode.Is(unicode.Han, r) {
		out = strings.NewReplacer(" "+mark+" ", name, " "+mark, name, mark+" ", name).Replace(out)
	}
	return strings.ReplaceAll(out, mark, name)
}

// SettingsData 是账号设置页。
type SettingsData struct {
	Tab         SettingsTab // 现在在哪一页
	Passkeys    []*ent.Passkey
	Blocked     []*ent.Block // 屏蔽的人（带着被屏蔽的人）
	NoticeMail  bool         // 站点打开了提醒邮件，这里能选要不要
	DigestDays  int          // 站点打开了热帖邮件：多少天没来才发，0 是没打开
	PushKey     string       // 开推送要用的公钥，空的是站长关掉了推送
	PushCount   int          // 有几台设备开着推送
	PasskeyOK   bool         // 这个地址上能用 Passkey
	HasPassword bool         // 有密码：改密码、添加 Passkey 前要输当前密码
	MaxPasskeys int
	OAuth       []OAuthRow
	Phone       OAuthRow             // 手机号：能不能用短信登录、绑的是哪个
	TwoFactor   *forum.TwoFactorInfo // 两步验证，没打开时是 nil
	Devices     []*ent.Session       // 还登录着的设备，最近用过的在前
	MoreDevices int                  // 太多了没列出来的有几个
	Device      int                  // 哪个是这台
	Grants      []*ent.AppGrant      // 同意用论坛账号登录的应用

	ProfileCards map[int]bool // 哪些应用在他主页上写了一行：编号 → 露着没有
	HiddenApps   []*ent.App   // 他收起来的应用

	Rename forum.RenameRule // 能不能自己改用户名
	Loc    *time.Location
	Name   string // 没开 JS 提交时保留填的 Passkey 名字

	At            string // Notice 和 Errors 属于哪一节：password、twofactor、passkeys、phone、oauth、devices……
	TwoFactorForm string // 两步验证那一节里填错了验证码的是哪个小表单：recovery、off
	Notice        string // 刚做完的事（i18n 键）
	NoticeSite    string // 提示里说的是哪个第三方网站（绑定、解绑），没有时为空
	Errors        map[string]string
}

// secErr 是 sec 这一节里某个字段的错误。
func (d SettingsData) secErr(ctx context.Context, sec, field string) string {
	if d.At != sec {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

// notice 是 sec 这一节刚做完的事。
func (d SettingsData) notice(ctx context.Context, sec string) string {
	if d.At != sec || d.Notice == "" {
		return ""
	}
	if d.NoticeSite != "" {
		return providerText(ctx, d.Notice, d.NoticeSite)
	}
	return i18n.T(ctx, d.Notice)
}

// identityUsed 是第三方账号的"上次使用"。
func identityUsed(ctx context.Context, id *ent.Identity) string {
	if id.LastUsedAt == nil {
		return i18n.T(ctx, "passkey.never")
	}
	return i18n.T(ctx, "passkey.used_at", i18n.RelTime(ctx, *id.LastUsedAt))
}

// BannedText 是封禁的说明（到什么时候、原因），给网页层的 JSON 接口用。
func BannedText(ctx context.Context, e *forum.BannedError) string { return bannedText(ctx, e) }

// passkeyUsed 是 Passkey 列表里的"上次使用"。
func passkeyUsed(ctx context.Context, pk *ent.Passkey) string {
	if pk.LastUsedAt == nil {
		return i18n.T(ctx, "passkey.never")
	}
	return i18n.T(ctx, "passkey.used_at", i18n.RelTime(ctx, *pk.LastUsedAt))
}

// ForgotData 是找回密码页。
type ForgotData struct {
	Login  string
	Mail   bool // 站点配置了邮件
	Sent   bool // 已经提交过（不管账号存不存在，都显示同样的话）
	Errors map[string]string
}

// VerifyData 是"验证邮箱"页（还没验证的人自己看）。
type VerifyData struct {
	Email    string // 验证邮件发到的地址
	Sent     bool   // 刚重发过
	Change   bool   // 提交过改邮箱的表单：展开它
	NewEmail string
	NoPass   bool              // 用第三方账号注册、没设密码：改邮箱不用输密码
	Errors   map[string]string // form 是重发的错误，change、email、password 是改邮箱的错误
}

// VerifyConfirmData 是验证邮件里的链接打开的页面。
type VerifyConfirmData struct {
	Token    string
	Username string
	Invalid  bool // 链接无效、过期了或者用过了
}

// ResetData 是设置新密码页。
type ResetData struct {
	Token    string
	Username string
	Invalid  bool // 链接无效或者过期了
	Errors   map[string]string
}

// OAuthStatus 是管理页"第三方登录"区块里的一个网站。
type OAuthStatus struct {
	Provider string
	On       bool
	Callback string // 在对方网站上建应用时要填的回调地址（微信只填域名）；没设置对外地址时为空
	Form     ConfForm
}

// callbackKey 是回调地址前面的说明：微信那边叫"授权回调域"。
func (o OAuthStatus) callbackKey() string {
	if o.Provider == forum.WeChat {
		return "admin.oauth_domain"
	}
	return "admin.oauth_callback"
}

// SetupData 是安装向导。
type SetupData struct {
	Mode       string // new（全新安装）、move（从旧站搬过来）、file（上传备份文件恢复）
	Code       string // 安装码（从链接里带过来的，或者上次填的）
	DBChoice   bool   // 能在网页上选数据库（没有用环境变量、命令行参数或配置文件指定过）
	DB         string // sqlite、postgres（和论坛放一台）或 remote（PostgreSQL 单独一台、云数据库）
	Container  bool   // 论坛跑在容器里：装 PostgreSQL 的办法和地址怎么填不一样
	DBFixed    string // 不能选时，显示用的数据库说明
	SQLitePath string // 选 SQLite 时数据库文件的位置
	PG         SetupPG
	DBResult   string // 连接数据库时的原始报错（驱动的英文原话，不翻译）
	Site       SetupSite
	Locked     map[string]string // 由环境变量或命令行参数设置、网页上改不了的项：表单字段名 → 环境变量名或 --参数名
	Username   string
	Email      string
	MoveURL    string // 旧站地址（令牌不回填）
	ConfigFile string // 设置会写到哪个文件
	Problem    string // 其他出错的原话（比如写配置文件失败）
	Errors     map[string]string
}

// setupSize 是"这个站打算做多大"里的一样：DB 是交上来的值，Name 是数据库的名字，文字是 setup.size_<Key>。
type setupSize struct{ DB, Key, Icon, Tone, Name string }

var setupSizeList = []setupSize{
	{"sqlite", "small", "people", "ok", "SQLite"},
	{"postgres", "open", "chart", "blue", "PostgreSQL"},
	{"remote", "big", "server", "plum", "PostgreSQL"},
}

// setupPGCmds 是自己的服务器上装 PostgreSQL、建空数据库的命令，和 README 里的一样。
const setupPGCmds = `sudo apt install -y postgresql
sudo -u postgres createuser --pwprompt sunkenstar
sudo -u postgres createdb --owner sunkenstar sunkenstar`

// nearHost 是 PostgreSQL 和论坛放一台时地址填什么。容器里的 127.0.0.1 是容器自己，要站长自己填。
func (d SetupData) nearHost() string {
	if d.Container {
		return ""
	}
	return "127.0.0.1"
}

// UsesPG 报告选的是不是 PostgreSQL（放哪台都算）。
func (d SetupData) UsesPG() bool { return d.DB == "postgres" || d.DB == "remote" }

// NewSetupPG 是连接信息的初始值。
func NewSetupPG(container bool) SetupPG {
	return SetupPG{Host: SetupData{Container: container}.nearHost(), Port: "5432", Name: "sunkenstar", User: "sunkenstar", SSLMode: "disable"}
}

// SetupModes 是安装向导的三种方式。
var SetupModes = []string{"new", "move", "file"}

// setupModeURL 是切换安装方式的链接，带着链接里的安装码。
func setupModeURL(code, mode string) templ.SafeURL {
	v := url.Values{}
	if mode != "new" {
		v.Set("mode", mode)
	}
	if code != "" {
		v.Set("code", code)
	}
	if len(v) == 0 {
		return "/setup"
	}
	return templ.SafeURL("/setup?" + v.Encode())
}

// setupFormAttrs 是表单的额外属性：上传备份文件时要用 multipart 编码。
// currentAttr 给当前所在的标签链接加 aria-current="page"（写成布尔属性时值是空的，读屏软件当成 false）。
func currentAttr(on bool) templ.Attributes {
	if on {
		return templ.Attributes{"aria-current": "page"}
	}
	return nil
}

// trueAttr 在 on 时给元素加上 name="true"（比如等级表里现在这一级的 aria-current）。
func trueAttr(name string, on bool) templ.Attributes {
	if on {
		return templ.Attributes{name: "true"}
	}
	return nil
}

// oobAttr 让这块 HTML 跟着别的响应一起回去，按 id 换掉页面上的同一块（HTMX 的 OOB 替换）。
func oobAttr(on bool) templ.Attributes {
	if on {
		return templ.Attributes{"hx-swap-oob": "true"}
	}
	return nil
}

func setupFormAttrs(mode string) templ.Attributes {
	if mode == "file" {
		return templ.Attributes{"enctype": "multipart/form-data"}
	}
	return nil
}

// setupIntroKey 是页首那句说明：搬家和恢复不建管理员，用旧站的账号登录。
func setupIntroKey(mode string) string {
	if mode == "new" {
		return "setup.intro"
	}
	return "setup.intro_restore"
}

// setupSubmitKey 是提交按钮的文案。
func setupSubmitKey(mode string) string {
	switch mode {
	case "move":
		return "setup.submit_move"
	case "file":
		return "setup.submit_file"
	}
	return "setup.submit"
}

// SetupProgressData 是从旧站搬数据、恢复备份时的进度。
type SetupProgressData struct {
	Mode    string // move 或 file
	Mine    bool   // 是这个浏览器提交的：显示详细进度；别人打开只看到"正在恢复"
	Phase   string // connect、receive、read、load、verify、done
	Host    string // 旧站的主机名
	Tables  []SetupTable
	Rows    int64
	Elapsed string
	Got     string // 已经收到（读了）多少，比如 13.5 MB；还没开始时为空
	Total   string // 备份文件一共多大；从旧站拉取时不知道，为空
}

// SetupTable 是导入完的一张表。
type SetupTable struct {
	Name string
	Rows int64
}

// SetupPG 是安装向导里 PostgreSQL 的连接信息（密码不回填）。
type SetupPG struct {
	Host, Port, Name, User, SSLMode string
}

// SetupSite 是安装向导里的站点设置。
type SetupSite struct {
	Name, Desc, BaseURL, Lang, Skin, Theme string
}

// UserData 是个人主页。
type UserData struct {
	Profile *ent.User
	Apps    []*AppCard // "在玩什么"：外接应用写的几行
	Tab     string     // "replies" 是回复标签，"bookmarks" 是收藏标签、"drafts" 是草稿标签（只有本人），"levels" 是等级标签，"badges" 是勋章标签，"pics" 是星图，"following"、"followers" 是关注的人和粉丝，空着是主题标签
	Threads []*ent.Thread
	Replies []*ent.Post // 回复标签里的楼层（带主题和版块）

	Bookmarks     []*ent.Bookmark   // 收藏标签里的收藏（带主题），只有看自己的主页时有
	BookmarkCount int               // 收藏标签上的数字，只有看自己的主页时有
	Reminders     []*ent.Bookmark   // 收藏标签第一页最上面：还没到点的提醒（带主题）
	Now           time.Time         // 站点时区的现在，写提醒的时间用
	Drafts        []forum.DraftItem // 草稿标签里没发出去的，只有看自己的主页时有
	DraftCount    int               // 草稿标签上的数字，只有看自己的主页时有
	PicCount      int               // 星图标签上的数字，0 就没有这一栏
	Wall          UserWall          // 星图标签
	Page          int
	HasMore       bool
	IsSelf        bool
	CanRoles      bool // 管理员看别人的主页：可以修改身份
	CanBan        bool // 版主看普通成员（管理员还能看版主）：可以禁言、封禁
	ShowBan       bool // 显示处罚状态：版主和管理员看别人的主页
	Ban           *forum.Restriction
	BanBy         *ent.User    // 处理人
	Past          *forum.Past  // 以前的记录和内部备注（只对版主和管理员有值）
	Mates         []forum.Mate // 很像他的别的号（同上）
	Same          []*ent.User  // 版主确认过、公开了的，和他是同一个人的别的号
	CanSame       bool         // 看的人能去查他和别人是不是同一个人
	NoteErr       string       // 记备注出错时的文案键
	NoteValue     string       // 出错时填的备注
	Stats         forum.UserStats

	Unverified bool // 这个人还没验证邮箱（只对版主和管理员有值）
	TwoFactor  bool // 这个人打开了两步验证（只对管理员有值）

	Why forum.RemoveWhy // 管理员为什么不能删掉这个账号，空的是能删（只对管理员有值）

	Checkin     forum.CheckinState // 签到情况
	CanCheckin  bool               // 看自己的主页，今天还能签到
	GiftFrames  []forum.Frame      // 看自己的主页，到了等级、还没领的头像框
	TitleForm   bool               // 看自己的主页，能自己改头衔（到了等级，或者是管理员）
	TitleValue  string             // 头衔输入框里的值
	TitleErr    string             // 改头衔出错时的文案键
	Former      string             // 改名没多久的，写"原来叫什么"
	OldNames    []string           // 以前用过的名字，站长在版务卡里看
	NameErr     string             // 站长替他改名出错时的文案键
	NameValue   string             // 出错时填的新名字
	CoinsErr    string             // 管理员调星砂出错时的文案键
	CoinsAmount string             // 出错时数额框里的值
	CoinsNote   string             // 出错时原因框里的值

	Followed  bool        // 看的人关注了他
	Following int         // 他关注了几个人
	Followers int         // 他有几个粉丝
	People    []*ent.User // "关注"、"粉丝"名单（Tab 是 following、followers 时）
	Blocking  bool        // 看的人屏蔽了他
	CanBlock  bool        // 看的人能屏蔽他（登录了、不是自己、他不是版主和管理员；已经屏蔽了的总能取消）

	ModOf []*ent.Board // 他当版块版主的版块

	Badges     []forum.EarnedBadge // 拿到的勋章（资料卡上那一排和勋章标签）
	SiteBadges []forum.Badge       // 勋章标签：站长自己做的勋章
	Holders    map[string]int      // 勋章标签：每枚勋章有几个人拿到了
	Progress   map[string]int      // 勋章标签：要攒数量的勋章攒到了多少
}

// showMod 表示显示版务卡：管理员能改身份，或者版主、管理员能看处罚。
func (d UserData) showMod() bool {
	return d.CanRoles || d.showBan() || d.Unverified
}

// level 是主页主人的等级。
func (d UserData) level() forum.Level { return forum.UserLevel(d.Profile) }

// showBan 表示版务卡里有处罚这一块：能处罚这个人，或者他正在受罚。
func (d UserData) showBan() bool {
	return d.ShowBan && (d.CanBan || d.Ban != nil)
}

// coverClass 是个人主页封面条的颜色，和头像同色。
func coverClass(name string) string {
	return "profile-cover cv-" + strings.TrimPrefix(avatarClass(name), "av av-")
}

// roleOptions 是身份下拉框的选项。
func roleOptions() []user.Role { return forum.Roles }

func roleLabel(r user.Role) string { return "role." + string(r) }

// AdminData 是后台的首页。
type AdminData struct {
	Stats    forum.Stats
	Days     *forum.Statistics // 最近 30 天每天的数字，读不出来时是 nil
	Counting bool              // Days 还没数好，后台在数
	Latest   []*ent.Thread     // 最新的几个主题
	People   []*ent.User       // 最近注册的几个人
	Checks   []AdminCheck      // 运行状况
	Logs     []*ent.ModLog     // 最近的管理日志
	Gone     map[int]bool      // 日志说的人里账号已经没了的
	Welcome  bool              // 刚装好：顶部显示接下来可以做什么
	Orders   int               // 商城有几单等着处理
	Clock    time.Time         // 站点时区里现在的时间，横幅上说早上好还是晚上好
}

// BoardsData 是后台的"版块和分区"，新建版块的页面也用它。
type BoardsData struct {
	Boards    []*ent.Board
	Sections  []*ent.Section      // 所有分区，空的也有
	Section   SectionForm         // 没保存成的分区
	BoardMods map[int][]*ent.User // 每个版块的版块版主
	Form      BoardForm           // 新建版块的表单
	Errors    map[string]string
	Palette   []string
	Empty     map[int]bool // 什么都没有、能直接删的版块
	Gone      BoardGone    // 刚删掉了一个
}

// FrontData 是后台的"首页展示"。
type FrontData struct {
	Hero   HeroForm
	Topics TopicsForm
}

// HeroForm 是管理页"首屏插画"区块。Form 是表单里的值（当前设置，或者刚提交、没通过校验的值），
// Saved 是已经保存的设置，预览用。
type HeroForm struct {
	Form    forum.HeroArt
	Saved   forum.HeroArt
	Upload  bool              // 能不能上传图片
	MaxMB   int               // 单张图片的大小上限
	FileErr string            // 传图片出的错（已经翻译好）
	Errors  map[string]string // 字段名 → 文案键
}

// tone 是缪斯首屏的底色选的哪一种。
func (d HeroForm) tone() string {
	if d.Form.Follow {
		return "auto"
	}
	return "dark"
}

// BackupData 是管理页"备份"区块的数据。
type BackupData struct {
	backup.Status
	Token     string // 刚生成的迁移令牌，只在生成的那一次显示
	SiteURL   string // 这个站对外的地址，拼进迁移命令里
	MigrateOK bool   // 能不能用令牌迁移：要 HTTPS（本机地址除外）
	Live      bool   // 是轮询拿到的区块
	Ready     string // 刚确认完身份，可以下载的那一份
	Restore   string // 选了要退回到哪一份
	Run       RunWay
	Move      MoveStatus
	Conf      BackupConfData
}

// MoveStatus 是同步转移（不停机换服务器）的状态，显示在"备份"区块里。
type MoveStatus struct {
	Active      bool      // 有新服务器在同步（同步密钥有效）
	LastSeen    time.Time // 新服务器最近一次来拉数据
	Behind      int64     // 新站落后几条变更，-1 表示还不知道
	FrozenUntil time.Time // 冻结着写入时：没切完自动恢复的时间
	Moved       bool      // 已经搬走了
	MovedTo     string
}

// text 是新服务器正在同步时的一句话。
func (m MoveStatus) text(ctx context.Context) string {
	if !m.FrozenUntil.IsZero() {
		return i18n.T(ctx, "bak.sync_frozen", bakClock(ctx, m.FrozenUntil))
	}
	seen := "—"
	if !m.LastSeen.IsZero() {
		seen = inZone(ctx, m.LastSeen).Format("15:04:05")
	}
	if m.Behind < 0 {
		return i18n.T(ctx, "bak.sync_active", seen)
	}
	return i18n.T(ctx, "bak.sync_behind", seen, m.Behind)
}

// movedText 是已经搬走以后的一句话。
func (m MoveStatus) movedText(ctx context.Context) string {
	if m.MovedTo != "" {
		return i18n.T(ctx, "bak.sync_moved_to", m.MovedTo)
	}
	return i18n.T(ctx, "bak.sync_moved")
}

// syncCmd 是不停机搬家的命令。
func (d BackupData) syncCmd() string {
	return "sunkenstar sync " + d.SiteURL + " --token " + d.Token
}

// polling：正在备份或上传，新服务器正在拉取数据，或者正在读远端的列表，区块每秒刷新一次。
func (d BackupData) polling() bool {
	return d.Running || d.Exporting || (d.Remote != nil && d.Remote.Loading)
}

// keepText 是远端保留几份的说明，接在"每次备份完传一份到 …"后面。
func (d BackupData) keepText(ctx context.Context) string {
	if d.Remote.Keep > 0 {
		return i18n.T(ctx, "bak.remote_keep", d.Remote.Keep)
	}
	return i18n.T(ctx, "bak.remote_keep_all")
}

// imageProgress 是正在传图片时的一句话。
func (d BackupData) imageProgress(ctx context.Context) string {
	if d.Remote == nil || d.Remote.Progress == nil || !d.Remote.Progress.Planned {
		return i18n.T(ctx, "bak.img_checking")
	}
	p := d.Remote.Progress
	return i18n.T(ctx, "bak.img_uploading", strconv.Itoa(p.Uploaded), strconv.Itoa(p.New))
}

// lastImages 是上次传图片的结果，没有时返回 nil。
func (d BackupData) lastImages() *backup.ImageSync {
	if d.Remote.Last == nil {
		return nil
	}
	return d.Remote.Last.Images
}

// imagesText 是图片都传好了以后的一句话。
func (d BackupData) imagesText(ctx context.Context, im *backup.ImageSync) string {
	total, at := strconv.Itoa(im.Total-im.Bad), bakTime(ctx, d.Remote.Last.Finished)
	if im.Uploaded > 0 {
		return i18n.T(ctx, "bak.img_new", total, at, strconv.Itoa(im.Uploaded), backup.Size(im.Bytes))
	}
	return i18n.T(ctx, "bak.img_ok", total, at)
}

// justSynced：刚上传完（15 分钟内），显示一条结果。
func (d BackupData) justSynced() bool {
	l := d.Remote.Last
	return l != nil && l.Err == "" && time.Since(l.Finished) < 15*time.Minute
}

// justDone：刚备份完（15 分钟内），而且那个文件还在，显示一条结果。
func (d BackupData) justDone() bool {
	if d.Last == nil || d.Last.Err != "" || time.Since(d.Last.Finished) >= 15*time.Minute {
		return false
	}
	return slices.ContainsFunc(d.Files, func(f backup.File) bool { return f.Name == d.Last.File })
}

// migrateCmd 是新服务器上要运行的命令。
func (d BackupData) migrateCmd(docker bool) string {
	cmd := "sunkenstar restore " + d.SiteURL + " --token " + d.Token
	if docker {
		return "docker compose run --rm " + cmd
	}
	return cmd
}

// inZone 把 t 换成站点时区的时间，没设过站点时区就是服务器的。数据库里取出来的时间是 UTC，写成哪天、几点以前都要过一遍，
// 不然北京时间早上八点以前的事会写成前一天；也不能只用 Local，Docker 容器里服务器的时区一般就是 UTC。
func inZone(ctx context.Context, t time.Time) time.Time {
	if z := vipLook(ctx).Zone; z != nil {
		return t.In(z)
	}
	return t.Local()
}

// dayText 是哪一天："2026-12-31"，按站点时区。
func dayText(ctx context.Context, t time.Time) string { return inZone(ctx, t).Format(time.DateOnly) }

// bakTime 是哪一天几点："2026-12-31 15:04"，按站点时区。
func bakTime(ctx context.Context, t time.Time) string {
	return inZone(ctx, t).Format("2006-01-02 15:04")
}

// NiceDate 是写给人看的哪一天："2027年3月26日"，按站点时区。
func NiceDate(ctx context.Context, t time.Time) string {
	t = inZone(ctx, t)
	if i18n.Chinese(ctx) {
		return t.Format("2006年1月2日")
	}
	return t.Format("Jan 2, 2006")
}

// dateAttrs 是给脚本算"到哪一天"用的：现在是什么时候、按哪个时区写。
func dateAttrs(ctx context.Context, now time.Time) templ.Attributes {
	a := templ.Attributes{"data-now": strconv.FormatInt(now.UnixMilli(), 10)}
	if z := vipLook(ctx).Zone; z != nil {
		a["data-zone"] = z.String()
	}
	return a
}

func bakClock(ctx context.Context, t time.Time) string { return inZone(ctx, t).Format("15:04") }

// BackupReadyURL 是确认完身份以后回到后台，放着下载 name 的链接。
func BackupReadyURL(name string) string { return "/admin/backup?ready=" + url.QueryEscape(name) }

func bakURL(name string) string { return "/admin/backups/" + url.PathEscape(name) }

func bakDeleteURL(name string) string { return bakURL(name) + "/delete" }

// UpdateData 是管理页"系统与升级"区块的数据。
type UpdateData struct {
	update.Status
	DB     string
	Commit string
	Built  string

	Locked string // 在线升级的方式是用环境变量设的
	// BackupLocked：升级前备不备份是用环境变量设的
	BackupLocked string
	ModeErr      string // 没存成的原因
	ModeOK       bool   // 刚存好升级的方式

	Clicked string // 刚点了升级到这个版本，但是没有开始装
}

// held 是点了升级、又查了一次以后没有装的原因：最新的跨了大版本，或者点的那个撤下来了。别的原因页面上另外有写，返回空的。
func (d UpdateData) held(ctx context.Context) (title, hint string) {
	if d.Clicked == "" || d.Latest == nil || !d.Enabled {
		return "", ""
	}
	latest := update.Canon(d.Latest.Version)
	switch {
	case update.Newer(d.Clicked, latest) && d.Available:
		return i18n.T(ctx, "upd.pulled", d.Clicked), i18n.T(ctx, "upd.pulled_other", latest)
	case update.Newer(d.Clicked, latest):
		return i18n.T(ctx, "upd.pulled", d.Clicked), ""
	case d.Available && d.CanApply && !update.SameMajor(d.Clicked, latest):
		return i18n.T(ctx, "upd.major", latest), i18n.T(ctx, "upd.major_hint", d.Clicked)
	}
	return "", ""
}

// polling：升级进行中，区块每秒刷新一次。
func (d UpdateData) polling() bool { return d.Progress.Running() }

// lastIs 判断最近一次升级记录的状态，而且是"从当前版本出发"（fromCurrent）或"升级到当前版本"的那条。
func (d UpdateData) lastIs(status string, fromCurrent bool) bool {
	if d.Last == nil || d.Last.Status != status {
		return false
	}
	if fromCurrent {
		return update.Canon(d.Last.From) == d.Current
	}
	return update.Canon(d.Last.To) == d.Current
}

// justUpgraded：刚升级完成（15 分钟内），显示一条成功提示。
func (d UpdateData) justUpgraded() bool {
	return d.lastIs(update.StatusDone, false) && time.Since(d.Last.Finished) < 15*time.Minute
}

// rolledBack：上次升级的新版本没能启动，已经换回了当前版本。
func (d UpdateData) rolledBack() bool {
	return d.lastIs(update.StatusRolledBack, true) && !d.Last.Manual
}

// wentBack：有人用命令行换回了当前版本（容器里的 upgrade --back）。
func (d UpdateData) wentBack() bool {
	return d.lastIs(update.StatusRolledBack, true) && d.Last.Manual
}

// inContainer：在容器里跑，新版本放在数据目录里。
func (d UpdateData) inContainer() bool { return d.Image != "" }

// waitingRestart：命令行装好了新版本，还没重启。
func (d UpdateData) waitingRestart() bool {
	return d.lastIs(update.StatusPending, true) && !d.Progress.Running()
}

// lastDone：显示"上次升级"那一行。
func (d UpdateData) lastDone() bool { return d.Last != nil && d.Last.Status == update.StatusDone }

func updPhase(ctx context.Context, p update.Progress) string {
	if p.Phase == update.PhaseDownloading {
		return i18n.T(ctx, "update.phase.downloading", p.Percent())
	}
	if p.Phase == update.PhaseBackingUp && p.Done > 0 {
		return i18n.T(ctx, "update.phase.backup_size", backup.Size(p.Done))
	}
	return i18n.T(ctx, "update.phase."+string(p.Phase))
}

// now 是最上面那句：是不是最新的，什么时候查的。
func (d UpdateData) now(ctx context.Context) deskNow {
	when := ""
	if !d.CheckedAt.IsZero() {
		when = i18n.T(ctx, "upd.checked", i18n.RelTime(ctx, d.CheckedAt))
	}
	switch {
	case d.waitingRestart():
		return deskNow{"clock", "blue", i18n.T(ctx, "upd.waiting_restart", d.Last.To), when}
	case !d.Enabled:
		return deskNow{"minus", "gray", i18n.T(ctx, "upd.now_off"), i18n.T(ctx, d.Disabled)}
	case d.CheckedAt.IsZero():
		return deskNow{"up", "gray", i18n.T(ctx, "upd.never"), i18n.T(ctx, "upd.never_text")}
	case d.Available:
		return deskNow{"up", "blue", i18n.T(ctx, "upd.found", d.Latest.Version), when}
	case d.CheckErr != "":
		return deskNow{"up", "gray", i18n.T(ctx, "upd.unknown"), when}
	}
	return deskNow{"ok", "ok", i18n.T(ctx, "upd.latest"), when}
}

// backupAt 是升级前的备份放在哪，没备份的空着。
func (d UpdateData) backupAt(ctx context.Context) string {
	if d.Last == nil || d.Last.Backup == "" {
		return ""
	}
	return i18n.T(ctx, "upd.backup_at", d.Last.Backup)
}

// lockedAll 是用环境变量设的几项：两样都改不了时一起写出来，只有备份那样改不了的写在框下面。
func (d UpdateData) lockedAll() string {
	if d.BackupLocked != "" {
		return LockedList([]string{d.Locked, d.BackupLocked})
	}
	return d.Locked
}

// applyHint 是升级按钮上面的说明：会不会先备份。
func (d UpdateData) applyHint() string {
	if d.NoBackup {
		return "upd.apply_hint_nobackup"
	}
	return "upd.apply_hint"
}

// updMeter：下载阶段按下载进度，之后的阶段进度条是满的。
func updMeter(p update.Progress) string {
	if p.Phase == update.PhaseDownloading {
		return meterClass(p.Percent(), 100)
	}
	return meterClass(1, 1)
}

func updBlock(ctx context.Context, d UpdateData) string {
	if d.BlockArg != "" {
		return i18n.T(ctx, d.Block, d.BlockArg)
	}
	return i18n.T(ctx, d.Block)
}

// buildDate 把编译时间（GoReleaser 写的是 RFC 3339）显示成日期。
// heroImageHint 是首屏插画"图片地址"的说明：不能上传时提示可以用图床。
func heroImageHint(ctx context.Context, upload bool) string {
	if upload {
		return i18n.T(ctx, "hero.image_hint")
	}
	return i18n.T(ctx, "hero.image_hint_noup")
}

// heroImageErr 是"图片地址"下面的错误。没开上传时表单里没有选文件的地方，硬传文件的错误也显示在这里。
func heroImageErr(ctx context.Context, d HeroForm) string {
	if !d.Upload && d.FileErr != "" {
		return d.FileErr
	}
	return errText(ctx, d.Errors, "image")
}

func buildDate(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format("2006-01-02")
	}
	return s
}

func updDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

// notesHTML 渲染更新日志。清单是签过名的，而且 Markdown 渲染本来就不输出原始 HTML。
func notesHTML(src string) string {
	out, err := markdown.Render(src)
	if err != nil {
		return ""
	}
	return out
}

// BoardForm 是新建版块表单的值。
type BoardForm struct {
	Slug, Name, Description, Color string
	Icon                           string // 图标，空着是自动配
	Position                       int
	Section                        int // 分区，0 是没有
	Anonymous                      bool
	Help                           bool
	ReplyToView                    bool // 能用"回复可见"
	Trade                          bool // 交易版块

	View, Thread, Reply string // 谁能看、谁能发主题、谁能回帖
	MinLevel, MinDays   int    // "达到门槛的人"的门槛

	Hours string          // 发言时段：forum.HoursModes 里的一个
	Week  forum.WeekInput // 有自己的时段时填的
}

// ---- 链接 ----

func threadURL(id int) string { return "/t/" + strconv.Itoa(id) }

func threadPageURL(id, page int) string {
	if page <= 1 {
		return threadURL(id)
	}
	return fmt.Sprintf("/t/%d?page=%d", id, page)
}

func floorURL(threadID, floor int) string {
	return threadPageURL(threadID, forum.PageOfFloor(floor)) + "#f" + strconv.Itoa(floor)
}

func boardURL(slug string) string    { return "/b/" + slug }
func userURL(name string) string     { return "/u/" + url.PathEscape(name) }
func replyURL(id int) string         { return fmt.Sprintf("/t/%d/reply", id) }
func reactURL(postID int) string     { return fmt.Sprintf("/p/%d/react", postID) }
func editURL(postID int) string      { return fmt.Sprintf("/p/%d/edit", postID) }
func deleteURL(postID int) string    { return fmt.Sprintf("/p/%d/delete", postID) }
func restoreURL(postID int) string   { return fmt.Sprintf("/p/%d/restore", postID) }
func modURL(threadID int) string     { return fmt.Sprintf("/t/%d/mod", threadID) }
func roleURL(name string) string     { return userURL(name) + "/role" }
func titleURL(name string) string    { return userURL(name) + "/title" }
func restrictURL(name string) string { return userURL(name) + "/restrict" }
func liftURL(name string) string     { return userURL(name) + "/unrestrict" }
func reportURL(postID int) string    { return fmt.Sprintf("/p/%d/report", postID) }
func dismissURL(postID int) string   { return fmt.Sprintf("/admin/reports/%d/dismiss", postID) }
func loginURL(next string) string    { return "/login?next=" + url.QueryEscape(next) }
func registerURL(next string) string { return "/register?next=" + url.QueryEscape(next) }

func resetURL(token string) string     { return "/reset/" + url.PathEscape(token) }
func resetLinkURL(name string) string  { return userURL(name) + "/reset-link" }
func verifyUserURL(name string) string { return userURL(name) + "/verify" }
func verifyURL(token string) string    { return "/verify/" + url.PathEscape(token) }

// forgotURL 是找回密码页，带上登录页已经填的用户名或邮箱。
func forgotURL(login string) string {
	if login = strings.TrimSpace(login); login != "" {
		return "/forgot?login=" + url.QueryEscape(login)
	}
	return "/forgot"
}

func langURL(code, next string) string {
	return "/lang/" + code + "?next=" + url.QueryEscape(next)
}

func prefURL(kind, value, next string) string {
	return "/" + kind + "/" + value + "?next=" + url.QueryEscape(next)
}

func newThreadURL(b *ent.Board) string {
	if b == nil {
		return "/new"
	}
	return "/new?board=" + url.QueryEscape(b.Slug)
}

// listURL 生成主题列表的地址；默认值（热门、第 1 页）不写进地址，保持链接干净。
func listURL(base string, s forum.Sort, page int) string { return listURLTag(base, 0, s, page) }

// listURLTag 是 listURL，只看一个版块标签（0 是全部）。
func listURLTag(base string, tag int, s forum.Sort, page int) string {
	q := url.Values{}
	if tag > 0 {
		q.Set("tag", strconv.Itoa(tag))
	}
	if s != forum.SortHot {
		q.Set("sort", string(s))
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}

// ---- 显示 ----

// floorLabel 返回楼层称呼：楼主、沙发、板凳、地板，之后是"N 楼"。
func floorLabel(ctx context.Context, n int) string {
	if n >= 1 && n <= 4 {
		return i18n.T(ctx, "floor."+strconv.Itoa(n))
	}
	return i18n.T(ctx, "floor.n", n)
}

func floorClass(n int) string {
	if n <= 4 {
		return "floor floor-special"
	}
	return "floor"
}

// avatarClass 根据用户名选一个固定颜色，同一个人永远是同一个颜色。
func avatarClass(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(name)))
	return "av av-" + strconv.Itoa(int(h.Sum32()%8))
}

// initial 是头像里显示的字：用户名的第一个字（字母转大写）。
func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(name)
	if r == utf8.RuneError {
		return "?"
	}
	return string(unicode.ToUpper(r))
}

func colorClass(c string) string {
	if !slices.Contains(forum.Palette, c) {
		c = "ink"
	}
	return "c-" + c
}

// boardVar 让元素拿到版块颜色（CSS 变量 --bc），用于标签、色条。
// boardColor 是帖子所在版块的颜色，没加载版块时用墨色。
func boardColor(t *ent.Thread) string {
	if t.Edges.Board == nil {
		return "ink"
	}
	return t.Edges.Board.Color
}

func boardVar(c string) string {
	if !slices.Contains(forum.Palette, c) {
		c = "ink"
	}
	return "bc-" + c
}

// stageEN 是阶段的英文大写，用在站标下面的小字。
func stageEN(s Stage) string { return strings.ToUpper(string(s)) }

// isEN 判断当前是不是英文界面。英文界面不再重复显示英文小标签。
func isEN(ctx context.Context) bool { return i18n.Lang(ctx) == i18n.EN }

func dotClass(c string) string {
	if !slices.Contains(forum.Palette, c) {
		c = "ink"
	}
	return "dot bg-" + c
}

func roleKey(u *ent.User) string {
	switch {
	case u.Bot:
		return "role.bot"
	case u.Role == user.RoleAdmin:
		return "role.admin"
	case u.Role == user.RoleModerator:
		return "role.moderator"
	case u.ModBoards != "":
		return "role.board_mod"
	}
	return ""
}

// boardModAlso 是后台版主名单里名字后面的小字：他还管几个别的版块。
func boardModAlso(ctx context.Context, u *ent.User, boardID int) string {
	n := 0
	for _, id := range forum.ModBoardIDs(u) {
		if id != boardID {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return i18n.T(ctx, "boardmod.also", n)
}

// boardModOnly 表示只是版块版主（不是全站版主、管理员）：身份标记换一种颜色。
func boardModOnly(u *ent.User) bool { return u.Role == user.RoleMember && u.ModBoards != "" }

// boardRoleKey 是帖子页上楼层作者的身份标记：版块版主只在自己管的版块里标"本版版主"，在别的版块里和普通成员一样。
func boardRoleKey(u *ent.User, boardID int) string {
	if !boardModOnly(u) {
		return roleKey(u)
	}
	if forum.CanModerateBoard(u, boardID) {
		return "role.board_mod_here"
	}
	return ""
}

func itoa(n int) string { return strconv.Itoa(n) }

// fmtNum 把大数字缩短：中文 1.2万，英文 1.2k。
func fmtNum(ctx context.Context, n int) string {
	if i18n.Chinese(ctx) {
		if n >= 10000 {
			wan := "万"
			if i18n.Lang(ctx) == i18n.TW {
				wan = "萬"
			}
			return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/10000), ".0") + wan
		}
		return strconv.Itoa(n)
	}
	if n >= 1000 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1000), ".0") + "k"
	}
	return strconv.Itoa(n)
}

// fmtExact 写完整的数，三位一个逗号：12,345。
func fmtExact(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func isoTime(t time.Time) string  { return t.UTC().Format(time.RFC3339) }
func fullTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

func errText(ctx context.Context, errs map[string]string, field string) string {
	if k, ok := errs[field]; ok {
		return i18n.T(ctx, k)
	}
	return ""
}

func threadCountClass(t *ent.Thread) string {
	switch {
	case t.ReplyCount == 0:
		return "t-count zero"
	case isHot(t):
		return "t-count hot"
	}
	return "t-count"
}

// isHot 判断主题算不算"热"：回复或回应够多。
func isHot(t *ent.Thread) bool { return t.ReplyCount >= 10 || t.ReactionCount >= 15 }

// stateName 是主题的状态，拼样式类 st-… 和 i18n 键用：锁定、置顶、热议、等回复、讨论中。
func stateName(t *ent.Thread) string {
	switch {
	case t.Locked:
		return "locked"
	case t.Pinned:
		return "pinned"
	case isHot(t):
		return "hot"
	case t.ReplyCount == 0:
		return "new"
	}
	return "active"
}

// nanoBox 是纳米卡片标签后面的小字：热议的写 HOT，一天之内发的、还没人回的写 NEW。
// 放久了没人回的不写：新开的站到处都是 NEW，就等于没写。
func nanoBox(t *ent.Thread) string {
	switch stateName(t) {
	case "hot":
		return "HOT"
	case "new":
		if time.Since(t.CreatedAt) < 24*time.Hour {
			return "NEW"
		}
	}
	return ""
}

// nanoOrb 是没有封面的帖子配哪一种星球，样子在 skin-nano.css 里。
func nanoOrb(id int) string { return "orb-" + strconv.Itoa(id%5) }

// meterClass 把数量换成进度条的档位（lv-0 到 lv-10），满格是 full。
// 页面的 CSP 不允许行内样式，所以宽度用档位类而不是 style 属性。
func meterClass(n, full int) string {
	if full <= 0 || n <= 0 {
		return "meter lv-0"
	}
	step := (n*10 + full - 1) / full
	return "meter lv-" + strconv.Itoa(min(step, 10))
}

// replies 是回复数（楼层数减去每个主题的首楼）。
func replies(st *forum.Stats) int { return max(st.Posts-st.Threads, 0) }

// brandSplit 把站名切成前后两段，缪斯风格里后一段用强调色：
// 有空格按最后一个空格切，驼峰按最后一个大写字母切（SunkenStar → Sunken + Star），否则对半切（沉星 → 沉 + 星）。
func brandSplit(name string) (head, tail string) {
	n := strings.TrimSpace(name)
	if i := strings.LastIndex(n, " "); i > 0 {
		return n[:i], n[i:]
	}
	r := []rune(n)
	for i := len(r) - 1; i > 0; i-- {
		if unicode.IsUpper(r[i]) && unicode.IsLower(r[i-1]) {
			return string(r[:i]), string(r[i:])
		}
	}
	return string(r[:len(r)/2]), string(r[len(r)/2:])
}

func brandHead(name string) string { h, _ := brandSplit(name); return h }
func brandTail(name string) string { _, t := brandSplit(name); return t }

// clockText 是状态栏上的时间，JS 接手后每秒更新。
func clockText() string { return time.Now().UTC().Format("2006/01/02 15:04:05") }

// tickerThreads 是跑马灯里滚动的主题，最多 8 个。
func (d ListData) tickerThreads() []*ent.Thread { return d.Threads[:min(len(d.Threads), 8)] }

// navKey 判断当前页对应顶部导航的哪一项。
func navKey(p Page) string {
	switch {
	case p.Path == "/" || strings.HasPrefix(p.Path, "/?") && !strings.Contains(p.Path, "sort="):
		return "home"
	case strings.HasPrefix(p.Path, "/?") && strings.Contains(p.Path, "sort=active"):
		return "active"
	case strings.HasPrefix(p.Path, "/?") && strings.Contains(p.Path, "sort=new"):
		return "new"
	case p.Path == "/top" || strings.HasPrefix(p.Path, "/top?"):
		return "top"
	case p.Path == "/pics" || strings.HasPrefix(p.Path, "/pics?"):
		return "pics"
	case p.Path == "/shop" || strings.HasPrefix(p.Path, "/shop/") || strings.HasPrefix(p.Path, "/shop?"):
		return "shop"
	case p.Path == "/vip" || strings.HasPrefix(p.Path, "/vip?"):
		return "vip"
	case strings.HasPrefix(p.Path, "/admin/reports"), strings.HasPrefix(p.Path, "/admin/bans"), strings.HasPrefix(p.Path, "/admin/log"):
		return "mod"
	case strings.HasPrefix(p.Path, "/admin"):
		return "admin"
	}
	return ""
}

// skinEN 是风格选项下面的英文小字。
func skinEN(s string) string {
	switch s {
	case "muse":
		return "HUD"
	case "nano":
		return "ORBIT"
	case "tide":
		return "FORUM"
	}
	return "READER"
}

// depthLevel 是潮汐风格里帖子"沉"到的深度：按最后一次有人回（没人回时按发帖）到现在多久，
// 0 水面（3 小时内）、1 浅水（一天内）、2 中层（一周内）、3 深水（一个月内）、4 沉底。
func depthLevel(t *ent.Thread, now time.Time) int {
	last := forum.LastReplyAt(t)
	if last.IsZero() {
		last = t.CreatedAt
	}
	switch age := now.Sub(last); {
	case age < 3*time.Hour:
		return 0
	case age < 24*time.Hour:
		return 1
	case age < 7*24*time.Hour:
		return 2
	case age < 30*24*time.Hour:
		return 3
	}
	return 4
}

func depthClass(t *ent.Thread) string { return "depth-" + strconv.Itoa(depthLevel(t, time.Now())) }

func depthTip(ctx context.Context, t *ent.Thread) string {
	return i18n.T(ctx, "tide.depth."+strconv.Itoa(depthLevel(t, time.Now())))
}

// RulerMarks 是楼层深度尺上最多标几个楼主发言的点。
const RulerMarks = 60

// rulerSteps 是深度尺分几格：位置只能用类名给（CSP 不让写行内样式），0 到 rulerSteps 每格一个类。
const rulerSteps = 20

// lastFloor 是现在最深的一层（1 楼加上回复数）。
func (d ThreadData) lastFloor() int { return d.Thread.ReplyCount + 1 }

// rulerStep 是第 floor 层在深度尺上的格子：1 楼在最上面（0），最新一层在最下面（rulerSteps）。
func rulerStep(floor, last int) int {
	if last <= 1 || floor <= 1 {
		return 0
	}
	if floor >= last {
		return rulerSteps
	}
	return int(math.Round(float64(floor-1) / float64(last-1) * rulerSteps))
}

// pageFloors 是这一页从第几层到第几层。
func (d ThreadData) pageFloors() (from, to int) {
	if d.Only != nil && len(d.Posts) > 0 {
		return d.Posts[0].Floor, d.Posts[len(d.Posts)-1].Floor
	}
	from = (d.Page-1)*forum.PostsPerPage + 1
	to = min(d.Page*forum.PostsPerPage, d.lastFloor())
	return from, max(from, to)
}

// rulerOPClass 是深度尺上一个楼主发言点的类名。
func (d ThreadData) rulerOPClass(floor int) string {
	return "rl-op at-" + strconv.Itoa(rulerStep(floor, d.lastFloor()))
}

// rulerHereClass 是深度尺上"这一页"那一段的类名：从哪一格到哪一格。
func (d ThreadData) rulerHereClass() string {
	from, to := d.pageFloors()
	last := d.lastFloor()
	return "rl-here at-" + strconv.Itoa(rulerStep(from, last)) + " to-" + strconv.Itoa(rulerStep(to, last))
}

func (d ThreadData) rulerHereTip(ctx context.Context) string {
	from, to := d.pageFloors()
	return i18n.T(ctx, "tide.ruler_here_tip", from, to)
}

// bumpDays 是潮汐风格里多少天没人回就在回复框上面提示"回复会把它捞上来"。
const bumpDays = 30

// sunkDays 是这个帖子多少天没人回了（按最后一次回复，没人回时按发帖）。
func sunkDays(t *ent.Thread, now time.Time) int {
	last := forum.LastReplyAt(t)
	if last.IsZero() {
		last = t.CreatedAt
	}
	return int(now.Sub(last) / (24 * time.Hour))
}

// bumpNotice 是回复框上面的捞帖提示，不到 bumpDays 天时为空。
func (d ThreadData) bumpNotice(ctx context.Context) string {
	if n := sunkDays(d.Thread, time.Now()); n >= bumpDays {
		return i18n.T(ctx, "tide.bump", n)
	}
	return ""
}

// sortEN 是节标题副标题里排序方式的英文。
func sortEN(s forum.Sort) string {
	switch s {
	case forum.SortActive:
		return "LATEST REPLIES"
	case forum.SortNew:
		return "NEW THREADS"
	case forum.SortFeatured:
		return "FEATURED THREADS"
	case forum.SortFollow:
		return "FOLLOWING"
	case forum.SortHelp:
		return "HELP WANTED"
	case forum.SortSolved:
		return "SOLVED"
	}
	return "TRENDING THREADS"
}

// showTotal 表示节标题上写全站（版块）一共多少主题："精华""关注""求助"只是其中一部分，写总数会让人误会。
func (d ListData) showTotal() bool {
	return d.Sort != forum.SortFeatured && d.Sort != forum.SortFollow && d.tab() != forum.SortHelp
}

// threadTotal 是当前列表一共有多少主题：版块页用版块的数，首页用全站的数。
func (d ListData) threadTotal() int {
	switch {
	case d.Board != nil:
		return d.Board.ThreadCount
	case d.Stats != nil:
		return d.Stats.Threads
	}
	return len(d.Threads)
}

// secNum 是节标题上的编号：01、02……
func secNum(n int) string { return fmt.Sprintf("%02d", n) }

func authorName(u *ent.User) string {
	if u == nil {
		return "?"
	}
	return u.Username
}

func joinedText(ctx context.Context, t time.Time) string {
	return i18n.T(ctx, "user.joined", dayText(ctx, t))
}

func boardOf(t *ent.Thread) *ent.Board { return t.Edges.Board }

// ---- 翻页 ----

func listPrev(d ListData) string {
	if d.Page <= 1 {
		return ""
	}
	return d.url(d.Sort, d.Page-1)
}

func listNext(d ListData) string {
	if !d.HasMore {
		return ""
	}
	return d.url(d.Sort, d.Page+1)
}

func threadPrev(d ThreadData) string {
	if d.Page <= 1 {
		return ""
	}
	return d.pageURL(d.Page - 1)
}

func threadNext(d ThreadData) string {
	if d.Page >= d.Pages {
		return ""
	}
	return d.pageURL(d.Page + 1)
}

func userPrev(d UserData) string {
	if d.Page <= 1 {
		return ""
	}
	return userPageURL(d, d.Page-1)
}

func userNext(d UserData) string {
	if !d.HasMore {
		return ""
	}
	return userPageURL(d, d.Page+1)
}

// userPageURL 是个人主页某个标签的第几页。
func userPageURL(d UserData, page int) string {
	if d.repliesTab() || d.bookmarksTab() || d.peopleTab() {
		return fmt.Sprintf("%s?tab=%s&page=%d", userURL(d.Profile.Username), d.Tab, page)
	}
	return fmt.Sprintf("%s?page=%d", userURL(d.Profile.Username), page)
}

// repliesTab 表示个人主页正在看"回复"标签。
func (d UserData) repliesTab() bool { return d.Tab == "replies" }

// picsTab 表示个人主页正在看"星图"标签。
func (d UserData) picsTab() bool { return d.Tab == "pics" }

// levelsTab 表示个人主页正在看"等级"标签；threadsTab 是默认的"主题"标签。
func (d UserData) levelsTab() bool  { return d.Tab == "levels" }
func (d UserData) threadsTab() bool { return d.Tab == "" }

// levelNums 是 1 到满级，等级表一级一格。
func levelNums() []int {
	ns := make([]int, forum.MaxLevel)
	for i := range ns {
		ns[i] = i + 1
	}
	return ns
}

// howCheckin 说签到能得多少经验。站长把签到的经验关掉了就是空的。
func howCheckin(ctx context.Context, pts forum.Points) string {
	switch {
	case pts.ExpCheckin == 0 && pts.ExpStreak == 0:
		return ""
	case pts.ExpStreak == 0:
		return i18n.T(ctx, "levels.how_once", pts.ExpCheckin)
	}
	return i18n.T(ctx, "levels.how_checkin", pts.ExpCheckin, pts.ExpStreak)
}

// levelPerks 是到了第 n 级能多做什么：设头衔、买或者领头像框。
func levelPerks(ctx context.Context, n int) []string {
	var out []string
	if n == forum.TitleMinLevel {
		out = append(out, i18n.T(ctx, "levels.perk_title"))
	}
	for _, f := range forum.Frames {
		switch {
		case f.MinLevel != n:
		case f.LevelGift():
			out = append(out, i18n.T(ctx, "levels.perk_gift", frameName(ctx, f.Key)))
		default:
			out = append(out, i18n.T(ctx, "levels.perk_frame", frameName(ctx, f.Key)))
		}
	}
	return out
}

// checkinOK 是签到成功的那句。后台能设成签到不给经验，这时不写"经验 +0"。
func checkinOK(ctx context.Context, r forum.CheckinResult) string {
	if r.Exp == 0 {
		return i18n.T(ctx, "checkin.ok_plain")
	}
	return i18n.T(ctx, "checkin.ok", r.Exp)
}

// levelGift 是刚升到第 n 级时送的头像框的名字，没有送的返回空。
func levelGift(ctx context.Context, n int) string {
	for _, f := range forum.Frames {
		if f.LevelGift() && f.MinLevel == n {
			return frameName(ctx, f.Key)
		}
	}
	return ""
}

// levelCellClass 是等级表里一格的 class：已经到过的、现在这一级、还没到的。
func (d UserData) levelCellClass(n int) string {
	switch cur := d.level().N; {
	case n == cur:
		return "lv-cell lv-now"
	case n < cur:
		return "lv-cell lv-past"
	}
	return "lv-cell lv-ahead"
}

// replyBoard 和 replyThreadTitle 取一条回复所在的版块和主题标题（查询时带上了）。
func replyBoard(p *ent.Post) *ent.Board {
	if p.Edges.Thread == nil {
		return nil
	}
	return p.Edges.Thread.Edges.Board
}

func replyThreadTitle(p *ent.Post) string {
	if p.Edges.Thread == nil {
		return ""
	}
	return p.Edges.Thread.Title
}

// replyExcerpt 是个人主页上一条回复的摘要：不带被引用的原文，图片、代码块显示成标记。
// 整层只有引用时退回到渲染后的纯文字。
func replyExcerpt(ctx context.Context, p *ent.Post) string {
	if s := forum.Excerpt(forum.ShowRolls(p.Body, p.BodyHTML), quoteLabels(ctx)); s != "" {
		return s
	}
	s := forum.PlainText(p.BodyHTML)
	if utf8.RuneCountInString(s) <= 120 {
		return s
	}
	return string([]rune(s)[:120]) + "…"
}

// FloorURL 返回某层楼的地址（带页码和锚点），给 web 包跳转用。
func FloorURL(threadID, floor int) string { return floorURL(threadID, floor) }

// ThreadPageURL 是主题第 page 页的地址（给 web 包重定向用）。
func ThreadPageURL(threadID, page int) string { return threadPageURL(threadID, page) }

// ThreadURL 是主题的地址。
func ThreadURL(id int) string { return threadURL(id) }

// AuthorName 是主题 t 里的用户 u 显示的名字：匿名主题里是代号，注销了的是"已注销用户"。
func AuthorName(ctx context.Context, t *ent.Thread, u *ent.User) string { return who(ctx, t, u).Name }

// UserURL 是个人主页的地址。
func UserURL(name string) string { return userURL(name) }

// lockHintFor 是一项设置下面的提示：由环境变量或命令行参数定下时说明在哪里改，否则是 hint。
func lockHintFor(ctx context.Context, locked map[string]string, name, hint string) string {
	if key := locked[name]; strings.HasPrefix(key, "--") {
		return i18n.T(ctx, "setup.locked_flag", key)
	} else if key != "" {
		return i18n.T(ctx, "setup.locked", key)
	}
	return hint
}

// levelName 是第 n 级的名字。
func levelName(ctx context.Context, n int) string { return i18n.T(ctx, "level."+strconv.Itoa(n)) }

// levelClass 是等级标记的 class，6 档颜色。
func levelClass(l forum.Level) string { return "lv lv-t" + strconv.Itoa(l.Tier()) }

// levelTip 是等级标记的悬停提示：Lv6 流星 · 820 经验。
func levelTip(ctx context.Context, u *ent.User) string {
	l := forum.UserLevel(u)
	return i18n.T(ctx, "level.tip", l.N, levelName(ctx, l.N), l.Exp)
}

// levelExpText 是主页上的经验：820 / 1,200，满级时只有经验。写完整的数：写成"1.2万 / 1.3万"的话，攒几天都看不出变化。
func levelExpText(ctx context.Context, l forum.Level) string {
	if l.Max() {
		return i18n.T(ctx, "level.exp_max", fmtExact(l.Exp))
	}
	return i18n.T(ctx, "level.exp", fmtExact(l.Exp), fmtExact(l.Next))
}

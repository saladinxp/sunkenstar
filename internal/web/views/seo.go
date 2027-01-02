package views

import (
	"context"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// 给搜索引擎和分享用的东西：规范地址、描述、分享卡片（Open Graph）、结构化数据（JSON-LD）、订阅的自动发现。
// 页面上看不见，都在 <head> 里（结构化数据在正文末尾）。

// FeedLink 是一个 Atom 订阅。
type FeedLink struct {
	URL   string // 站内路径
	Title string // 订阅的名字（阅读器里显示）
	Label string // 页脚链接的文字
}

// Share 是分享卡片里除了标题、描述以外的东西。
type Share struct {
	Image     string    // 配图：站内路径或 https 地址，空表示没有
	Article   bool      // 是一篇帖子（og:type 用 article），否则是 website
	Published time.Time // 帖子发表的时间
}

// Abs 把站内路径变成绝对地址；已经是 http(s) 地址的原样返回，别的（相对路径、别的协议）返回空。
func (p Page) Abs(path string) string {
	switch {
	case strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//"):
		return p.Origin + path
	case strings.HasPrefix(path, "https://"), strings.HasPrefix(path, "http://"):
		return path
	}
	return ""
}

// metaDesc 是 <meta name="description">：页面自己的描述，没有时用站点介绍。
func (p Page) metaDesc(ctx context.Context) string {
	if p.Desc != "" {
		return p.Desc
	}
	return p.desc(ctx)
}

// shareTitle 是分享卡片的标题：页面标题，首页是站名。
func (p Page) shareTitle() string {
	if p.Title != "" {
		return p.Title
	}
	return p.SiteName
}

func (p Page) shareType() string {
	if p.Share.Article {
		return "article"
	}
	return "website"
}

func (p Page) twitterCard() string {
	if p.Share.Image != "" && p.Abs(p.Share.Image) != "" {
		return "summary_large_image"
	}
	return "summary"
}

// footFeed 是页脚的订阅链接：这一页最相关的那个订阅。
func (p Page) footFeed() *FeedLink {
	if len(p.Feeds) == 0 {
		return nil
	}
	return &p.Feeds[0]
}

// SiteFeed 是全站最新主题的订阅。
func SiteFeed(ctx context.Context, site string) FeedLink {
	return FeedLink{URL: "/feed.xml", Title: i18n.T(ctx, "feed.site", site), Label: i18n.T(ctx, "feed.label_site")}
}

// BoardFeed 是一个版块最新主题的订阅。
func BoardFeed(ctx context.Context, site string, b *ent.Board) FeedLink {
	return FeedLink{URL: "/b/" + b.Slug + "/feed.xml", Title: i18n.T(ctx, "feed.board", b.Name, site), Label: i18n.T(ctx, "feed.label_board")}
}

// ThreadFeed 是一个主题最新回复的订阅。
func ThreadFeed(ctx context.Context, t *ent.Thread) FeedLink {
	return FeedLink{URL: threadURL(t.ID) + "/feed.xml", Title: i18n.T(ctx, "feed.thread", t.Title), Label: i18n.T(ctx, "feed.label_thread")}
}

// Excerpt 从渲染好的楼层 HTML 里取开头一段纯文字（最多 n 个字），截掉了加"…"。播放器上写的网站名不算，只有视频时才用它。
func Excerpt(bodyHTML string, n int) string {
	s := forum.PlainText(dropVideos(bodyHTML))
	if s == "" {
		s = forum.PlainText(bodyHTML)
	}
	r := []rune(s)
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

var imgSrcRe = regexp.MustCompile(`<img\s([^>]*)>`)
var srcAttrRe = regexp.MustCompile(`\ssrc="([^"]+)"`)

// FirstImage 是楼层里第一张普通图片（帖子里贴的图，不是表情、贴纸、视频封面）的地址，没有时返回空。
// 渲染出来的 HTML 里只有表情这些带 class，普通图片没有。剧透里的图片不算：分享卡片上点不开。图片审查盖住的也不算。
func FirstImage(ctx context.Context, bodyHTML string) string {
	bodyHTML = markdown.HideSpoilers(bodyHTML)
	for _, m := range imgSrcRe.FindAllStringSubmatch(bodyHTML, 8) {
		attrs := " " + m[1]
		if strings.Contains(attrs, ` class="`) {
			continue
		}
		if s := srcAttrRe.FindStringSubmatch(attrs); s != nil {
			if src := html.UnescapeString(s[1]); veilOf(ctx, src) == nil {
				return src
			}
		}
	}
	return ""
}

var relURLRe = regexp.MustCompile(`\s(?:href|src|poster)="/(?:[^/"][^"]*)?"`)

// AbsHTML 把渲染好的 HTML 里的站内地址（href、src 以 / 开头的）换成绝对地址：订阅阅读器不在本站打开。
func AbsHTML(h, origin string) string {
	return relURLRe.ReplaceAllStringFunc(h, func(m string) string {
		i := strings.IndexByte(m, '"')
		return m[:i+1] + origin + m[i+1:]
	})
}

// ---- 结构化数据（JSON-LD，schema.org） ----

type ld = map[string]any

// jsonLD 是一段 <script type="application/ld+json">。内容是数据，不会执行，CSP 不拦；
// json 编码会把 < > & 转义，正文里写 </script> 也跳不出去。
func jsonLD(v any) templ.Component {
	return templ.JSONScript("", v).WithType("application/ld+json")
}

// siteLD 是首页的结构化数据：网站名和站内搜索。
func siteLD(ctx context.Context, p Page) templ.Component {
	return jsonLD(ld{
		"@context":    "https://schema.org",
		"@type":       "WebSite",
		"name":        p.SiteName,
		"url":         p.Abs("/"),
		"description": p.desc(ctx),
		"potentialAction": ld{
			"@type":       "SearchAction",
			"target":      ld{"@type": "EntryPoint", "urlTemplate": p.Abs("/search") + "?q={search_term_string}"},
			"query-input": "required name=search_term_string",
		},
	})
}

const (
	ldOPText      = 3000 // 1 楼正文最多放多少字
	ldCommentText = 1000 // 每条回复最多放多少字
)

// helpLD 是求助帖第一页的结构化数据：一个问题和它的答案，搜索结果里能直接看到采纳的是哪个。
// 还没有别人回答时返回 nil（没有答案的问答页搜索引擎不收），照普通讨论帖写。
func helpLD(ctx context.Context, p Page, d ThreadData, post ld) ld {
	t := d.Thread
	if t.Help == 0 || d.Page > 1 {
		return nil
	}
	answer := func(a *ent.Post) ld {
		n := 0
		for _, rc := range d.Reactions[a.ID] {
			n += rc.Count
		}
		return ld{
			"@type": "Answer", "text": ldText(a.BodyHTML, ldCommentText), "url": p.Abs(floorURL(t.ID, a.Floor)),
			"datePublished": ldTime(a.CreatedAt), "upvoteCount": n, "author": ldPerson(ctx, p, t, a.Edges.Author),
		}
	}
	q := ld{
		"@type": "Question", "name": t.Title, "text": post["text"], "answerCount": t.ReplyCount, "upvoteCount": t.ReactionCount,
		"datePublished": post["datePublished"], "author": post["author"],
	}
	accepted := 0
	if h := d.Viewer.Help; h.IsSolved() && h.Answer != nil {
		accepted = h.Answer.ID
		q["acceptedAnswer"] = answer(h.Answer)
	}
	var others []ld
	for _, a := range d.Posts {
		// 楼主自己的回复是补充，不是答案。
		if a.Floor > 1 && a.DeletedAt == nil && a.ID != accepted && a.AuthorID != t.AuthorID {
			others = append(others, answer(a))
		}
	}
	if len(others) > 0 {
		q["suggestedAnswer"] = others
	}
	if accepted == 0 && len(others) == 0 {
		return nil
	}
	return ld{"@type": "QAPage", "@id": p.Abs(threadURL(t.ID)) + "#post", "mainEntity": q}
}

// threadLD 是帖子页的结构化数据：一个讨论帖（1 楼）带着这一页的回复，再加一条面包屑。求助帖见 helpLD。
// 匿名主题里的人用代号，不带个人主页。1 楼被删了就不写讨论帖，只留面包屑。
func threadLD(ctx context.Context, p Page, d ThreadData) templ.Component {
	t := d.Thread
	crumbs := []ld{{"@type": "ListItem", "position": 1, "name": p.SiteName, "item": p.Abs("/")}}
	if t.Edges.Board != nil {
		crumbs = append(crumbs, ld{"@type": "ListItem", "position": 2, "name": t.Edges.Board.Name, "item": p.Abs("/b/" + t.Edges.Board.Slug)})
	}
	crumbs = append(crumbs, ld{"@type": "ListItem", "position": len(crumbs) + 1, "name": t.Title, "item": p.Abs(threadURL(t.ID))})
	graph := []ld{{"@type": "BreadcrumbList", "itemListElement": crumbs}}

	if op := d.OP; op != nil {
		post := ld{
			"@type":         "DiscussionForumPosting",
			"@id":           p.Abs(threadURL(t.ID)) + "#post",
			"headline":      t.Title,
			"url":           p.Abs(threadURL(t.ID)),
			"datePublished": ldTime(op.CreatedAt),
			"author":        ldPerson(ctx, p, t, op.Edges.Author),
			"text":          ldText(op.BodyHTML, ldOPText),
			"interactionStatistic": []ld{
				{"@type": "InteractionCounter", "interactionType": "https://schema.org/CommentAction", "userInteractionCount": t.ReplyCount},
				{"@type": "InteractionCounter", "interactionType": "https://schema.org/LikeAction", "userInteractionCount": t.ReactionCount},
				{"@type": "InteractionCounter", "interactionType": "https://schema.org/ViewAction", "userInteractionCount": forum.ViewsOf(t)},
			},
		}
		if op.EditedAt != nil {
			post["dateModified"] = ldTime(*op.EditedAt)
		}
		if img := p.Abs(p.Share.Image); img != "" {
			post["image"] = img
		}
		if t.Edges.Board != nil {
			post["isPartOf"] = ld{"@type": "WebPage", "name": t.Edges.Board.Name, "url": p.Abs("/b/" + t.Edges.Board.Slug)}
		}
		var comments []ld
		for _, c := range d.Posts {
			if c.Floor == 1 || c.DeletedAt != nil {
				continue
			}
			cm := ld{
				"@type":         "Comment",
				"url":           p.Abs(floorURL(t.ID, c.Floor)),
				"datePublished": ldTime(c.CreatedAt),
				"author":        ldPerson(ctx, p, t, c.Edges.Author),
				"text":          ldText(c.BodyHTML, ldCommentText),
			}
			n := 0
			for _, rc := range d.Reactions[c.ID] {
				n += rc.Count
			}
			if n > 0 {
				cm["interactionStatistic"] = ld{"@type": "InteractionCounter", "interactionType": "https://schema.org/LikeAction", "userInteractionCount": n}
			}
			comments = append(comments, cm)
		}
		if len(comments) > 0 {
			post["comment"] = comments
		}
		if qa := helpLD(ctx, p, d, post); qa != nil {
			post = qa
		}
		graph = append([]ld{post}, graph...)
	}
	return jsonLD(ld{"@context": "https://schema.org", "@graph": graph})
}

// ldPerson 是一个作者：平时带个人主页，匿名主题里只有代号。
func ldPerson(ctx context.Context, p Page, t *ent.Thread, u *ent.User) ld {
	w := who(ctx, t, u)
	person := ld{"@type": "Person", "name": w.Name}
	if w.User != nil && !w.Gone { // 注销了的人没有主页
		person["url"] = p.Abs(userURL(w.User.Username))
	}
	return person
}

func ldText(bodyHTML string, n int) string {
	if t := Excerpt(bodyHTML, n); t != "" {
		return t
	}
	return "-" // 只有图片、视频的楼层：text 不能是空的
}

func ldTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

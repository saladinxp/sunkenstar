package views

import (
	"context"
	"encoding/xml"
	"html"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// Atom 订阅（RFC 4287）。阅读器不在本站打开，所以地址都是绝对地址，正文里的站内链接和图片也换成绝对地址。
// 匿名主题里的人用代号（渲染前 context 里要有 WithAnon，看的人当作游客）。

// Atom 是一个订阅。
type Atom struct {
	XMLName   xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Lang      string      `xml:"xml:lang,attr,omitempty"`
	Title     string      `xml:"title"`
	Subtitle  string      `xml:"subtitle,omitempty"`
	ID        string      `xml:"id"`
	Links     []atomLink  `xml:"link"`
	Updated   string      `xml:"updated"`
	Generator atomGen     `xml:"generator"`
	Icon      string      `xml:"icon,omitempty"`
	Entries   []atomEntry `xml:"entry"`

	Modified time.Time `xml:"-"` // 最新一条的时间，给 Last-Modified 用
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomGen struct {
	Version string `xml:"version,attr,omitempty"`
	Name    string `xml:",chardata"`
}

type atomEntry struct {
	Title     string        `xml:"title"`
	ID        string        `xml:"id"`
	Link      atomLink      `xml:"link"`
	Published string        `xml:"published"`
	Updated   string        `xml:"updated"`
	Author    atomAuthor    `xml:"author"`
	Category  *atomCategory `xml:"category"`
	Content   *atomContent  `xml:"content"`
}

type atomAuthor struct {
	Name string `xml:"name"`
	URI  string `xml:"uri,omitempty"`
}

type atomCategory struct {
	Term  string `xml:"term,attr"`
	Label string `xml:"label,attr,omitempty"`
}

type atomContent struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

// FeedHead 是订阅本身的信息。
type FeedHead struct {
	Origin   string // 站点地址，结尾没有 /
	Self     string // 这个订阅的站内路径
	Page     string // 对应网页的站内路径
	Title    string
	Subtitle string
	Version  string
	Icon     string // 站标的站内路径
}

func (h FeedHead) atom(ctx context.Context) *Atom {
	return &Atom{
		Lang:     i18n.Lang(ctx),
		Title:    h.Title,
		Subtitle: h.Subtitle,
		ID:       h.Origin + h.Page,
		Links: []atomLink{
			{Rel: "self", Type: "application/atom+xml", Href: h.Origin + h.Self},
			{Rel: "alternate", Type: "text/html", Href: h.Origin + h.Page},
		},
		Generator: atomGen{Name: "SunkenStar", Version: h.Version},
		Icon:      h.Origin + h.Icon,
	}
}

// finish 填上订阅的更新时间：最新一条的时间，一条都没有时是 empty。
func (a *Atom) finish(empty time.Time) *Atom {
	if a.Modified.IsZero() {
		a.Modified = empty
	}
	a.Updated = ldTime(a.Modified)
	return a
}

func (a *Atom) touch(t time.Time) {
	if t.After(a.Modified) {
		a.Modified = t
	}
}

func (h FeedHead) author(ctx context.Context, t *ent.Thread, u *ent.User) atomAuthor {
	w := who(ctx, t, u)
	a := atomAuthor{Name: w.Name}
	if w.User != nil && !w.Gone {
		a.URI = h.Origin + userURL(w.User.Username)
	}
	return a
}

// ThreadsAtom 是最新主题的订阅（全站或者一个版块）：每条是一个主题，正文是 1 楼。
func ThreadsAtom(ctx context.Context, h FeedHead, ts []*ent.Thread, first map[int]*ent.Post) *Atom {
	a := h.atom(ctx)
	for _, t := range ts {
		link := h.Origin + threadURL(t.ID)
		e := atomEntry{
			Title:     t.Title,
			ID:        link,
			Link:      atomLink{Rel: "alternate", Type: "text/html", Href: link},
			Published: ldTime(t.CreatedAt),
			Updated:   ldTime(t.CreatedAt),
			Author:    h.author(ctx, t, t.Edges.Author),
		}
		updated := t.CreatedAt
		if b := t.Edges.Board; b != nil {
			e.Category = &atomCategory{Term: b.Slug, Label: b.Name}
		}
		if op := first[t.ID]; op != nil {
			body := op.BodyHTML
			if t.VideoCover != "" {
				// 视频帖：网页上标题下面是铺着封面的大播放器，订阅里放一张封面图
				body = `<p><img src="` + html.EscapeString(t.VideoCover) + `" alt=""></p>` + body
			}
			e.Content = &atomContent{Type: "html", Body: feedHTML(feedBody(ctx, t, body), h.Origin)}
			if op.EditedAt != nil && op.EditedAt.After(updated) {
				updated = *op.EditedAt
			}
		}
		e.Updated = ldTime(updated)
		a.touch(updated)
		a.Entries = append(a.Entries, e)
	}
	return a.finish(time.Unix(0, 0))
}

// PostsAtom 是一个主题最新回复的订阅：每条是一层楼，新的在前。
func PostsAtom(ctx context.Context, h FeedHead, t *ent.Thread, ps []*ent.Post) *Atom {
	a := h.atom(ctx)
	for _, p := range ps {
		link := h.Origin + floorURL(t.ID, p.Floor)
		author := h.author(ctx, t, p.Edges.Author)
		updated := p.CreatedAt
		if p.EditedAt != nil && p.EditedAt.After(updated) {
			updated = *p.EditedAt
		}
		a.Entries = append(a.Entries, atomEntry{
			Title:     floorLabel(ctx, p.Floor) + " · " + author.Name,
			ID:        link,
			Link:      atomLink{Rel: "alternate", Type: "text/html", Href: link},
			Published: ldTime(p.CreatedAt),
			Updated:   ldTime(updated),
			Author:    author,
			Content:   &atomContent{Type: "html", Body: feedHTML(feedBody(ctx, t, p.BodyHTML), h.Origin)},
		})
		a.touch(updated)
	}
	return a.finish(t.CreatedAt)
}

// feedHTML 是订阅里的正文：站内地址换成绝对地址，剧透盖住（阅读器里没有本站的样式和脚本，盖不住也点不开，想看的点进帖子）。
func feedHTML(h, origin string) string { return AbsHTML(markdown.HideSpoilers(h), origin) }

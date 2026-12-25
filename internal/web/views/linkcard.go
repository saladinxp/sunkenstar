package views

import (
	"context"
	"html"
	"slices"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// LinkCard 是单独一行的网址换成的卡片。
type LinkCard struct {
	Title, About, Image string
	Host                string // 左下角写的是哪个网站。只写网址里的，不写网页自己报的名字：那个可以乱写
	Inside              bool   // 站内的主题
	Wait                bool   // 正在抓，还没有
}

// CardLookup 查这些网址的卡片，没有的不在里面。start 是没抓过的要不要去抓。
type CardLookup func(ctx context.Context, links []string, start bool) map[string]LinkCard

type cardKey struct{}

// WithCards 在渲染前放进 context。
func WithCards(ctx context.Context, f CardLookup) context.Context {
	return context.WithValue(ctx, cardKey{}, f)
}

// maxCards 是一层楼最多几张，再多的还是链接：贴一长串网址的，不铺满一屏，服务器也不用跟着跑。
const maxCards = 5

// CardLinks 是正文里能换成卡片的网址。
func CardLinks(h string) []string {
	var out []string
	for _, l := range markdown.SoloLinks(h) {
		if len(out) < maxCards && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// CardsWaiting 说明里面有没有正在抓的。
func CardsWaiting(cs map[string]LinkCard) bool {
	for _, c := range cs {
		if c.Wait {
			return true
		}
	}
	return false
}

// withCards 把正文里单独一行的网址换成卡片。postID 不是 0 时，有正在抓的就让页面过几秒来问一次。
func withCards(ctx context.Context, h string, postID int) string {
	look, _ := ctx.Value(cardKey{}).(CardLookup)
	if look == nil {
		return h
	}
	links := CardLinks(h)
	if len(links) == 0 {
		return h
	}
	cs := look(ctx, links, postID != 0)
	h = markdown.MapSoloLinks(h, func(u string) (string, bool) {
		c, ok := cs[u]
		if !ok || c.Wait {
			return "", false
		}
		return c.html(u), true
	})
	if postID != 0 && CardsWaiting(cs) {
		h += `<span hidden hx-get="/p/` + itoa(postID) + `/body" hx-trigger="every 3s" hx-target="closest .post-body" hx-swap="outerHTML"></span>`
	}
	return h
}

const globe = `<svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.3" aria-hidden="true"><circle cx="8" cy="8" r="6.2"/><path d="M1.8 8h12.4M8 1.8c2.2 2 2.8 4 2.8 6.2S10.2 12.2 8 14.2C5.8 12.2 5.2 10.2 5.2 8S5.8 3.8 8 1.8z"/></svg>`

const bubble = `<svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round" aria-hidden="true"><path d="M2.2 3h11.6v8H7.5l-2.9 2.5V11H2.2z"/></svg>`

func (c LinkCard) html(u string) string {
	var b strings.Builder
	e := html.EscapeString
	cls := "lcard"
	if c.Inside {
		cls += " lcard-in"
	}
	if c.Image != "" {
		cls += " lcard-pic"
	}
	b.WriteString(`<a class="` + cls + `" href="` + e(u) + `"`)
	if !c.Inside {
		b.WriteString(` rel="nofollow ugc noopener"`)
	}
	b.WriteString(`><span class="lcard-main"><b class="lcard-title">` + e(c.Title) + `</b>`)
	if c.About != "" {
		b.WriteString(`<span class="lcard-about">` + e(c.About) + `</span>`)
	}
	icon := globe
	if c.Inside {
		icon = bubble
	}
	b.WriteString(`<span class="lcard-host">` + icon + e(c.Host) + `</span></span>`)
	if c.Image != "" {
		b.WriteString(`<img class="lcard-img" src="` + e(c.Image) + `" alt="" width="480" height="320" loading="lazy" decoding="async">`)
	}
	b.WriteString(`</a>`)
	return b.String()
}

// InsideCard 是站内一个主题的卡片：标题、在哪个版块、有几条回复。floor 不是 0、1 时写上是几楼。
func InsideCard(ctx context.Context, t *ent.Thread, floor int) LinkCard {
	c := LinkCard{Title: t.Title, Inside: true, Image: threadPic(t, t.ImageThumb)}
	if c.Image == "" {
		c.Image = threadPic(t, t.VideoThumb)
	}
	var at []string
	if t.Edges.Board != nil {
		at = append(at, t.Edges.Board.Name)
	}
	if floor > 1 && floor <= t.ReplyCount+1 {
		at = append(at, floorLabel(ctx, floor))
	}
	c.Host = strings.Join(append(at, i18n.T(ctx, "posts.replies", t.ReplyCount)), " · ")
	return c
}

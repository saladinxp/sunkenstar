package views

import (
	"context"
	"html"
	"net/url"
	"regexp"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
)

// 外链图片：帖子里能贴别的网站上的图，浏览器一打开页面就去那个网站取图，那边就知道了看的人的 IP 和看的时间。
// 平常的帖子谁看都一样，照常显示；下面几处换成一张小卡片，点了才加载：
//
//   - 私信：发的人塞一张自己网站上的图，就知道对方的 IP、有没有看过；
//   - 匿名主题：看的人和回帖的人是同一拨，拿 IP 和时间能去猜谁是谁；
//   - 版务的待审核：发的人能知道是谁、什么时候在审。
//
// 在显示的时候换，不动数据库里的正文，以前发的也管用。卡片在指向原图的链接里（见 markdown 包 linkAttrs），
// 没开 JS 时点了在新标签页打开原图；开了 JS 就地加载，一次加载这一段里的全部（app.js）。

var altAttrRe = regexp.MustCompile(`\salt="([^"]*)"`)

// ownImage 说明图片在本站：/ 开头的路径（上传的图存在对象存储时也是这样写的），或者直接写在地址里的 data:。
// //evil.com 和 /\evil.com 浏览器都当成别的网站。
func ownImage(src string) bool {
	if strings.HasPrefix(src, "data:") {
		return true
	}
	return strings.HasPrefix(src, "/") && (len(src) == 1 || src[1] != '/' && src[1] != '\\' && src[1] > ' ')
}

type imageHostsKey struct{}

// WithImageHosts 在渲染前放进 context：站长设的外部图床在哪些网站上。传图按钮传的图就在那里，看的人的 IP
// 只有图床知道，发帖的人看不到，照常显示。get 只在碰到外链图片时才调用。
func WithImageHosts(ctx context.Context, get func() map[string]bool) context.Context {
	return context.WithValue(ctx, imageHostsKey{}, get)
}

func hostedImage(ctx context.Context, u *url.URL) bool {
	get, _ := ctx.Value(imageHostsKey{}).(func() map[string]bool)
	return get != nil && u.Scheme == "https" && get()[u.Host]
}

// eachForeignImage 把 h 里每张外链图片换成 f 返回的 HTML。
func eachForeignImage(ctx context.Context, h string, f func(src, host, alt string) string) string {
	return imgSrcRe.ReplaceAllStringFunc(h, func(tag string) string {
		attrs := " " + tag[len("<img "):]
		m := srcAttrRe.FindStringSubmatch(attrs)
		if m == nil || m[1] == "" {
			return tag
		}
		src := html.UnescapeString(m[1])
		if ownImage(src) {
			return tag
		}
		host := src
		if u, err := url.Parse(src); err == nil && u.Host != "" {
			if hostedImage(ctx, u) {
				return tag
			}
			host = u.Host
		}
		alt := ""
		if a := altAttrRe.FindStringSubmatch(attrs); a != nil {
			alt = html.UnescapeString(a[1])
		}
		return f(src, host, alt)
	})
}

// holdImages 把正文里的外链图片换成点了才加载的卡片。
func holdImages(ctx context.Context, h string) string {
	return eachForeignImage(ctx, h, func(src, host, alt string) string {
		label := ""
		if alt != "" {
			label = `<span class="img-held-alt">` + html.EscapeString(alt) + `</span>`
		}
		return `<span class="img-held" data-held-src="` + html.EscapeString(src) + `" data-held-alt="` + html.EscapeString(alt) + `">` +
			`<b>` + html.EscapeString(i18n.T(ctx, "img.held", host)) + `</b>` + label +
			`<small>` + html.EscapeString(i18n.T(ctx, "img.held_hint")) + `</small></span>`
	})
}

// bodyHTML 是帖子页上显示的正文 h（post 的，或者其中一段）：匿名主题里的外链图片点了才加载，
// 会员版块里的图换成要查过才给的地址（见 vip.go），单独一行的网址换成卡片。图片审查盖住的换成一团颜色，
// me 是看的人，能不能点开照他是谁（见 veil.go）。
func bodyHTML(ctx context.Context, t *ent.Thread, post *ent.Post, h string, me *ent.User) string {
	h = veilPics(ctx, h, canOpen(me, t, post))
	if t.Anonymous {
		h = holdImages(ctx, h)
	}
	h = guardBody(t, post, h)
	return withCards(ctx, h, post.ID)
}

// feedBody 是订阅里的正文：匿名主题里的外链图片只留一个指向它的链接，不然阅读器一收到就去取图。
func feedBody(ctx context.Context, t *ent.Thread, h string) string {
	h = feedVeils(ctx, h)
	if !t.Anonymous {
		return h
	}
	return eachForeignImage(ctx, h, func(_, host, alt string) string {
		s := i18n.T(ctx, "img.held", host)
		if alt != "" {
			s += " · " + alt
		}
		return html.EscapeString("[" + s + "]")
	})
}

package views

import (
	"context"
	"html"
	"regexp"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 图片审查盖住的图（见 forum/picreview.go）在页面上的样子：一团模糊的颜色，上面写着"图片待版主确认"或者"图片已由版主移除"。
// 在显示的时候换，正文不动。别人的页面里没有原图的地址；发帖的人自己和版主点了就地看原图（app.js），没开脚本时在新标签页打开。

type veilsKey struct{}

// WithVeils 在渲染前放进 context：地址是 src 的图盖着没有。没有图盖着时不用放。
func WithVeils(ctx context.Context, find func(src string) *forum.Veil) context.Context {
	return context.WithValue(ctx, veilsKey{}, find)
}

// veilOf 返回 src 盖着的样子，没盖着时是 nil。
func veilOf(ctx context.Context, src string) *forum.Veil {
	if find, ok := ctx.Value(veilsKey{}).(func(string) *forum.Veil); ok && src != "" {
		return find(src)
	}
	return nil
}

// linkedImgRe 是一张图，连着外面那层链接（见 markdown 包 linkAttrs）。
var linkedImgRe = regexp.MustCompile(`(<a\s[^>]*>)?<img\s([^>]*)>(</a>)?`)

// veilPics 把正文 h 里盖着的图换掉。open 说明看的人能不能点开原图，nil 是谁都不能。
func veilPics(ctx context.Context, h string, open func(*forum.Veil) bool) string {
	return veilWith(ctx, h, func(v *forum.Veil, src string, alone bool) string {
		if alone && open != nil && open(v) {
			return veilLink(ctx, v, src)
		}
		return veilSpan(ctx, v)
	})
}

// veilWith 把 h 里每张盖着的图（连着外面指向它的链接）换成 f 返回的。alone 为假是图在一段带别的字的链接里：链接留着，只换图。
func veilWith(ctx context.Context, h string, f func(v *forum.Veil, src string, alone bool) string) string {
	if _, ok := ctx.Value(veilsKey{}).(func(string) *forum.Veil); !ok || !strings.Contains(h, "<img ") {
		return h
	}
	var b strings.Builder
	at := 0
	for _, m := range linkedImgRe.FindAllStringSubmatchIndex(h, -1) {
		attrs := " " + h[m[4]:m[5]]
		src := srcAttrRe.FindStringSubmatch(attrs)
		if src == nil || strings.Contains(attrs, ` class="`) {
			continue
		}
		link := html.UnescapeString(src[1])
		v := veilOf(ctx, link)
		if v == nil {
			continue
		}
		from, to := m[0], m[1]
		alone := (m[2] >= 0) == (m[6] >= 0)
		if !alone {
			if m[2] >= 0 {
				from = m[3]
			} else {
				to = m[6]
			}
		}
		b.WriteString(h[at:from])
		b.WriteString(f(v, link, alone))
		at = to
	}
	b.WriteString(h[at:])
	return b.String()
}

// feedVeils 是订阅里的：只写一句话，阅读器里没有我们的样式。
func feedVeils(ctx context.Context, h string) string {
	return veilWith(ctx, h, func(v *forum.Veil, _ string, _ bool) string {
		return html.EscapeString("[" + i18n.T(ctx, veilText(v)) + "]")
	})
}

// veilSpan 是别人看到的：点不开，也没有原图的地址。
func veilSpan(ctx context.Context, v *forum.Veil) string {
	return `<span class="veil">` + veilBlur(v) + `<span class="veil-on">` + veilEye + `<b>` + html.EscapeString(i18n.T(ctx, veilText(v))) + `</b></span></span>`
}

// veilLink 是发帖的人自己、版主看到的：点了看原图。
func veilLink(ctx context.Context, v *forum.Veil, src string) string {
	hint := "veil.open"
	if v.Gone {
		hint = "veil.open_mod"
	}
	return `<a href="` + html.EscapeString(src) + `" class="img-link veil" target="_blank" rel="nofollow ugc noopener" data-veil>` + veilBlur(v) +
		`<span class="veil-on">` + veilEye + `<b>` + html.EscapeString(i18n.T(ctx, veilText(v))) + `</b><small>` + html.EscapeString(i18n.T(ctx, hint)) + `</small></span></a>`
}

const veilEye = `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="` + eyeOff + `"></path></svg>`

// veilBlur 是那团颜色，形状和原图一样，最大 560×420；太窄的放宽一些，写得下那句话。没有做成时是一块素色。
func veilBlur(v *forum.Veil) string {
	if v.Blur == "" || v.Width <= 0 || v.Height <= 0 {
		return `<span class="veil-blur is-plain"></span>`
	}
	k := min(1, 560/float64(v.Width), 420/float64(v.Height))
	w, h := max(int(float64(v.Width)*k), 260), max(int(float64(v.Height)*k), 150)
	return `<img class="veil-blur" src="` + html.EscapeString(v.Blur) + `" alt="" width="` + strconv.Itoa(w) + `" height="` + strconv.Itoa(h) + `">`
}

// VeilText 是给处理函数用的 veilText。
func VeilText(v *forum.Veil) string { return veilText(v) }

func veilText(v *forum.Veil) string {
	if v.Gone {
		return "veil.gone"
	}
	return "veil.wait"
}

// canOpen 是 me 在楼层 p 里能不能点开盖着的图。
func canOpen(me *ent.User, t *ent.Thread, p *ent.Post) func(*forum.Veil) bool {
	if me == nil || t == nil || p == nil {
		return nil
	}
	return func(v *forum.Veil) bool { return forum.CanUnveil(me, t, p, v) }
}

// VeiledPic 是版主要看的一张盖着的图：举报队列、帖子页上列出来。
type VeiledPic struct {
	N    int // 这层楼里第几张图
	Src  string
	Veil *forum.Veil
}

// veiledIn 是楼层 p 里盖着的图。
func veiledIn(ctx context.Context, p *ent.Post) []VeiledPic {
	if _, ok := ctx.Value(veilsKey{}).(func(string) *forum.Veil); !ok || p == nil {
		return nil
	}
	var out []VeiledPic
	for i, src := range forum.PicsIn(p.BodyHTML) {
		if v := veilOf(ctx, src); v != nil {
			out = append(out, VeiledPic{i + 1, src, v})
		}
	}
	return out
}

// picVerdict 是"第 2 张图片判定为色情，把握 98%"。
func picVerdict(ctx context.Context, x VeiledPic) string {
	return i18n.T(ctx, "picreview.v_pic", x.N, veilVerdict(ctx, x.Veil))
}

// veilVerdict 是"判定为色情，把握 98%"，拿不准的是"疑似色情，把握 61%"。
func veilVerdict(ctx context.Context, v *forum.Veil) string {
	key := "picreview.v_maybe"
	if v.Sure {
		key = "picreview.v_sure"
	}
	return i18n.T(ctx, key, i18n.T(ctx, "picreview.k."+string(v.Kind)), v.Score)
}

// picKindOf 是这几张里最要紧的那张是哪一类，举报卡片上的标签用。
func picKindOf(pics []VeiledPic) string {
	best := ""
	for _, x := range pics {
		switch x.Veil.Kind {
		case piccheck.KindPorn:
			return string(piccheck.KindPorn)
		default:
			if best == "" {
				best = string(x.Veil.Kind)
			}
		}
	}
	return best
}

// splitVeiled 把盖着的图分成还等着看的和已经移除的。
func splitVeiled(pics []VeiledPic) (wait, gone []VeiledPic) {
	for _, x := range pics {
		if x.Veil.Gone {
			gone = append(gone, x)
		} else {
			wait = append(wait, x)
		}
	}
	return wait, gone
}

// AvatarImage 是给处理函数用的 avatarOf。
func AvatarImage(ctx context.Context, u *ent.User) string { return avatarOf(ctx, u) }

// avatarOf 是 u 现在能显示的头像图片，没传过、盖着时是空的（显示名字的第一个字）。
func avatarOf(ctx context.Context, u *ent.User) string {
	if u == nil || u.Avatar == "" || forum.IsDeleted(u) || veilOf(ctx, u.Avatar) != nil {
		return ""
	}
	return u.Avatar
}

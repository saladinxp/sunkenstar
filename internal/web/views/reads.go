package views

import (
	"context"
	"strconv"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 列表上的"没看过""几条未读"、帖子里的"上次读到这里"（见 forum 包 reads.go）。
// 和匿名代号一样放在 context 里：几种风格的列表、个人主页、收藏都要用，不用一层层传。没登录的人没有，什么都不标。

type readsKey struct{}

// WithReads 在渲染前放进 context：看的人把这一页列出来的主题各读到了哪里。
func WithReads(ctx context.Context, r *forum.ReadState) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, readsKey{}, r)
}

func readsOf(ctx context.Context) *forum.ReadState {
	r, _ := ctx.Value(readsKey{}).(*forum.ReadState)
	return r
}

// openURL 是列表上点标题去的地方：没看完的接着上次的往下看，别的从头看。
func openURL(ctx context.Context, t *ent.Thread) string {
	if n := readsOf(ctx).Next(t); n > 1 {
		return floorURL(t.ID, n)
	}
	return threadURL(t.ID)
}

// readAttrs 是列表里每一行上给 app.js 用的：看完帖子退回列表时，浏览器拿出来的是原来那一页，要把标记改对。
func readAttrs(ctx context.Context, t *ent.Thread) templ.Attributes {
	r := readsOf(ctx)
	if r == nil {
		return nil
	}
	return templ.Attributes{
		"data-rd":      strconv.Itoa(t.ID),
		"data-rd-at":   strconv.Itoa(r.At(t)),
		"data-rd-last": strconv.Itoa(t.ReplyCount + 1),
	}
}

// readClass 是这一行的样子：看完了的标题淡一点。
func readClass(ctx context.Context, t *ent.Thread) string {
	if r := readsOf(ctx); r != nil && r.Done(t) {
		return "rd-done"
	}
	return ""
}

// readFrom 是这一页上从第几层开始没看过，前面画一条"上次读到这里"。没打开过、都看过了、不在这一页的是 0。
func (d ThreadData) readFrom() int {
	next := d.ReadAt + 1
	if d.ReadAt == 0 || next > d.lastFloor() || forum.PageOfFloor(next) != d.Page {
		return 0
	}
	return next
}

// readJump 是回复区标题上"上次读到第几楼"跳到哪一层：没看过的第一层；都看完了、但是在别的页上，跳到最后看的那一层。
// 不用跳时是 0。
func (d ThreadData) readJump() int {
	switch {
	case d.ReadAt <= 1:
		return 0
	case d.ReadAt < d.lastFloor():
		return d.ReadAt + 1
	case forum.PageOfFloor(d.ReadAt) != d.Page:
		return d.ReadAt
	}
	return 0
}

// trackRead 表示 app.js 要记着看到了第几层：登录了，看的是全部楼层。
func (d ThreadData) trackRead() bool {
	return d.Viewer.LoggedIn() && d.Only == nil && d.Thread.DeletedAt == nil
}

package web_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
)

// 版务卡最上面的前科和备注：版主看得到、写得了；本人看不到；管理日志只看某个人的。
func TestModNotesPage(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, mod, bad := e.signup(t, "alice"), e.signup(t, "momo"), e.signup(t, "bad")
	carol := e.signup(t, "carol")
	boss, _ := e.svc.UserByName(ctx, "alice")
	m, _ := e.svc.UserByName(ctx, "momo")
	b, _ := e.svc.UserByName(ctx, "bad")
	if _, err := e.svc.SetRole(ctx, boss, m.ID, user.RoleModerator); err != nil {
		t.Fatal(err)
	}
	_, html := e.do(mod, "GET", "/u/bad", nil, nil)
	contains(t, "没有前科", html, "没有处罚记录", `action="/u/bad/note"`)
	if strings.Contains(html, "rec-tag") {
		t.Error("没有前科也没有备注，标题行不该有小标")
	}
	e.do(admin, "POST", "/u/carol/restrict", url.Values{"kind": {"mute"}, "duration": {"1d"}}, nil)
	e.do(mod, "POST", "/u/bad/restrict", url.Values{"kind": {"mute"}, "duration": {"7d"}, "reason": {"又在骂人"}}, nil)
	res, html := e.do(mod, "POST", "/u/bad/note", url.Values{"note": {"私信聊过<b>"}}, nil)
	expect(t, res, 200)
	contains(t, "版务卡", html, "曾被禁言 1 次", "1 条备注", "禁言 7 天", "又在骂人", "私信聊过&lt;b&gt;", "全部 1 条 →", `href="/admin/log?of=`+strconv.Itoa(b.ID)+`"`)

	res, html = e.do(mod, "POST", "/u/bad/note", url.Values{"note": {strings.Repeat("长", 301)}}, nil)
	expect(t, res, 422)
	contains(t, "太长", html, "内容过长，最多 300 个字", strings.Repeat("长", 301))

	// 本人、普通人看不到，也写不了、删不了。
	for _, c := range []struct {
		who  string
		html string
	}{{"本人", second(e.do(bad, "GET", "/u/bad", nil, nil))}, {"别人", second(e.do(carol, "GET", "/u/bad", nil, nil))}} {
		if strings.Contains(c.html, "私信聊过") || strings.Contains(c.html, "曾被禁言 ") || strings.Contains(c.html, "/note") {
			t.Errorf("%s看到了备注", c.who)
		}
	}
	res, _ = e.do(carol, "POST", "/u/bad/note", url.Values{"note": {"x"}}, nil)
	expect(t, res, 403)
	n := e.db.ModNote.Query().OnlyX(ctx)
	res, _ = e.do(carol, "POST", "/admin/notes/"+strconv.Itoa(n.ID)+"/delete", url.Values{}, nil)
	expect(t, res, 403)

	// 日志：只看和他有关的。
	_, html = e.do(mod, "GET", "/admin/log?of="+strconv.Itoa(b.ID), nil, nil)
	contains(t, "只看一个人的日志", html, "仅显示与 bad 有关的记录", "又在骂人", `name="of"`)
	if strings.Contains(html, `/u/carol"`) {
		t.Error("别人的也列出来了")
	}
	res, html = e.do(mod, "GET", "/admin/log?of=99999", nil, nil)
	expect(t, res, 200)
	if strings.Contains(html, "仅显示与") {
		t.Error("没有这个人时应当不筛")
	}

	res, html = e.do(mod, "POST", "/admin/notes/"+strconv.Itoa(n.ID)+"/delete", url.Values{}, nil)
	expect(t, res, 200)
	if strings.Contains(html, "私信聊过") {
		t.Error("删掉以后还在")
	}

	// 举报队列：作者以前罚过几次。
	e.do(mod, "POST", "/u/bad/unrestrict", url.Values{}, nil)
	e.do(bad, "POST", "/new", url.Values{"board": {strconv.Itoa(e.db.Board.Query().FirstX(ctx).ID)}, "title": {"广告"}, "body": {"快来买"}}, nil)
	p := e.db.Post.Query().OnlyX(ctx)
	e.do(admin, "POST", "/u/carol/unrestrict", url.Values{}, nil)
	e.do(carol, "POST", "/p/"+strconv.Itoa(p.ID)+"/report", url.Values{"reason": {"spam"}}, nil)
	_, html = e.do(mod, "GET", "/admin/reports", nil, nil)
	contains(t, "举报队列", html, "曾被禁言 1 次")
	res, html = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"3"}, "days": {"3"}, "skip": {"1"}}, nil)
	expect(t, res, 200)
	contains(t, "多人举报", html, "经常误报的用户")
	h, err := e.svc.ReportHide(ctx)
	if err != nil || !h.SkipWrong || h.People != 3 {
		t.Errorf("存成 %+v %v", h, err)
	}
	e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"3"}, "days": {"3"}}, nil)
	if h, _ := e.svc.ReportHide(ctx); h.SkipWrong {
		t.Error("关不掉")
	}
}

func second[A, B any](_ A, b B) B { return b }

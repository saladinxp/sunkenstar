package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// 页面上写的哪天、几点都按站点时区：数据库里存的是 UTC，服务器（尤其是 Docker 容器）的时区也多半是 UTC，
// 北京时间早上八点以前的事不能写成前一天。
func TestTimesInSiteZone(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetZone(shanghai)
	now := time.Date(2026, 3, 1, 20, 30, 0, 0, time.UTC) // 上海是 3 月 2 日 04:30
	e.svc.Now = func() time.Time { return now }
	const day, clock, wrong = "2026-03-02", "2026-03-02 04:30", "2026-03-01"

	admin := e.signup(t, "站长")
	member := e.signup(t, "路人")
	boss, x := mustUser(t, e, "站长"), mustUser(t, e, "路人")
	see := func(what, path string, want ...string) {
		t.Helper()
		res, page := e.do(admin, "GET", path, nil, nil)
		expect(t, res, 200)
		text := stripTimeAttrs(page)
		contains(t, what, text, want...)
		if strings.Contains(text, wrong) {
			i := strings.Index(text, wrong)
			t.Errorf("%s：写成了前一天：%s", what, text[max(0, i-80):i+20])
		}
	}

	see("个人主页", "/u/"+url.PathEscape("路人"), "加入于 "+day)

	member.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	id := e.postThread(member, "卖一辆旧自行车", "九成新，自己来拿")
	th, err := e.db.Thread.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p, err := th.QueryPosts().First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := e.do(admin, "POST", "/p/"+strconv.Itoa(p.ID)+"/report", url.Values{"reason": {"spam"}}, nil); res.StatusCode >= 400 {
		t.Fatalf("举报：%d", res.StatusCode)
	}
	see("举报", "/admin/reports", clock)

	if _, err := e.svc.CreateInvites(ctx, boss, forum.InviteInput{Count: 1, MaxUses: 1, Days: 1}); err != nil {
		t.Fatal(err)
	}
	see("邀请码生成的时间", "/admin/invites", clock)
	now = now.Add(48 * time.Hour)
	see("过期的邀请码写过期那天", "/admin/invites", "2026-03-03")
	now = now.Add(-48 * time.Hour)

	if err := e.db.UserBadge.Create().SetUserID(x.ID).SetBadge("first_thread").SetCreatedAt(now).Exec(ctx); err != nil && !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatal(err)
	}
	see("勋章墙", "/u/"+url.PathEscape("路人")+"?tab=badges", day)
}

// stripTimeAttrs 去掉 <time> 的属性：datetime 和悬停的 title 本来就写 UTC，脚本会换成访客自己的时区。
func stripTimeAttrs(page string) string {
	var b strings.Builder
	for {
		i := strings.Index(page, "<time ")
		if i < 0 {
			return b.String() + page
		}
		b.WriteString(page[:i] + "<time")
		page = page[i:]
		page = page[strings.IndexByte(page, '>'):]
	}
}

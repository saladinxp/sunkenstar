package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
)

// 没有内容的页面：整页空着的有且只有一幅海底图（里面的渐变按 id 找，多一幅会撞名），按钮只给点得进去的人。
func TestEmptyPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := func(name string) *http.Client {
		c := e.client(true)
		e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-1"}}, nil)
		return c
	}
	admin, mod, bob, guest := reg("boss"), reg("keeper"), reg("bob"), e.client(true)
	k, err := e.svc.UserByName(ctx, "keeper")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.User.UpdateOne(k).SetRole(user.RoleModerator).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"shop", "vip"} {
		e.do(admin, "POST", "/admin/plugins/"+id+"/toggle", url.Values{"on": {"1"}}, nil)
	}

	const usersBtn, newBtn = `class="btn btn-primary" href="/admin/users"`, `class="btn btn-primary" href="/new`
	for _, c := range []struct {
		who       *http.Client
		path      string
		has, hasn []string
	}{
		{admin, "/admin/bans", []string{"<h2>暂无被禁言或封禁的用户</h2>", "在“版务”中选择禁言或封禁。</p>", usersBtn}, nil},
		{mod, "/admin/bans", []string{"<h2>暂无被禁言或封禁的用户</h2>"}, []string{usersBtn}},
		{mod, "/admin/reports", []string{"<h2>暂无待处理的举报</h2>"}, nil},
		{mod, "/admin/review", []string{"<h2>暂无等待审核的帖子</h2>"}, []string{`href="/admin/review/settings"`}},
		{bob, "/pending", []string{"<h2>暂无等待审核的帖子</h2>"}, nil},
		{admin, "/shop", []string{"<h2>暂无上架的商品</h2>", `class="btn btn-primary" href="/admin/plugins/shop"`}, nil},
		{bob, "/shop", []string{"<h2>暂无上架的商品</h2>", `class="btn btn-primary" href="/wallet"`}, []string{`href="/admin/plugins/shop"`}},
		{guest, "/shop", []string{"<h2>暂无上架的商品</h2>"}, []string{`class="btn btn-primary" href="/wallet"`}},
		{bob, "/shop/orders", []string{"<h2>暂无兑换记录</h2>", `class="btn btn-primary" href="/shop"`}, nil},
		{bob, "/messages", []string{"<h2>暂无私信</h2>"}, nil},
		{bob, "/notifications?filter=unread", []string{"<h2>暂无未读通知</h2>"}, nil},
		{bob, "/u/bob", []string{"<h2>暂无主题</h2>", newBtn}, nil},
		{guest, "/u/bob", []string{"<h2>暂无主题</h2>"}, []string{"你发布的主题", newBtn}},
		{bob, "/u/bob?tab=replies", []string{"<h2>暂无回复</h2>"}, nil},
		{bob, "/u/bob?tab=bookmarks", []string{"<h2>暂无收藏的帖子</h2>"}, nil},
		{bob, "/u/bob?tab=drafts", []string{"<h2>暂无草稿</h2>"}, nil},
		{bob, "/u/bob?tab=following", []string{"<h2>你尚未关注任何用户</h2>"}, nil},
		{bob, "/?sort=follow", []string{"<h2>暂无关注的内容</h2>"}, nil},
	} {
		_, html := e.do(c.who, "GET", c.path, nil, nil)
		contains(t, c.path, html, c.has...)
		notContains(t, c.path, html, c.hasn...)
		if n := strings.Count(html, `class="es-sea"`); n != 1 {
			t.Errorf("%s 有 %d 幅海底图，该是 1 幅", c.path, n)
		}
	}

	// 四种风格的列表：没有帖子画大的，按精华筛出来没有的用小圆窗；登录了有"发新帖"，没登录的没有。
	for _, skin := range []string{"clean", "muse", "nano", "tide"} {
		e.wear(bob, skin)
		e.wear(guest, skin)
		_, html := e.do(bob, "GET", "/", nil, nil)
		contains(t, skin+" 首页", html, `class="es-sea"`, "<h2>暂无帖子</h2>")
		if _, say, _ := strings.Cut(html, `class="es-say"`); !strings.Contains(say[:min(len(say), 400)], newBtn) {
			t.Errorf("%s 首页空着时没有发新帖的按钮", skin)
		}
		_, html = e.do(guest, "GET", "/", nil, nil)
		if _, say, _ := strings.Cut(html, `class="es-say"`); say == "" || strings.Contains(say[:min(len(say), 400)], newBtn) {
			t.Errorf("%s 首页：没登录的不该在空页面上看到发新帖", skin)
		}
		_, html = e.do(bob, "GET", "/?sort=featured", nil, nil)
		contains(t, skin+" 精华", html, `class="es-port"`, "暂无精华帖。")
		notContains(t, skin+" 精华", html, `class="es-sea"`)
	}

	// 没找到的是放大镜，不是星。
	_, html := e.do(bob, "GET", "/search?q=zzz", nil, nil)
	contains(t, "搜索没找到", html, `class="es-port"`, `class="es-lens"`)
	notContains(t, "搜索没找到", html, `class="es-star"`)
}

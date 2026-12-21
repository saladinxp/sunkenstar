package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestFeaturedPages 测网页上的精华帖：首页和版块页的"精华"标签（空的时候的提示）、版务菜单里的加精和取消、
// 普通成员不能加精、列表和帖子页上的"精华"标记、楼主的通知、钱包页的说明、管理日志。
func TestFeaturedPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	admin := reg("站长")
	alice, bob, guest := reg("alice"), reg("bob"), e.client(false)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := boards[0]
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"值得加精的帖子"}, "body": {"一楼"}}, nil)
	expect(t, res, http.StatusSeeOther)
	threadPath := strings.SplitN(res.Header.Get("Location"), "#", 2)[0]
	modPath := threadPath + "/mod"

	// 还没有精华：标签在，列表空着时说是版主加的。
	e.wear(guest, "muse")
	_, page := e.do(guest, "GET", "/", nil, nil)
	contains(t, "首页的排序标签", page, `href="/?sort=featured"`, ">精华</a>")
	_, page = e.do(guest, "GET", "/?sort=featured", nil, nil)
	contains(t, "空的精华列表", page, "这里还没有精华帖。版主会把好帖子加进来。")
	_, page = e.do(guest, "GET", "/b/"+b.Slug+"?sort=featured", nil, nil)
	contains(t, "版块页的精华标签", page, `class="on">精华</a>`, "这里还没有精华帖")

	// 版务菜单里有"加入精华"；普通成员加不了。
	_, page = e.do(admin, "GET", threadPath, nil, nil)
	contains(t, "版务菜单", page, `name="action" value="feature"`, "加入精华")
	res, _ = e.do(bob, "POST", modPath, url.Values{"action": {"feature"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", modPath, url.Values{"action": {"feature"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != threadPath {
		t.Fatalf("加精以后回到帖子页：%q", loc)
	}

	// 列表、帖子页上的标记。
	_, page = e.do(guest, "GET", "/?sort=featured", nil, nil)
	contains(t, "精华列表", page, "值得加精的帖子", `class="tag tag-feat"`)
	_, page = e.do(guest, "GET", "/?sort=new", nil, nil)
	contains(t, "新帖列表里也标着", page, `class="tag tag-feat"`)
	_, page = e.do(guest, "GET", threadPath, nil, nil)
	contains(t, "帖子页标题", page, `class="tag tag-feat"`, "加入精华")
	_, page = e.do(admin, "GET", threadPath, nil, nil)
	contains(t, "加精以后的版务菜单", page, `name="action" value="unfeature"`, "取消精华")

	// 楼主：通知、钱包、勋章。
	_, page = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "楼主的通知", page, "站长", "把你的主题加入了精华", "妙笔")
	_, page = e.do(alice, "GET", "/wallet", nil, nil)
	contains(t, "钱包页", page, "主题第一次被加入精华", "主题被加入精华")

	// 管理日志。
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "加入精华")

	// 取消。
	res, _ = e.do(admin, "POST", modPath, url.Values{"action": {"unfeature"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", "/?sort=featured", nil, nil)
	if strings.Contains(page, "值得加精的帖子") {
		t.Fatal("取消以后精华列表里不该还有")
	}
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "取消的管理日志", page, "取消精华")
}

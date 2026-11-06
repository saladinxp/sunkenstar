package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestEditHistory 测编辑历史：刚发的帖子自己改不标"已编辑"；版主改过以后楼层上的"已编辑"对作者和版主是链接，
// 对别人只是文字；历史页列出各个版本和差异，别人打不开；恢复成旧版本以后回到楼层，锁了帖子作者就不能恢复。
func TestEditHistory(t *testing.T) {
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
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"原来的标题"}, "body": {"第一版内容有个措字"}}, nil)
	expect(t, res, http.StatusSeeOther)
	threadPath := strings.SplitN(res.Header.Get("Location"), "#", 2)[0]
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, id)
	posts, _ := e.svc.Posts(ctx, th, 1)
	op := posts[0]
	opPath := "/p/" + strconv.Itoa(op.ID)
	histPath := opPath + "/history"

	// 刚发完自己改错字：不标"已编辑"，也不留旧版本。
	res, _ = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"原来的标题"}, "body": {"第一版内容"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page := e.do(alice, "GET", threadPath, nil, nil)
	if strings.Contains(page, "post-edited") {
		t.Fatal("宽限时间里的编辑不该标已编辑")
	}

	// 版主改过（改标题和内容），作者再改一次。
	res, _ = e.do(admin, "POST", opPath+"/edit", url.Values{"title": {"版主改的标题"}, "body": {"第二版内容\n第二行"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"版主改的标题"}, "body": {"第三版内容\n第二行"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 楼层上的"已编辑"：作者和版主是链接，别人只是文字。
	link := `<a class="post-edited" href="` + histPath + `"`
	_, page = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "作者看到的已编辑", page, link)
	_, page = e.do(admin, "GET", threadPath, nil, nil)
	contains(t, "版主看到的已编辑", page, link)
	for name, c := range map[string]*http.Client{"bob": bob, "游客": guest} {
		_, page = e.do(c, "GET", threadPath, nil, nil)
		if strings.Contains(page, histPath) || !strings.Contains(page, `<span class="post-edited"`) {
			t.Fatalf("%s 看到的已编辑不对", name)
		}
	}

	// 别人打不开历史页；游客先去登录。
	res, _ = e.do(bob, "GET", histPath, nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(guest, "GET", histPath, nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Fatalf("游客打开历史页应该去登录：%q", loc)
	}
	res, _ = e.do(alice, "GET", "/p/99999/history", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 作者看历史页：三个版本，新的在上；版主改的那一版标着；标题和内容的差异；旧版本有恢复按钮，现在的没有。
	h, err := e.svc.PostHistory(ctx, mustUser(t, e, "alice"), op.ID)
	if err != nil || len(h.Versions) != 3 {
		t.Fatalf("history: %v", err)
	}
	v1, v2 := h.Versions[0], h.Versions[1]
	res, page = e.do(alice, "GET", histPath, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "历史页", page, "编辑历史", "3 个版本", "版主修改", "现在", "最初",
		"编辑历史只有作者和版主看得到",
		`<span class="hist-title-old"><del>原来</del>的标题</span>`, "<ins>版主改</ins>的标题",
		`<div class="dl dl-del">`, `<div class="dl dl-add">`, "<del>二</del>", "<ins>三</ins>",
		`action="`+opPath+`/history/`+strconv.Itoa(v1.RevID)+`/restore"`,
		`action="`+opPath+`/history/`+strconv.Itoa(v2.RevID)+`/restore"`,
		"恢复成这一版", "看这一版全文", `name="robots" content="noindex`)
	if strings.Index(page, `id="v3"`) > strings.Index(page, `id="v1"`) {
		t.Fatal("新的版本应该排在上面")
	}
	if n := strings.Count(page, "恢复成这一版"); n != 2 {
		t.Fatalf("恢复按钮应该有 2 个，有 %d 个", n)
	}

	// 别人不能恢复；拿别的楼层的版本 ID 当作不存在。
	res, _ = e.do(bob, "POST", opPath+"/history/"+strconv.Itoa(v1.RevID)+"/restore", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(alice, "POST", "/p/99999/history/"+strconv.Itoa(v1.RevID)+"/restore", url.Values{}, nil)
	expect(t, res, http.StatusNotFound)

	// 恢复成第 1 版：回到楼层，标题和内容都回去了，历史多了一版。
	res, _ = e.do(alice, "POST", opPath+"/history/"+strconv.Itoa(v1.RevID)+"/restore", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != threadPath+"#f1" {
		t.Fatalf("恢复以后回到楼层：%q", loc)
	}
	_, page = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "恢复以后的帖子", page, "原来的标题", "第一版内容")
	_, page = e.do(alice, "GET", histPath, nil, nil)
	contains(t, "恢复以后的历史", page, "4 个版本")

	// 锁了以后：作者的历史页没有恢复按钮，硬要恢复也不行；版主照样能恢复（HTMX 请求整页跳转）。
	res, _ = e.do(admin, "POST", threadPath+"/mod", url.Values{"action": {"lock"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(alice, "GET", histPath, nil, nil)
	if strings.Contains(page, "恢复成这一版") {
		t.Fatal("锁了以后作者不该有恢复按钮")
	}
	res, _ = e.do(alice, "POST", opPath+"/history/"+strconv.Itoa(v2.RevID)+"/restore", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", opPath+"/history/"+strconv.Itoa(v2.RevID)+"/restore", url.Values{}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	if hx := res.Header.Get("HX-Redirect"); hx != threadPath+"#f1" {
		t.Fatalf("HTMX 恢复以后整页跳转：%q", hx)
	}
	if got, _ := e.svc.Thread(ctx, id); got.Title != "版主改的标题" {
		t.Fatalf("版主恢复以后的标题：%q", got.Title)
	}
}

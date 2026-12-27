package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

// 从别的论坛导入以后，访问旧地址的人跳到新地址。
func TestImportRedirects(t *testing.T) {
	ctx := context.Background()
	setup := func(source, slugs string) *env {
		e := newEnv(t)
		e.do(e.client(true), "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
		au, _ := e.svc.UserByName(ctx, "站长")
		boards, _ := e.svc.Boards(ctx)
		th, err := e.svc.CreateThread(ctx, au, boards[0].ID, "旧帖子", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := e.svc.Reply(ctx, au, th.ID, "回复", 0); err != nil {
				t.Fatal(err)
			}
		}
		if source != "" {
			e.db.Setting.Create().SetKey("import.source").SetValue(source).ExecX(ctx)
		}
		if slugs != "" {
			e.db.Setting.Create().SetKey("import.slugs").SetValue(slugs).ExecX(ctx)
		}
		return e
	}
	check := func(e *env, method, path string, code int, loc string) {
		t.Helper()
		res, _ := e.do(e.client(false), method, path, nil, nil)
		if res.StatusCode != code || res.Header.Get("Location") != loc {
			t.Errorf("%s %s：%d %q，应为 %d %q", method, path, res.StatusCode, res.Header.Get("Location"), code, loc)
		}
	}

	// 没导入过：照常 404
	e := setup("", "")
	check(e, "GET", "/forum.php?mod=viewthread&tid=1", http.StatusNotFound, "")

	e = setup("discuz", "")
	boards, _ := e.svc.Boards(ctx)
	slug := boards[0].Slug
	check(e, "GET", "/forum.php?mod=viewthread&tid=1", http.StatusMovedPermanently, "/t/1")
	check(e, "HEAD", "/thread-1-1-1.html", http.StatusMovedPermanently, "/t/1")
	check(e, "GET", "/thread-1-9-1.html", http.StatusMovedPermanently, "/t/1#f3") // 旧站第 9 页：新站没那么多楼，到最后一楼
	check(e, "GET", "/bbs/forum.php?mod=redirect&goto=findpost&pid=2&ptid=1", http.StatusMovedPermanently, "/t/1#f2")
	check(e, "GET", "/archiver/tid-1.html", http.StatusMovedPermanently, "/t/1")
	check(e, "GET", "/forum-"+strconv.Itoa(boards[0].ID)+"-1.html", http.StatusMovedPermanently, "/b/"+slug)
	check(e, "GET", "/home.php?mod=space&uid=1", http.StatusMovedPermanently, "/u/%E7%AB%99%E9%95%BF")
	check(e, "GET", "/forum.php", http.StatusMovedPermanently, "/")
	check(e, "GET", "/forum.php?mod=viewthread&tid=999", http.StatusNotFound, "")
	check(e, "GET", "/viewtopic.php?t=1", http.StatusNotFound, "") // 不是 phpBB
	check(e, "POST", "/forum.php?mod=viewthread&tid=1", http.StatusNotFound, "")
	check(e, "GET", "/t/1", http.StatusOK, "")

	e = setup("phpbb", "")
	check(e, "GET", "/viewtopic.php?f=1&t=1", http.StatusMovedPermanently, "/t/1")
	check(e, "GET", "/viewtopic.php?t=1&start=1", http.StatusMovedPermanently, "/t/1#f2")
	check(e, "GET", "/viewtopic.php?p=3#p3", http.StatusMovedPermanently, "/t/1#f3")
	check(e, "GET", "/memberlist.php?mode=viewprofile&u=1", http.StatusMovedPermanently, "/u/%E7%AB%99%E9%95%BF")

	e = setup("flarum", "")
	boards, _ = e.svc.Boards(ctx)
	e.db.Setting.Create().SetKey("import.slugs").SetValue(`{"综合":"` + boards[0].Slug + `"}`).ExecX(ctx)
	check(e, "GET", "/d/1-old-post", http.StatusMovedPermanently, "/t/1")
	check(e, "GET", "/d/1-old-post/2", http.StatusMovedPermanently, "/t/1#f2")
	check(e, "GET", "/t/"+url.PathEscape("综合"), http.StatusMovedPermanently, "/b/"+boards[0].Slug)
	check(e, "GET", "/t/"+boards[1].Slug, http.StatusMovedPermanently, "/b/"+boards[1].Slug)
	check(e, "GET", "/t/no-such-tag", http.StatusNotFound, "")
	check(e, "GET", "/t/1", http.StatusOK, "")

	// 版块删了、并进别的版块：旧论坛的地址跟着到新的那个
	drop := func(e *env) (from, to int, slug string) {
		bs, _ := e.svc.Boards(ctx)
		au, _ := e.svc.UserByName(ctx, "站长")
		if _, err := e.svc.DeleteBoard(ctx, au, bs[0].ID, bs[1].ID); err != nil {
			t.Fatal(err)
		}
		return bs[0].ID, bs[1].ID, bs[1].Slug
	}
	old := boards[0].Slug
	_, _, into := drop(e)
	check(e, "GET", "/t/"+url.PathEscape("综合"), http.StatusMovedPermanently, "/b/"+into)
	check(e, "GET", "/t/"+old, http.StatusMovedPermanently, "/b/"+into)
	check(e, "GET", "/d/1-old-post", http.StatusMovedPermanently, "/t/1")
	e = setup("discuz", "")
	from, _, into := drop(e)
	check(e, "GET", "/forum-"+strconv.Itoa(from)+"-1.html", http.StatusMovedPermanently, "/b/"+into)
	check(e, "GET", "/forum.php?mod=forumdisplay&fid="+strconv.Itoa(from), http.StatusMovedPermanently, "/b/"+into)
}

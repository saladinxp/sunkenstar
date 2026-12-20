package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 读到哪了：页面来说看到了第几层，列表上标出还有几条没看，点标题接着看。
func TestReadProgress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "楼主")
	me := regUser(t, e, "看帖的")
	op := mustUser(t, e, "楼主")
	th, err := e.svc.CreateThread(ctx, op, mustBoard(t, e), "随便聊聊", "来吧")
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= forum.PostsPerPage+3; i++ { // 两页
		if _, err := e.svc.Reply(ctx, op, th.ID, "回复 "+strconv.Itoa(i), 0); err != nil {
			t.Fatal(err)
		}
	}
	path, last := "/t/"+strconv.Itoa(th.ID), forum.PostsPerPage+3
	same := map[string]string{"Origin": e.srv.URL}
	at := func() int {
		t.Helper()
		x, err := e.svc.ThreadFor(ctx, th.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		st, err := e.svc.ReadsOf(ctx, mustUser(t, e, "看帖的"), x)
		if err != nil {
			t.Fatal(err)
		}
		return st.At(x)
	}
	list := func(want ...string) {
		t.Helper()
		_, body := e.do(me, "GET", "/", nil, nil)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("列表里没有 %q", w)
			}
		}
	}

	// 没登录：不能记，页面上也什么都不标
	guest := e.client(false)
	res, _ := e.do(guest, "POST", path+"/read", url.Values{"to": {"5"}}, same)
	expect(t, res, http.StatusUnauthorized)
	for _, p := range []string{"/", path} {
		if _, body := e.do(guest, "GET", p, nil, nil); strings.Contains(body, "data-rd") || strings.Contains(body, "read.gif") || strings.Contains(body, "data-read") {
			t.Errorf("给游客的 %s 上有读到哪的标记", p)
		}
	}

	// 别的网站发来的不收；没有的帖子是 404
	res, _ = e.do(me, "POST", path+"/read", url.Values{"to": {"5"}}, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(me, "POST", "/t/9999/read", url.Values{"to": {"5"}}, same)
	expect(t, res, http.StatusNotFound)
	if at() != 0 {
		t.Fatalf("还没看就记了 %d 层", at())
	}

	// 预读的不算；打开了算看到这一页的第一层
	e.do(me, "GET", path, nil, map[string]string{"Sec-Purpose": "prefetch;prerender"})
	if at() != 0 {
		t.Fatal("预读的也算了")
	}
	e.do(me, "GET", path, nil, nil)
	if at() != 1 {
		t.Fatalf("打开以后是 %d 层，应为 1", at())
	}
	res, _ = e.do(me, "POST", path+"/read", url.Values{"to": {"5"}}, same)
	expect(t, res, http.StatusNoContent)
	res, _ = e.do(me, "POST", path+"/read", url.Values{"to": {"abc"}}, same)
	expect(t, res, http.StatusNoContent)
	if at() != 5 {
		t.Fatalf("看到了 %d 层，应为 5", at())
	}
	list(`data-rd-at="5"`, strconv.Itoa(last-5)+" 条未读", `href="`+path+`#f6"`)
	if _, body := e.do(me, "GET", path, nil, nil); !strings.Contains(body, "上次读到这里") || !strings.Contains(body, "上次读到 5 楼") {
		t.Error("帖子里没有写上次读到哪")
	}

	// 没开 JS 的：只认帖子页自己带的那张图，看 Referer 是哪一页
	pixel := func(referer string) {
		t.Helper()
		e.do(me, "GET", path+"/read.gif", nil, map[string]string{"Referer": referer})
	}
	for _, r := range []string{"", e.srv.URL + "/", e.srv.URL + "/t/9999?page=2", "https://evil.example" + path + "?page=2", e.srv.URL + path + "?by=1&page=2"} {
		if pixel(r); at() != 5 {
			t.Fatalf("从 %q 来的也算了：%d", r, at())
		}
	}
	if pixel(e.srv.URL + path + "?page=1"); at() != forum.PostsPerPage {
		t.Fatalf("第一页看完是 %d 层，应为 %d", at(), forum.PostsPerPage)
	}
	if pixel(e.srv.URL + path + "?page=99"); at() != last {
		t.Fatalf("都看完了是 %d 层，应为 %d", at(), last)
	}
	list(`rd-done`, `href="`+path+`"`)

	// 只有版主能看的版块里的，看不到就不能记
	e.db.Board.UpdateOneID(th.BoardID).SetViewAccess("staff").ExecX(ctx)
	res, _ = e.do(me, "POST", path+"/read", url.Values{"to": {"5"}}, same)
	expect(t, res, http.StatusNotFound)
}

// 发帖时列出标题差不多的帖子；帖子底下推荐别的帖子。
func TestSimilarAndMore(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "楼主")
	me := regUser(t, e, "看帖的")
	op, b := mustUser(t, e, "楼主"), mustBoard(t, e)
	var ids []int
	for _, title := range []string{"机械键盘空格键<响>怎么弄", "番茄炒蛋先放什么", "周末开黑缺一个辅助"} {
		th, err := e.svc.CreateThread(ctx, op, b, title, "来吧")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, th.ID)
	}
	ask := func(c *http.Client, title string) (*http.Response, string) {
		t.Helper()
		return e.do(c, "GET", "/similar?title="+url.QueryEscape(title), nil, map[string]string{"HX-Request": "true"})
	}
	res, body := ask(me, "空格键响")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "机械键盘空格键&lt;响&gt;怎么弄") || strings.Contains(body, "番茄") || strings.Contains(body, "<html") {
		t.Errorf("找到的不对：%s", body)
	}
	if res, body = ask(me, "今天天气不错"); res.StatusCode != http.StatusOK || strings.Contains(body, "<a") {
		t.Errorf("没有相似的，回了 %d：%s", res.StatusCode, body)
	}
	if _, body = ask(me, strings.Repeat("很长的标题", 5000)); strings.Contains(body, "<a") {
		t.Errorf("很长的标题找到了：%s", body)
	}
	// 没登录（写到一半登录过期了）：不回东西，也不跳到登录页
	if res, body = ask(e.client(false), "空格键响"); res.StatusCode != http.StatusNoContent || body != "" || res.Header.Get("HX-Redirect") != "" {
		t.Errorf("没登录的人来问，回了 %d：%s", res.StatusCode, body)
	}
	// 问得太勤时不出声，不影响发帖
	for range 40 {
		res, body = ask(me, "空格键响")
	}
	if res.StatusCode != http.StatusNoContent || body != "" {
		t.Errorf("问得太勤，回了 %d：%s", res.StatusCode, body)
	}
	if _, body = e.do(me, "GET", "/new", nil, nil); !strings.Contains(body, `hx-get="/similar"`) || !strings.Contains(body, `id="similar"`) {
		t.Error("发帖页上没有找相似帖子的地方")
	}

	for _, c := range []*http.Client{me, e.client(false)} {
		_, body = e.do(c, "GET", "/t/"+strconv.Itoa(ids[0]), nil, nil)
		_, more, ok := strings.Cut(body, `class="more"`)
		more, _, _ = strings.Cut(more, "</section>")
		if !ok || !strings.Contains(more, "番茄炒蛋先放什么") || !strings.Contains(more, "周末开黑缺一个辅助") || strings.Contains(more, "机械键盘") {
			t.Errorf("接着看不对：%v", ok)
		}
	}
}

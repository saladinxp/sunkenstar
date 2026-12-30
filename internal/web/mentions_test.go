package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 写 @ 时提示名字：谁来问、问哪个帖子、问得太勤。
func TestMentionPicks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "楼主")
	me := regUser(t, e, "写字的")
	regUser(t, e, "Mochi")
	op := mustUser(t, e, "楼主")
	th, err := e.svc.CreateThread(ctx, op, mustBoard(t, e), "一个帖子", "来吧")
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.Itoa(th.ID)
	ask := func(c *http.Client, q string) (*http.Response, string) {
		t.Helper()
		return e.do(c, "GET", "/mentions?"+q, nil, nil)
	}
	res, body := ask(me, "t="+id+"&q=")
	expect(t, res, http.StatusOK)
	contains(t, "名单", body, `role="listbox"`, `role="option"`, `data-name="楼主"`, `class="at-why at-op"`)
	if strings.Contains(body, "<html") || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("只要一小段，也别存着：%s %s", res.Header.Get("Cache-Control"), body)
	}
	if _, body = ask(me, "t=0&q=moc"); !strings.Contains(body, `<mark>Moc</mark>hi`) {
		t.Errorf("全站找人：%s", body)
	}
	if res, body = ask(me, "t=0&q="+url.QueryEscape("没有<b>")); res.StatusCode != http.StatusOK || strings.TrimSpace(body) != "" {
		t.Errorf("没有这个人，回了 %d：%s", res.StatusCode, body)
	}
	for _, path := range []string{"/t/" + id, "/new"} {
		if _, body = e.do(me, "GET", path, nil, nil); !strings.Contains(body, ` data-at="`) {
			t.Errorf("%s 的输入框没接上", path)
		}
	}

	// 删掉的帖子看不到，也不说里面有谁；没登录的什么都不给，也不跳到登录页
	p, err := e.svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.DeletePost(ctx, op, p.ID, ""); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*http.Client{"看不到的帖子": me, "没登录": e.client(false)} {
		if res, body = ask(c, "t="+id+"&q="); res.StatusCode != http.StatusNoContent || body != "" {
			t.Errorf("%s：回了 %d：%s", name, res.StatusCode, body)
		}
	}
	// 问得太快的不给
	e.web.LastMentions(2)
	for _, want := range []int{http.StatusOK, http.StatusOK, http.StatusNoContent} {
		res, _ = ask(me, "t=0&q=moc")
		expect(t, res, want)
	}
}

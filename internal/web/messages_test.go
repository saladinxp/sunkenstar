package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// TestMessagesFlow 测网页上的私信：个人主页的入口、开对话、发消息（普通提交和 HTMX）、信封数字和标题、
// 实时推送、取新消息、往前翻、删除对话、设置页关掉私信、各种不能发的情况。
func TestMessagesFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	reg("站长")
	alice, bob, carol, guest := reg("alice"), reg("bob"), reg("carol"), e.client(false)

	badge := func(c *http.Client, n string) {
		t.Helper()
		res, html := e.do(c, "GET", "/notifications/dm", nil, nil)
		expect(t, res, http.StatusOK)
		if n == "" {
			if strings.Contains(html, "bell-count") {
				t.Fatalf("信封上不该有数字：%s", html)
			}
			return
		}
		if !strings.Contains(html, `<span class="bell-count" aria-hidden="true">`+n+`</span>`) {
			t.Fatalf("信封上应该是 %s：%s", n, html)
		}
	}

	// 没登录：信封片段 204，私信页去登录，个人主页上没有"发私信"。
	res, _ := e.do(guest, "GET", "/notifications/dm", nil, nil)
	expect(t, res, http.StatusNoContent)
	res, _ = e.do(guest, "GET", "/messages/bob", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Fatalf("没登录看私信应该去登录页：%q", loc)
	}
	if _, html := e.do(guest, "GET", "/u/bob", nil, nil); strings.Contains(html, "/messages/bob") {
		t.Fatal("游客看不到发私信")
	}

	// 登录以后：页头有信封，别人的主页上有"发私信"，自己的没有。
	_, html := e.do(alice, "GET", "/u/bob", nil, nil)
	contains(t, "个人主页", html, `id="dm-badge"`, `hx-trigger="every 120s, dm from:body delay:400ms"`, `href="/messages/bob"`, "发私信")
	if _, html = e.do(alice, "GET", "/u/alice", nil, nil); strings.Contains(html, `class="btn btn-ghost btn-sm dm-btn"`) {
		t.Fatal("自己的主页上不给自己发私信")
	}

	// 空的收件箱；写给谁：找不到人、写自己、找到了跳过去。
	_, html = e.do(alice, "GET", "/messages", nil, nil)
	contains(t, "空收件箱", html, "暂无私信", `name="to"`, `<meta name="robots" content="noindex`)
	res, html = e.do(alice, "GET", "/messages?to=nobody", nil, nil)
	expect(t, res, http.StatusNotFound)
	contains(t, "找不到人", html, "未找到该用户", `value="nobody"`)
	res, html = e.do(alice, "GET", "/messages?to=alice", nil, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "写给自己", html, "不能给自己发私信")
	res, _ = e.do(alice, "GET", "/messages?to=BOB", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/messages/bob" {
		t.Fatalf("找到人跳到对话页：%q", loc)
	}
	// 大小写不对时跳到正规地址；给自己的对话回到列表；没有这个人 404。
	res, _ = e.do(alice, "GET", "/messages/BOB", nil, nil)
	if expect(t, res, http.StatusSeeOther); res.Header.Get("Location") != "/messages/bob" {
		t.Fatalf("大小写：%q", res.Header.Get("Location"))
	}
	res, _ = e.do(alice, "GET", "/messages/alice", nil, nil)
	if expect(t, res, http.StatusSeeOther); res.Header.Get("Location") != "/messages" {
		t.Fatalf("自己：%q", res.Header.Get("Location"))
	}
	res, _ = e.do(alice, "GET", "/messages/nobody", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 还没说过话的对话页。
	_, html = e.do(alice, "GET", "/messages/bob", nil, nil)
	contains(t, "新对话", html, "你与 bob 暂无私信往来", `id="dm-body"`, `hx-post="/messages/bob"`, `hx-get="/messages/bob/new"`, `data-dm-after="0"`)
	if strings.Contains(html, "删除对话") {
		t.Fatal("还没有消息时没有删除对话")
	}

	// bob 先连上推送；alice 普通提交发第一条。
	bl := e.live(bob, "/live")
	bl.next(t)
	res, _ = e.do(alice, "POST", "/messages/bob", url.Values{"body": {"你好 **bob**\n/roll 1d6"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !regexp.MustCompile(`^/messages/bob#m\d+$`).MatchString(loc) {
		t.Fatalf("发完回到对话页这一条：%q", loc)
	}
	if m := bl.next(t); m != "event: dm\ndata: {}" {
		t.Fatalf("私信推送不对：%q", m)
	}
	badge(bob, "1")
	badge(alice, "")
	e.do(bob, "GET", "/notifications", nil, nil) // 先把注册送的新勋章看掉，铃铛上没有数字
	if _, html = e.do(bob, "GET", "/", nil, nil); !strings.Contains(html, "<title>(1) ") {
		t.Fatal("标题上带着未读私信")
	}

	// bob 的收件箱：有新消息的对话带底色和点。
	res, html = e.do(bob, "GET", "/messages", nil, nil)
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("收件箱不缓存：%q", cc)
	}
	contains(t, "收件箱", html, `class="dm-conv dm-conv-new"`, `href="/messages/alice"`, "你好 bob", `class="notif-dot"`)
	_, html = e.do(alice, "GET", "/messages", nil, nil)
	contains(t, "发件人的收件箱", html, "你：你好 bob")

	// bob 打开对话：看到了就算读了。alice 收到 dm 推送（别的标签页的信封也要刷新）不需要，这里只看 bob 自己的。
	res, html = e.do(bob, "GET", "/messages/alice", nil, nil)
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("对话页不缓存：%q", cc)
	}
	contains(t, "对话页", html, "<strong>bob</strong>", `class="dice"`, `class="dm-msg dm-theirs"`, "删除对话", "和 alice 的对话从这里开始")
	if m := bl.next(t); m != "event: dm\ndata: {}" {
		t.Fatalf("读了以后告诉自己的其他标签页：%q", m)
	}
	badge(bob, "")
	mid := regexp.MustCompile(`data-dm-after="(\d+)"`).FindStringSubmatch(html)
	if mid == nil || mid[1] == "0" {
		t.Fatal("对话页要带着最新一条的 ID")
	}

	// bob 用 HTMX 回：返回 after 之后的消息片段，追加到列表末尾。
	res, html = e.do(bob, "POST", "/messages/alice", url.Values{"body": {"在的"}, "after": {mid[1]}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "HTMX 发送", html, `class="dm-msg dm-mine"`, "在的", `class="dm-day"`)
	if strings.Contains(html, "<html") || strings.Contains(html, "你好") {
		t.Fatalf("只返回新的这一条：%s", html)
	}
	// 出错时把错误放进输入框下面。
	res, html = e.do(bob, "POST", "/messages/alice", url.Values{"body": {"   "}}, hx)
	if res.Header.Get("HX-Retarget") != "#dm-error" || !strings.Contains(html, "内容不能为空") {
		t.Fatalf("HTMX 出错：%v %s", res.Header, html)
	}
	// 普通提交出错：整页带着错误和写好的内容。
	res, html = e.do(bob, "POST", "/messages/alice", url.Values{"body": {strings.Repeat("长", forum.MaxMessageRunes+1)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "太长", html, "私信最多 2000 个字", "长长长")

	// alice 那边：取新消息（推送以后来取的），没有新的时 204。
	res, html = e.do(alice, "GET", "/messages/bob/new?after="+mid[1], nil, hx)
	expect(t, res, http.StatusOK)
	contains(t, "取新消息", html, "在的", `class="dm-msg dm-theirs"`)
	badge(alice, "") // 取到了就算读过
	last := regexp.MustCompile(`data-mid="(\d+)"`).FindAllStringSubmatch(html, -1)
	res, _ = e.do(alice, "GET", "/messages/bob/new?after="+last[len(last)-1][1], nil, hx)
	expect(t, res, http.StatusNoContent)
	res, _ = e.do(alice, "GET", "/messages/bob/new?after=1", nil, nil)
	expect(t, res, http.StatusSeeOther) // 不是 HTMX 回对话页
	res, _ = e.do(carol, "GET", "/messages/bob/new?after=0", nil, hx)
	expect(t, res, http.StatusNoContent) // carol 和 bob 没有对话

	// 往前翻：站长（不受频率限制）给 carol 发够两页，最上面有"更早的消息"，就地加载返回再早的一段。
	cu, _ := e.svc.UserByName(ctx, "carol")
	staff, _ := e.svc.UserByName(ctx, "站长")
	for i := range forum.MessagesPerPage + 5 {
		if _, _, err := e.svc.SendMessage(ctx, staff, cu, "第 "+strconv.Itoa(i+1)+" 条"); err != nil {
			t.Fatal(err)
		}
	}
	sp := "/messages/" + url.PathEscape("站长")
	_, html = e.do(carol, "GET", sp, nil, nil)
	older := regexp.MustCompile(`hx-get="(/messages/[^"]+/older\?before=\d+)"`).FindStringSubmatch(html)
	if older == nil || !strings.Contains(html, "第 45 条") || strings.Contains(html, ">第 5 条<") {
		t.Fatalf("消息多了要有更早的消息：%s", html)
	}
	res, html = e.do(carol, "GET", older[1], nil, hx)
	expect(t, res, http.StatusOK)
	contains(t, "往前翻", html, "第 1 条", "第 5 条")
	if strings.Contains(html, "dm-older") {
		t.Fatal("翻到头了，没有再早的")
	}
	res, _ = e.do(carol, "GET", older[1], nil, nil)
	if expect(t, res, http.StatusSeeOther); !strings.Contains(res.Header.Get("Location"), "?before=") {
		t.Fatal("没开 JS 时翻到前一页")
	}
	_, html = e.do(carol, "GET", strings.Replace(older[1], "/older", "", 1), nil, nil)
	contains(t, "前一页", html, "返回最新消息", "第 1 条")
	if strings.Contains(html, `hx-trigger="dm from:body"`) {
		t.Fatal("看旧消息时不实时追加")
	}

	// 删除对话：自己这边没了，对方那边还在。
	res, _ = e.do(alice, "POST", "/messages/bob/clear", nil, nil)
	if expect(t, res, http.StatusSeeOther); res.Header.Get("Location") != "/messages" {
		t.Fatal("删完回到列表")
	}
	if _, html = e.do(alice, "GET", "/messages", nil, nil); strings.Contains(html, `href="/messages/bob"`) {
		t.Fatal("删掉的对话不在 alice 的列表里")
	}
	if _, html = e.do(bob, "GET", "/messages", nil, nil); !strings.Contains(html, `href="/messages/alice"`) {
		t.Fatal("bob 那边还在")
	}

	// 设置页：bob 关掉私信，carol 发不了，对话页上说明原因；站长能发。
	_, html = e.do(bob, "GET", "/settings/privacy", nil, nil)
	contains(t, "设置页", html, `id="privacy"`, `name="dm_open" value="1" checked`)
	res, _ = e.do(bob, "POST", "/settings/dm", url.Values{"dm_open": {"0"}}, nil)
	if expect(t, res, http.StatusSeeOther); res.Header.Get("Location") != "/settings/privacy?dm=1#privacy" {
		t.Fatalf("保存以后回到设置页这一节：%q", res.Header.Get("Location"))
	}
	_, html = e.do(bob, "GET", "/settings/privacy?dm=1", nil, nil)
	contains(t, "保存以后", html, "已保存", `name="dm_open" value="0" checked`)
	_, html = e.do(carol, "GET", "/messages/bob", nil, nil)
	contains(t, "关掉了", html, "bob 未开启私信", `class="dm-cant"`)
	if strings.Contains(html, `id="dm-body"`) {
		t.Fatal("发不了时没有输入框")
	}
	res, html = e.do(carol, "POST", "/messages/bob", url.Values{"body": {"hi"}}, hx)
	if res.Header.Get("HX-Retarget") != "#dm-error" || !strings.Contains(html, "对方未开启私信") {
		t.Fatalf("关掉了还硬发：%s", html)
	}
	// alice 和 bob 之间 bob 说过话：alice 还能回。
	if _, html = e.do(alice, "GET", "/messages/bob", nil, nil); !strings.Contains(html, `id="dm-body"`) {
		t.Fatal("bob 说过话的对话里 alice 还能回")
	}

	// 被禁言的人看到原因。
	if _, _, err := e.svc.Restrict(ctx, staff, cu.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(carol, "GET", "/messages/alice", nil, nil)
	contains(t, "禁言", html, "你已被禁言，暂时无法发送私信（与版主、管理员的已有对话仍可回复）")

	// 机器人别来。
	_, html = e.do(guest, "GET", "/robots.txt", nil, nil)
	contains(t, "robots", html, "Disallow: /messages")
}

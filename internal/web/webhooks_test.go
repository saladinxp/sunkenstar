package web_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/web"
)

// hookSink 是收通知的程序，status 是它回什么。
type hookSink struct {
	*httptest.Server
	got    chan hookGot
	status atomic.Int32
}

type hookGot struct {
	code int // 回了什么
	head http.Header
	raw  []byte
	v    map[string]any
}

func newHookSink(t *testing.T) *hookSink {
	k := &hookSink{got: make(chan hookGot, 100)}
	k.status.Store(200)
	k.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g := hookGot{head: r.Header, code: int(k.status.Load())}
		g.raw, _ = io.ReadAll(r.Body)
		_ = json.Unmarshal(g.raw, &g.v)
		w.WriteHeader(g.code)
		k.got <- g
	}))
	t.Cleanup(k.Close)
	return k
}

func (k *hookSink) next(t *testing.T, what string) hookGot {
	t.Helper()
	select {
	case g := <-k.got:
		return g
	case <-time.After(10 * time.Second):
		t.Fatalf("%s：没收到通知", what)
		return hookGot{}
	}
}

func (g hookGot) at(path string) any {
	var v any = g.v
	for _, k := range strings.Split(path, ".") {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func (g hookGot) want(t *testing.T, what string, kv ...any) {
	t.Helper()
	for i := 0; i < len(kv); i += 2 {
		if got := g.at(kv[i].(string)); got != kv[i+1] {
			t.Errorf("%s：%s 是 %v，应为 %v", what, kv[i], got, kv[i+1])
		}
	}
}

func hookThreadID(t *testing.T, path string) int {
	t.Helper()
	id, err := strconv.Atoi(strings.TrimPrefix(path, "/t/"))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// runHooks 打开 w 的后台任务，返回的函数像关程序那样停掉它。
func runHooks(t *testing.T, w *web.Server) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w.StartBackground(ctx)
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			save, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			w.SaveHooks(save)
			if save.Err() != nil {
				t.Error("群通知的后台任务没停下来")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

var hookIDRe = regexp.MustCompile(`id="hook-([0-9a-f]{12})"`)

func TestWebhooks(t *testing.T) {
	const site = "http://forum.example.com"
	e := newEnvArgs(t, "--base-url", site)
	e.web.SetHookPace([]time.Duration{5 * time.Millisecond, 5 * time.Millisecond}, 0)
	ctx := context.Background()
	runHooks(t, e.web)
	k := newHookSink(t)
	admin, cat := regUser(t, e, "站长"), regUser(t, e, "阿猫")

	res, _ := e.do(cat, "GET", "/admin/webhooks", nil, nil)
	expect(t, res, 403)
	res, _ = e.do(cat, "POST", "/admin/webhooks", url.Values{"name": {"x"}, "url": {k.URL}, "event": {forum.HookPost}}, nil)
	expect(t, res, 403)
	res, html := e.do(admin, "POST", "/admin/webhooks", url.Values{"name": {"我的程序"}, "url": {"http://example.com/x"}, "event": {forum.HookPost}}, nil)
	expect(t, res, 422)
	contains(t, "地址不对", html, "仅本机和内网地址可使用 http://", `value="http://example.com/x"`, `value="post.created" checked`)
	notContains(t, "留着勾的", html, `value="thread.created" checked`)

	all := url.Values{"name": {"我的程序"}, "url": {k.URL + "/in?key=SECRETKEY"}, "event": forum.WebhookEvents}
	res, _ = e.do(admin, "POST", "/admin/webhooks", all, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "GET", strings.SplitN(res.Header.Get("Location"), "#", 2)[0], nil, nil)
	expect(t, res, 200)
	contains(t, "已添加。", html, "已添加。", "我的程序", "本次启动以来尚未发送", "签名密钥")
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("页面上有密钥，不该让浏览器存")
	}
	id := hookIDRe.FindStringSubmatch(html)[1]
	ws, _ := e.svc.Webhooks(ctx)
	secret := ws[0].Secret

	// 发一条试试
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id+"/test", nil, nil)
	expect(t, res, 303)
	g := k.next(t, "试发")
	g.want(t, "试发", "event", "ping", "site.url", site)
	if g.head.Get("X-SunkenStar-Signature") != hook.Sign(secret, g.raw) || g.head.Get("X-SunkenStar-Delivery") != g.v["id"] || !strings.HasPrefix(g.head.Get("User-Agent"), "SunkenStar/") {
		t.Errorf("请求头不对：%v", g.head)
	}
	k.status.Store(410)
	res, html = e.do(admin, "POST", "/admin/webhooks/"+id+"/test", nil, nil)
	expect(t, res, 200)
	contains(t, "没送到", html, "对方不识别这个地址", "（410）。", `class="pg-num-bad"`)
	k.next(t, "试发没成")
	k.status.Store(200)

	// 新主题、回帖、注册
	res, _ = e.do(cat, "POST", "/new", url.Values{"board": {"1"}, "title": {"大家好 <b>"}, "body": {"第一次来 ||剧透的话||"}}, nil)
	expect(t, res, 303)
	th := strings.SplitN(res.Header.Get("Location"), "#", 2)[0]
	g = k.next(t, "新主题")
	g.want(t, "新主题", "event", "thread.created", "data.thread.title", "大家好 <b>", "data.thread.url", site+th, "data.thread.author", "阿猫", "data.post.floor", 1.0)
	if s, _ := g.at("data.post.excerpt").(string); !strings.HasPrefix(s, "第一次来") || strings.Contains(s, "剧透的话") {
		t.Errorf("开头一段：%q", s)
	}
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"欢迎"}}, nil)
	expect(t, res, 303)
	k.next(t, "回帖").want(t, "回帖", "event", "post.created", "data.post.author", "站长", "data.post.excerpt", "欢迎", "data.post.floor", 2.0)
	dog := regUser(t, e, "阿狗")
	g = k.next(t, "注册")
	g.want(t, "注册", "event", "user.registered", "data.user.name", "阿狗")
	if strings.Contains(string(g.raw), "@") {
		t.Errorf("不能带邮箱：%s", g.raw)
	}

	op, _ := e.svc.PostAt(ctx, hookThreadID(t, th), 1)
	hookMore(t, e, k, th, op)

	// 举报
	res, _ = e.do(dog, "POST", "/p/"+strconv.Itoa(op.ID)+"/report", url.Values{"reason": {"spam"}, "note": {"像广告"}}, nil)
	expect(t, res, 303)
	k.next(t, "举报").want(t, "举报", "event", "report.created", "data.report.reason", "spam", "data.report.note", "像广告", "data.report.url", site+"/admin/reports", "data.thread.title", "大家好 <b>")

	// 举报的人够多，先藏起来了：说一声藏了，不说是哪个帖子
	res, _ = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"2"}, "days": {"0"}}, nil)
	expect(t, res, 303)
	pig := regUser(t, e, "阿猪")
	k.next(t, "注册")
	res, _ = e.do(pig, "POST", "/p/"+strconv.Itoa(op.ID)+"/report", url.Values{"reason": {"spam"}}, nil)
	expect(t, res, 303)
	g = k.next(t, "藏起来了")
	g.want(t, "藏起来了", "event", "report.created", "data.report.hidden", true, "data.thread", nil, "data.post", nil)
	k.next(t, "藏起来也算删了").want(t, "藏起来也算删了", "event", "post.deleted", "data.deleted.thread_id", float64(op.ThreadID), "data.deleted.post_id", nil)
	res, _ = e.do(admin, "POST", "/admin/reports/"+strconv.Itoa(op.ID)+"/dismiss", nil, nil)
	expect(t, res, 303)

	// 匿名版块写代号；只有登录才能看的版块不说
	for _, b := range []url.Values{
		{"slug": {"hole"}, "name": {"树洞"}, "color": {"plum"}, "anonymous": {"1"}},
		{"slug": {"inner"}, "name": {"内部"}, "color": {"plum"}, "view_access": {"members"}},
	} {
		res, _ = e.do(admin, "POST", "/admin/boards", b, nil)
		expect(t, res, 303)
	}
	bs, _ := e.svc.Boards(ctx)
	board := map[string]string{}
	for _, b := range bs {
		board[b.Slug] = strconv.Itoa(b.ID)
	}
	res, _ = e.do(dog, "POST", "/new", url.Values{"board": {board["inner"]}, "title": {"内部的事"}, "body": {"别往外说"}}, nil)
	expect(t, res, 303)
	inner := strings.SplitN(res.Header.Get("Location"), "#", 2)[0]
	op, _ = e.svc.PostAt(ctx, hookThreadID(t, inner), 1)
	in, err := e.svc.AddComment(ctx, mustUser(t, e, "阿狗"), op.ID, "也别往外说", 0) // 内部的楼中楼，发了删了都没有通知
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DeleteComment(ctx, mustUser(t, e, "阿狗"), in.ID); err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(cat, "POST", "/p/"+strconv.Itoa(op.ID)+"/report", url.Values{"reason": {"abuse"}}, nil)
	expect(t, res, 303)
	g = k.next(t, "内部版块里的举报") // 内部的新主题没有通知，下一条就是举报
	g.want(t, "内部版块里的举报", "event", "report.created", "data.thread", nil, "data.post", nil)
	if strings.Contains(string(g.raw), "内部") || strings.Contains(string(g.raw), "别往外说") {
		t.Errorf("内部版块的内容出去了：%s", g.raw)
	}
	res, _ = e.do(dog, "POST", "/new", url.Values{"board": {board["hole"]}, "title": {"悄悄说"}, "body": {"一件事"}}, nil)
	expect(t, res, 303)
	g = k.next(t, "匿名主题")
	g.want(t, "匿名主题", "event", "thread.created", "data.thread.anonymous", true)
	if strings.Contains(string(g.raw), "阿狗") || g.at("data.post.author") == "" {
		t.Errorf("匿名主题要写代号：%s", g.raw)
	}
	op, _ = e.svc.PostAt(ctx, int(g.at("data.thread.id").(float64)), 1)
	if in, err = e.svc.AddComment(ctx, mustUser(t, e, "阿狗"), op.ID, "补一句", 0); err != nil {
		t.Fatal(err)
	}
	k.next(t, "匿名的楼中楼")
	if _, err = e.svc.AddComment(ctx, mustUser(t, e, "阿猪"), op.ID, "抱抱", in.ID); err != nil {
		t.Fatal(err)
	}
	g = k.next(t, "回匿名的楼中楼")
	g.want(t, "回匿名的楼中楼", "event", "comment.created", "data.comment.excerpt", "抱抱", "data.comment.author_id", nil, "data.comment.reply_to_author", g.at("data.thread.author"))
	if strings.Contains(string(g.raw), "阿狗") || strings.Contains(string(g.raw), "阿猪") || g.at("data.comment.author") == "" || g.at("data.comment.author") == g.at("data.thread.author") {
		t.Errorf("匿名的楼中楼要写代号：%s", g.raw)
	}

	// 等审核的只说有，不带内容
	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"all"}, "posts": {"3"}, "days": {"0"}}, nil)
	expect(t, res, 303)
	res, _ = e.do(cat, "POST", "/new", url.Values{"board": {"1"}, "title": {"没审过的标题"}, "body": {"没审过的正文"}}, nil)
	expect(t, res, 303)
	g = k.next(t, "等审核")
	g.want(t, "等审核", "event", "held.created", "data.held.kind", "thread", "data.held.url", site+"/admin/review")
	if strings.Contains(string(g.raw), "没审过") {
		t.Errorf("没审过的内容出去了：%s", g.raw)
	}

	// 对方出错会一直再试，编号不变；页面上写着没送到、几点再试；好了就补上，后面的跟着来
	k.status.Store(500)
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"对方挂了"}}, nil)
	expect(t, res, 303)
	first := k.next(t, "第一次")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) { // 收到以后，这边记下来要一小会儿
		if _, html = e.do(admin, "GET", "/admin/webhooks", nil, nil); strings.Contains(html, "未送达：对方出现错误") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("页面上应该写着没送到")
		}
	}
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"还挂着"}}, nil)
	expect(t, res, 303)
	tries, done := 1, map[any]int{}
	for tries < 2 { // 来了新的就马上再试第一条。等它真的试过了，对方才好起来
		if g := k.next(t, "还挂着的时候再试"); g.v["id"] == first.v["id"] {
			tries++
		}
	}
	k.status.Store(200)
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"已保存"}}, nil)
	expect(t, res, 303)
	for len(done) < 3 { // 正好在它拿后面的去试的时候好了，后面的会先到，这里不管先后（见 TestWebhookDown）
		g := k.next(t, "再试")
		if g.v["id"] == first.v["id"] {
			if tries++; string(g.raw) != string(first.raw) {
				t.Errorf("重发的和第一次的不一样：%s", g.raw)
			}
		}
		if g.code == 200 {
			done[g.at("data.post.excerpt")]++
		}
	}
	if tries < 3 || done["对方挂了"] != 1 || done["还挂着"] != 1 || done["已保存"] != 1 {
		t.Errorf("第一条试了 %d 次，送到的：%v", tries, done)
	}
	if logs := e.logs.String(); strings.Contains(logs, "SECRETKEY") || strings.Contains(logs, secret) || !strings.Contains(logs, "Webhook 没送到") {
		t.Error("日志里不能有地址和密钥，要有没送到")
	}

	// 停用以后不发，启用又发；改名字不影响密钥；删掉
	other := newHookSink(t) // 一直开着的另一个：它收到了，说明这件事已经看过了
	res, _ = e.do(admin, "POST", "/admin/webhooks", url.Values{"name": {"另一个"}, "url": {other.URL}, "event": {forum.HookPost}}, nil)
	expect(t, res, 303)
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id+"/toggle", nil, nil)
	expect(t, res, 303)
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"停用时的"}}, nil)
	expect(t, res, 303)
	other.next(t, "停用时的").want(t, "停用时的", "data.post.excerpt", "停用时的")
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id, url.Values{"name": {"新名字"}, "url": {k.URL}, "event": {forum.HookPost}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", "/admin/webhooks", nil, nil)
	contains(t, "改了名字还是停用的", html, "新名字", "已停用", secret)
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id+"/toggle", nil, nil)
	expect(t, res, 303)
	res, _ = e.do(admin, "POST", th+"/reply", url.Values{"body": {"又启用了"}}, nil)
	expect(t, res, 303)
	k.next(t, "又启用了").want(t, "又启用了", "data.post.excerpt", "又启用了")
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id+"/delete", nil, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	expect(t, res, 200)
	contains(t, "删掉了", html, "已删除。")
	notContains(t, "删掉了", html, "新名字")
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+id+"/test", nil, nil)
	expect(t, res, 404)
	select {
	case g := <-k.got:
		t.Errorf("多发了一条：%s", g.raw)
	default:
	}
}

// hookMore 看改帖、点表情、楼中楼、打赏、签到、升级、加精、删帖、采纳各发一条。th 是阿猫发的主题。
func hookMore(t *testing.T, e *env, k *hookSink, th string, op *ent.Post) {
	t.Helper()
	ctx := context.Background()
	boss, cat := mustUser(t, e, "站长"), mustUser(t, e, "阿猫")
	do := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(what, err)
		}
	}
	_, err := e.svc.EditPost(ctx, cat, op.ID, "大家好 <b>", "改过的正文")
	do("改帖", err)
	k.next(t, "改帖").want(t, "改帖", "event", "post.updated", "data.post.excerpt", "改过的正文", "data.by.name", "阿猫", "data.post.author_id", float64(cat.ID), "data.thread.author_id", float64(cat.ID))
	_, err = e.svc.ToggleReaction(ctx, boss, op.ID, "👍")
	do("点表情", err)
	k.next(t, "点表情").want(t, "点表情", "event", "post.reacted", "data.reaction", "👍", "data.by.name", "站长", "data.post.floor", 1.0)
	_, err = e.svc.ToggleReaction(ctx, boss, op.ID, "👍") // 取消不发
	do("取消表情", err)
	c, err := e.svc.AddComment(ctx, boss, op.ID, "写得好 @阿猫", 0)
	do("楼中楼", err)
	k.next(t, "楼中楼").want(t, "楼中楼", "event", "comment.created", "data.comment.id", float64(c.ID), "data.comment.author", "站长", "data.comment.author_id", float64(boss.ID),
		"data.comment.excerpt", "写得好 @阿猫", "data.comment.reply_to_author", nil, "data.comment.url", "http://forum.example.com"+th+"?page=1&c="+strconv.Itoa(c.ID)+"#c"+strconv.Itoa(c.ID),
		"data.post.id", float64(op.ID), "data.post.author", "阿猫", "data.thread.title", "大家好 <b>", "data.by", nil)
	back, err := e.svc.AddComment(ctx, cat, op.ID, "谢谢", c.ID)
	do("回楼中楼", err)
	k.next(t, "回楼中楼").want(t, "回楼中楼", "data.comment.author", "阿猫", "data.comment.reply_to_author", "站长")
	_, err = e.svc.DeleteComment(ctx, boss, back.ID)
	do("删楼中楼", err)
	x := k.next(t, "删楼中楼")
	x.want(t, "删楼中楼", "event", "comment.deleted", "data.deleted.comment_id", float64(back.ID), "data.deleted.post_id", float64(op.ID), "data.deleted.thread_id", float64(op.ThreadID),
		"data.deleted.floor", 1.0, "data.comment", nil, "data.post", nil)
	if strings.Contains(string(x.raw), "谢谢") || strings.Contains(string(x.raw), "阿猫") {
		t.Errorf("删掉的内容出去了：%s", x.raw)
	}
	_, err = e.svc.Checkin(ctx, boss)
	do("签到", err)
	k.next(t, "签到").want(t, "签到", "event", "user.checkin", "data.user.name", "站长", "data.streak", 1.0)
	_, err = e.svc.Tip(ctx, boss, op.ID, 5)
	do("打赏", err)
	k.next(t, "打赏").want(t, "打赏", "event", "post.tipped", "data.amount", 5.0, "data.by.id", float64(boss.ID))
	_, err = e.svc.SetFeatured(ctx, boss, op.ThreadID, true)
	do("加精", err)
	k.next(t, "加精").want(t, "加精", "event", "thread.featured", "data.thread.title", "大家好 <b>")
	_, err = e.svc.SetFeatured(ctx, boss, op.ThreadID, false) // 取消不发；精华帖被举报也不会先藏起来，后面要测
	do("取消加精", err)
	p, err := e.svc.PostAt(ctx, op.ThreadID, 2)
	do("二楼", err)
	_, _, err = e.svc.DeletePost(ctx, boss, p.ID, "")
	do("删楼", err)
	g := k.next(t, "删楼")
	g.want(t, "删楼", "event", "post.deleted", "data.deleted.thread_id", float64(op.ThreadID), "data.deleted.post_id", float64(p.ID), "data.deleted.floor", 2.0, "data.post", nil, "data.thread", nil)
	if strings.Contains(string(g.raw), "欢迎") || strings.Contains(string(g.raw), "大家好") {
		t.Errorf("删掉的内容出去了：%s", g.raw)
	}
}

// 注销了的人写的帖子还会有人回、有人点表情，推出去的不带他的编号：带了就能把他写的连起来。
func TestWebhookGone(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "http://forum.example.com")
	e.web.SetHookPace([]time.Duration{5 * time.Millisecond}, 0)
	ctx := context.Background()
	runHooks(t, e.web)
	k := newHookSink(t)
	regUser(t, e, "站长")
	regUser(t, e, "阿猫")
	boss, cat := mustUser(t, e, "站长"), mustUser(t, e, "阿猫")
	th, err := e.svc.CreateThread(ctx, cat, 1, "要走的人", "再见")
	if err != nil {
		t.Fatal(err)
	}
	op, err := e.svc.PostAt(ctx, th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteAccount(ctx, cat, "阿猫", "password-阿猫"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveWebhook(ctx, boss, forum.Webhook{Name: "我的程序", URL: k.URL, Events: []string{forum.HookReact, forum.HookComment}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ToggleReaction(ctx, boss, op.ID, "👍"); err != nil {
		t.Fatal(err)
	}
	k.next(t, "点表情").want(t, "点表情", "event", "post.reacted", "data.post.author", "已注销用户", "data.post.author_id", nil, "data.thread.author_id", nil, "data.by.id", float64(boss.ID))
	if _, err := e.svc.AddComment(ctx, boss, op.ID, "保重", 0); err != nil {
		t.Fatal(err)
	}
	k.next(t, "楼中楼").want(t, "楼中楼", "data.comment.author_id", float64(boss.ID), "data.post.author_id", nil, "data.thread.author_id", nil)
}

// 加一个的时候选现成的一套，或者一样一样选。
func TestWebhookSets(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	add := func(name, set string, events ...string) (int, string) {
		t.Helper()
		res, html := e.do(admin, "POST", "/admin/webhooks", url.Values{"name": {name}, "url": {"https://open.feishu.cn/open-apis/bot/v2/hook/x"}, "set": {set}, "event": events, "for": {"slack"}}, nil)
		if res.StatusCode == 303 {
			page, _, _ := strings.Cut(res.Header.Get("Location"), "#")
			_, html = e.do(admin, "GET", page, nil, nil)
		}
		return res.StatusCode, html
	}
	for _, x := range []struct {
		set  string
		want []string
	}{
		{"big", []string{forum.HookThread, forum.HookFeatured, forum.HookAccept}},
		{"mods", []string{forum.HookReport, forum.HookHeld, forum.HookUser}},
		{"all", forum.WebhookEvents},
		{"pick", []string{forum.HookTip}},
	} {
		n, html := add("到"+x.set, x.set, forum.HookTip) // 藏着的那几组开关也会交上来，选了现成的就不看它
		if n != 303 {
			t.Fatal(x.set, n)
		}
		contains(t, "加好了，点开着", html, "已添加。", "<details open", "飞书", "群内显示效果")
		ws, err := e.svc.Webhooks(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got := ws[len(ws)-1].Events
		if len(got) != len(x.want) || slices.ContainsFunc(x.want, func(k string) bool { return !slices.Contains(got, k) }) {
			t.Errorf("%s：%v，应为 %v", x.set, got, x.want)
		}
	}
	n, html := add("一样没选", "pick")
	if n != 422 {
		t.Fatal(n)
	}
	contains(t, "一样没选", html, `value="slack" checked`, `value="pick" checked`, "至少")

	// 没起名字的，是哪一家就叫什么，重了加个数；表单上接的顺手发一条试试
	for _, want := range []string{"飞书群", "飞书群 2"} {
		if n, html = add("", "big"); n != 303 {
			t.Fatal(n)
		}
		contains(t, "默认的名字", html, "<b>"+want+"</b>")
	}
	k := newHookSink(t)
	for _, x := range []struct {
		status int32
		want   []string
	}{{200, []string{"已送达", "<b>自己的程序</b>"}}, {500, []string{"已接入，但测试消息未送达：对方出现错误", "<b>自己的程序 2</b>"}}} {
		k.status.Store(x.status)
		res, html := e.do(admin, "POST", "/admin/webhooks", url.Values{"url": {k.URL}, "set": {"all"}, "for": {"json"}, "try": {"1"}}, nil)
		if res.StatusCode == 303 {
			_, html = e.do(admin, "GET", strings.SplitN(res.Header.Get("Location"), "#", 2)[0], nil, nil)
		}
		contains(t, "接上就试", html, x.want...)
		k.next(t, "接上就试").want(t, "接上就试", "event", "ping")
	}
	_, html = e.do(admin, "GET", "/admin/webhooks", nil, nil)
	contains(t, "默认发到大群", html, `value="big" checked`, "全部 16 项", "还有 13 项")
	notContains(t, "一开始哪家都没选", html, `value="feishu" checked`)
}

// hookSite 是测重启用的：同一个数据库，关掉一个再开一个。
type hookSite struct {
	*env
	admin *http.Client
	boss  *ent.User
	th    int
	id    string // 接的那个地址
}

func newHookSite(t *testing.T, url string) *hookSite {
	x := &hookSite{env: newEnvArgs(t, "--base-url", "http://forum.example.com")}
	x.web.SetHookPace([]time.Duration{time.Hour}, 0) // 没送到就一直等着再试，好在这时候关掉
	x.admin = regUser(t, x.env, "站长")
	x.boss = mustUser(t, x.env, "站长")
	ctx := context.Background()
	th, err := x.svc.CreateThread(ctx, x.boss, 1, "重启", "看看丢不丢")
	if err != nil {
		t.Fatal(err)
	}
	w, err := x.svc.SaveWebhook(ctx, x.boss, forum.Webhook{Name: "我的程序", URL: url, Events: []string{forum.HookPost}})
	if err != nil {
		t.Fatal(err)
	}
	x.th, x.id = th.ID, w.ID
	return x
}

// next 是重启以后的那个程序。
func (x *hookSite) next(t *testing.T) *web.Server {
	t.Helper()
	w, err := web.New(x.cfg, x.svc, slog.New(slog.NewTextHandler(x.logs, nil)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.SetHookPace([]time.Duration{5 * time.Millisecond}, 0)
	return w
}

func (x *hookSite) reply(t *testing.T, body string) {
	t.Helper()
	if _, err := x.svc.Reply(context.Background(), x.boss, x.th, body, 0); err != nil {
		t.Fatal(err)
	}
}

func (x *hookSite) wait(t *testing.T, what string, n int) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		w, err := x.svc.HookWaiting(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if w[x.id] == n {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s：还排着 %d 条，应为 %d", what, w[x.id], n)
		}
	}
}

// page 等后台那页上出现 text，返回整页。
func (x *hookSite) page(t *testing.T, text string) string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		_, html := x.do(x.admin, "GET", "/admin/webhooks", nil, nil)
		if strings.Contains(html, text) {
			return html
		}
		if time.Now().After(end) {
			t.Fatalf("页面上应该写着 %q", text)
		}
	}
}

// 重启、升级时没发完的，起来以后接着发：一条不少，先后不变，编号不变。
func TestWebhookRestart(t *testing.T) {
	k := newHookSink(t)
	k.status.Store(503)
	x := newHookSite(t, k.URL)
	stop := runHooks(t, x.web)
	x.reply(t, "一")
	first := k.next(t, "第一条")
	x.reply(t, "二")
	x.wait(t, "对方挂着", 2)
	stop()
	x.reply(t, "三") // 网页服务已经在关了，这时候还有人发出来
	save, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	x.web.SaveHooks(save)
	x.wait(t, "关掉以后", 3)
	select {
	case g := <-k.got:
		t.Fatalf("关掉以后还在发：%s", g.raw)
	default:
	}

	k.status.Store(200)
	w := x.next(t)
	runHooks(t, w)
	for i, body := range []string{"一", "二", "三"} {
		g := k.next(t, body)
		g.want(t, body, "event", "post.created", "data.post.excerpt", body)
		if i == 0 && (g.v["id"] != first.v["id"] || string(g.raw) != string(first.raw)) {
			t.Errorf("重新发的和上次的不一样：%s %s", g.raw, first.raw)
		}
	}
	x.wait(t, "发完了", 0)
	x.reply(t, "四")
	k.next(t, "照常").want(t, "照常", "data.post.excerpt", "四")
	x.wait(t, "也发完了", 0)
	if !strings.Contains(x.logs.String(), "接着发上次没发完的") {
		t.Error("日志里要说一声")
	}
}

// 群机器人也一样，积着的几条并成一条发，每条一段，先后不变。
func TestWebhookRestartChat(t *testing.T) {
	x := newHookSite(t, "https://open.feishu.cn/open-apis/bot/v2/hook/x")
	for _, s := range []string{"一", "二", "三"} {
		x.reply(t, s)
	}
	x.web.SaveHooks(context.Background()) // 后台任务一直没开：都存着
	x.wait(t, "存着", 3)
	got := make(chan string, 9)
	w := x.next(t)
	w.SetHookNet(roundTrip(func(r *http.Request) (*http.Response, error) {
		var v struct {
			Content struct{ Text string }
		}
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Error(err)
		}
		got <- v.Content.Text
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
	}))
	runHooks(t, w)
	x.wait(t, "发完了", 0)
	text := <-got
	a, b, c := strings.Index(text, "\n一\n"), strings.Index(text, "\n二\n"), strings.Index(text, "\n三\n")
	if a < 0 || b < a || c < b || strings.Count(text, "【") != 3 {
		t.Errorf("并成的一条不对：%q", text)
	}
	select {
	case s := <-got:
		t.Errorf("多发了一条：%q", s)
	default:
	}
}

// 关的时候正在往外发的，等它发完：断在半路对方可能已经收到了，下次又发一遍。
func TestWebhookStopWhileSending(t *testing.T) {
	in, out := make(chan bool), make(chan bool)
	n := atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		n.Add(1)
		in <- true
		<-out
	}))
	t.Cleanup(srv.Close)
	x := newHookSite(t, srv.URL)
	stop := runHooks(t, x.web)
	x.reply(t, "正在发")
	<-in
	time.AfterFunc(50*time.Millisecond, func() { close(out) })
	stop()
	x.wait(t, "发完才停的", 0)
	runHooks(t, x.next(t))
	time.Sleep(50 * time.Millisecond)
	if n.Load() != 1 {
		t.Errorf("发了 %d 遍", n.Load())
	}
}

// 放了超过一天的不发；关着的时候停用了的不发，也不留着。
func TestWebhookStale(t *testing.T) {
	k := newHookSink(t)
	x := newHookSite(t, k.URL)
	ctx := context.Background()
	old := func(at time.Time) {
		t.Helper()
		if err := x.db.HookJob.Create().SetHookID(x.id).SetEvent(forum.HookPost).SetDelivery("老的").SetPayload(`{"event":"old"}`).SetMessage("老的").SetCreatedAt(at).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	old(time.Now().Add(-49 * time.Hour))
	old(time.Now().Add(-25 * time.Hour))
	stop := runHooks(t, x.web)
	x.reply(t, "新的")
	k.next(t, "新的").want(t, "新的", "data.post.excerpt", "新的")
	x.wait(t, "老的删了", 0)
	_, html := x.do(x.admin, "GET", "/admin/webhooks", nil, nil)
	contains(t, "后台那页", html, "有 2 条超过一天仍未送达，已停止发送。")
	stop()

	old(time.Now())
	_, html = x.do(x.admin, "GET", "/admin/webhooks", nil, nil)
	contains(t, "后台那页", html, "还有 1 条在排队")
	ws, err := x.svc.Webhooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w := ws[0]
	w.Off = true
	if _, err := x.svc.SaveWebhook(ctx, x.boss, w); err != nil {
		t.Fatal(err)
	}
	runHooks(t, x.next(t))
	x.wait(t, "停用了的不留", 0)
	select {
	case g := <-k.got:
		t.Errorf("不该发的发了：%s", g.raw)
	default:
	}
}

// 对方一直不行：隔一阵再试，越隔越久，不是试几次就算了；站长试发送到了，不等到点就补上。
func TestWebhookDown(t *testing.T) {
	k := newHookSink(t)
	k.status.Store(502)
	x := newHookSite(t, k.URL)
	const steps = 4
	x.web.SetHookPace([]time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond, time.Hour}, 0)
	stop := runHooks(t, x.web)
	x.reply(t, "一")
	for range steps + 1 {
		k.next(t, "一").want(t, "一", "data.post.excerpt", "一")
	}
	x.page(t, "还有 1 条在排队，"+time.Now().Add(time.Hour).Format("2006-01-02 ")) // 开始等了
	x.reply(t, "二")                                                         // 刚试过，不会因为来了新的就又试
	x.wait(t, "都留着", 2)
	time.Sleep(50 * time.Millisecond)
	if len(k.got) > 0 {
		t.Fatal("该隔一小时再试")
	}
	contains(t, "后台那页", x.page(t, "还有 2 条在排队，"), "未送达：对方出现错误，请稍后再试（502）。")

	k.status.Store(200) // 修好了，站长点"发一条试试"
	res, _ := x.do(x.admin, "POST", "/admin/webhooks/"+x.id+"/test", nil, nil)
	expect(t, res, 303)
	k.next(t, "试发").want(t, "试发", "event", "ping")
	for _, s := range []string{"一", "二"} {
		k.next(t, s).want(t, s, "data.post.excerpt", s)
	}
	x.wait(t, "补完了", 0)
	stop()
	if logs := x.logs.String(); strings.Count(logs, "Webhook 没送到") != 1 || !strings.Contains(logs, "Webhook 又送到了") {
		t.Errorf("没送到只说一次，通了再说一声：%s", logs)
	}
}

// 等着再试的时候来了新的，离上次试过了一会儿就马上试，不用等到点。
func TestWebhookSoon(t *testing.T) {
	k := newHookSink(t)
	k.status.Store(502)
	x := newHookSite(t, k.URL)
	x.web.SetHookSoon(0)
	runHooks(t, x.web)
	x.reply(t, "三")
	k.next(t, "三")
	k.status.Store(200)
	x.page(t, "还有 1 条在排队，") // 开始等了
	x.reply(t, "四")
	for _, s := range []string{"三", "四"} {
		k.next(t, s).want(t, s, "data.post.excerpt", s)
	}
	x.wait(t, "又补完了", 0)
}

// 只有一条对方怎么都收不了、别的收得到：不让它挡着后面的。
func TestWebhookPoison(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Data struct{ Post struct{ Excerpt string } }
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, v.Data.Post.Excerpt)
		if v.Data.Post.Excerpt == "坏的" {
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(srv.Close)
	x := newHookSite(t, srv.URL)
	for _, s := range []string{"一", "坏的", "二", "三"} {
		x.reply(t, s)
	}
	x.web.SaveHooks(context.Background()) // 后台任务还没开：先都排上
	x.wait(t, "都排上了", 4)
	x.web.SetHookPace([]time.Duration{time.Millisecond}, 0)
	runHooks(t, x.web)
	x.wait(t, "都发完了", 0)
	x.reply(t, "四")
	x.wait(t, "照常", 0)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		s := strings.Join(got, " ")
		mu.Unlock()
		if strings.HasSuffix(s, "四") {
			if s != "一 坏的 坏的 坏的 二 坏的 三 四" {
				t.Errorf("发的先后：%s", s)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("卡住了：%s", s)
		}
	}
	x.wait(t, "一条不剩", 0)
}

// 对方说太快了、要等多久，就等多久：来了新的也不提前试，更不拿后面的去试。
func TestWebhookSlowDown(t *testing.T) {
	got := make(chan string, 99)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
		if len(got) == 6 { // 前几次没说要等多久
			w.Header().Set("Retry-After", "300")
		}
		w.WriteHeader(429)
	}))
	t.Cleanup(srv.Close)
	x := newHookSite(t, srv.URL)
	x.reply(t, "一")
	x.reply(t, "二")
	x.web.SaveHooks(context.Background()) // 后台任务还没开：先都排上
	x.web.SetHookPace([]time.Duration{time.Millisecond}, 0)
	x.web.SetHookSoon(0)
	runHooks(t, x.web)
	for end := time.Now().Add(10 * time.Second); len(got) < 6; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("只试了 %d 次", len(got))
		}
	}
	x.page(t, "还有 2 条在排队，")
	x.reply(t, "三")
	x.wait(t, "都留着", 3)
	time.Sleep(50 * time.Millisecond)
	if len(got) != 6 {
		t.Errorf("没等够就又发了：%d 次", len(got))
	}
	for range len(got) {
		if s := <-got; !strings.Contains(s, `"excerpt":"一"`) {
			t.Errorf("拿后面的去试了：%s", s)
		}
	}
}

// 没送到、等着再试的时候把地址删了：不再试，排着的也马上不留。
func TestWebhookDeleteWhileRetrying(t *testing.T) {
	k := newHookSink(t)
	k.status.Store(503)
	x := newHookSite(t, k.URL)
	runHooks(t, x.web)
	x.reply(t, "一")
	k.next(t, "第一次")
	x.reply(t, "二")
	x.wait(t, "等着再试", 2)
	res, _ := x.do(x.admin, "POST", "/admin/webhooks/"+x.id+"/delete", nil, nil)
	expect(t, res, 303)
	x.wait(t, "删了以后", 0)
	select {
	case g := <-k.got:
		t.Errorf("删了还在发：%s", g.raw)
	default:
	}
}

// 正在切换服务器时先不发：切过去了由新站发，没切成的恢复以后再发。
func TestWebhookFrozen(t *testing.T) {
	k := newHookSink(t)
	x := newHookSite(t, k.URL)
	x.reply(t, "切换前发的") // 后台任务还没开，先攒着
	gate := x.svc.Gate()
	if err := gate.Freeze(context.Background()); err != nil {
		t.Fatal(err)
	}
	runHooks(t, x.web)
	x.wait(t, "冻结着", 1)
	time.Sleep(50 * time.Millisecond)
	select {
	case g := <-k.got:
		t.Fatalf("冻结着还在发：%s", g.raw)
	default:
	}
	gate.Thaw()
	k.next(t, "恢复了").want(t, "恢复了", "data.post.excerpt", "切换前发的")
	x.wait(t, "发完了", 0)
}

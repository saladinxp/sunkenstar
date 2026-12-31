package web_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// fakeApp 是另一头的应用：记下论坛来问了什么，照 say 回话。
type fakeApp struct {
	*httptest.Server
	mu    sync.Mutex
	asked []obj
	key   string
	say   func(e obj) (int, string)
	cut   int // 接下来几次听完就把连接断掉，不回话
}

func newFakeApp(t *testing.T) *fakeApp {
	f := &fakeApp{say: func(obj) (int, string) { return 200, `{}` }}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		sum := sha256.Sum256([]byte(f.key))
		m := hmac.New(sha256.New, []byte(hex.EncodeToString(sum[:])))
		m.Write(raw)
		if r.Header.Get("X-SunkenStar-Signature") != "sha256="+hex.EncodeToString(m.Sum(nil)) {
			t.Error("签名不对：", string(raw))
		}
		var e obj
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Error(err)
		}
		f.asked = append(f.asked, e)
		if _, ok := r.Header["Idempotency-Key"]; ok {
			t.Error("只给自己看的头发出去了")
		}
		if f.cut > 0 {
			f.cut--
			c, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = c.Close()
			return
		}
		status, body := f.say(e)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeApp) reply(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.say = func(obj) (int, string) { return status, body }
}

// last 是来问的最后一件事，n 是一共问了几次按钮。
func (f *fakeApp) last() (e obj, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.asked {
		if x["event"] != "ping" {
			e, n = x, n+1
		}
	}
	return e, n
}

var hx = map[string]string{"HX-Request": "true"}

func cardID(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`/apps/cards/(\d+)/press`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("页面上没有能按的卡片")
	}
	return m[1]
}

// newCardApp 接上一个应用，照后台那张表单打开露面。
func newCardApp(t *testing.T, e *env, admin *http.Client, f *fakeApp, places []string, scopes ...string) (apiClient, *ent.App) {
	t.Helper()
	key, a := newWebApp(t, e, "站长", 100, scopes...)
	f.mu.Lock()
	f.key = key
	f.mu.Unlock()
	res, _ := e.do(admin, "POST", "/admin/apps/"+strconv.Itoa(a.ID)+"/face", url.Values{"place": places, "who": {"all"}, "pos": {"1"}, "card_url": {f.URL + "/forum"}}, nil)
	goesTo(t, "打开露面", res, fmt.Sprintf("/admin/apps?done=face_ok&app=%d#app-%d", a.ID, a.ID))
	a, err := e.svc.App(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return apiClient{e, key}, a
}

func TestCardPress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, bobc, guest := regUser(t, e, "站长"), regUser(t, e, "bob"), e.client(false)
	f := newFakeApp(t)
	_, page := e.do(guest, "GET", "/", nil, nil)
	lacksText(t, "没有应用的首页", page, "today-card xa")
	api, a := newCardApp(t, e, admin, f, []string{"home"}, forum.ScopeCoins)
	if me := api.call(200, "GET", "/me", nil); fmt.Sprint(at(me, "app", "card_places")) != "[home]" || !strings.Contains(fmt.Sprint(at(me, "scopes")), "card") {
		t.Fatal(me)
	}
	if got := api.call(422, "POST", "/cards", obj{"place": "home", "card": obj{"title": "转盘", "buttons": []obj{{"id": "spin"}}}}); at(got, "error", "fields", "card.buttons[0].text") == nil {
		t.Fatal(got)
	}
	if got := api.call(403, "POST", "/cards", obj{"place": "thread", "thread_id": 1, "card": obj{"title": "转盘"}}); at(got, "error", "code") != "place" {
		t.Fatal(got)
	}
	api.call(422, "POST", "/cards", obj{"place": "home", "card": "转盘"})
	api.call(200, "POST", "/cards", obj{"place": "home", "card": obj{"title": "幸运<b>转盘", "text": "**Mochi** 转中了 ==50 星砂==", "buttons": []obj{{"id": "spin", "text": "转一次", "note": "5 星砂"}}}})
	if got := api.call(200, "GET", "/cards", nil); at(got, "cards", "0", "place") != "home" {
		t.Fatal(got)
	}
	_, page = e.do(guest, "GET", "/", nil, nil) // 存着的首页也马上换
	contains(t, "首页", page, "幸运&lt;b&gt;转盘", "<b>Mochi</b>", `<b class="gold">50 星砂</b>`, "转一次")
	id := cardID(t, page)
	press := "/apps/cards/" + id + "/press"

	res, _ := e.do(guest, "POST", press, url.Values{"do": {"spin"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatal(res.Header.Get("Location"))
	}
	// 第一次：先问，不去打扰应用
	res, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "问一声", page, "首次使用“小卖部”", "获取你的身份", "扣除、增加你的星砂", `name="agree" value="1"`)
	if _, n := f.last(); n != 0 || strings.Contains(page, "<html") {
		t.Fatal("还没同意就去问了，或者回了整页", n)
	}
	// 同意了：换成应用回的那张，只这一下
	f.reply(200, `{"card":{"title":"转盘","number":{"before":"中了","value":"50","win":true},"buttons":[{"id":"spin","text":"再转一次"}]}}`)
	res, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}, "agree": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "结果", page, "中了", "<b>50</b>", "再转一次", `role="status"`)
	ev, n := f.last()
	bob := mustUser(t, e, "bob")
	if n != 1 || ev["event"] != "card.pressed" || at(ev, "data", "button") != "spin" || at(ev, "data", "card", "place") != "home" || at(ev, "data", "member", "id") != float64(bob.ID) || fmt.Sprint(at(ev, "data", "member", "allowed")) != "[coins]" {
		t.Fatal(ev)
	}
	_, page = e.do(bobc, "GET", "/", nil, nil)
	contains(t, "刷新以后", page, "<b>Mochi</b>")
	// 没这个按钮了，给他看新的，不去问
	e.do(bobc, "POST", press, url.Values{"do": {"gone"}}, hx)
	if _, m := f.last(); m != n {
		t.Fatal("没有的按钮也去问了")
	}
	// 留给他：刷新还在，别人看不到
	f.reply(200, `{"card":{"title":"转盘","text":"请明天再试"},"minutes":60}`)
	e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	_, page = e.do(bobc, "GET", "/", nil, nil)
	contains(t, "留着的", page, "请明天再试")
	_, page = e.do(guest, "GET", "/", nil, nil)
	lacksText(t, "别人", page, "请明天再试")
	api.call(200, "POST", "/cards", obj{"place": "home", "reset": true, "card": obj{"title": "转盘", "buttons": []obj{{"id": "spin", "text": "转一次"}}}})
	_, page = e.do(bobc, "GET", "/", nil, nil)
	lacksText(t, "重来了", page, "请明天再试")
	// 星砂不够
	f.reply(200, `{"need":500}`)
	_, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	contains(t, "不够", page, "需要 500 星砂，你当前有 "+strconv.Itoa(bob.Coins), `action="/checkin"`)

	// 应用扣了钱才出错：照账上的说；再试一次带着同一个编号
	f.mu.Lock()
	f.say = func(x obj) (int, string) {
		if _, _, err := e.svc.AppCoins(ctx, a, bob.ID, -5, x["id"].(string), "转盘"); err != nil {
			t.Error(err)
		}
		return 500, ""
	}
	f.mu.Unlock()
	if _, err := e.svc.AdjustCoins(ctx, mustUser(t, e, "站长"), bob.ID, 100, ""); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	contains(t, "扣了没结果", page, "应用当前没有响应", "应用已扣除 5 星砂", "再试一次")
	first, _ := f.last()
	_, front := e.do(guest, "GET", "/", nil, nil)
	contains(t, "别人看到的灰了", front, "应用当前没有响应，请稍后再试", "today-card xa bc-", " off")
	lacksText(t, "别人看到的灰了", front, press)
	again := formOf(page)
	f.reply(200, `{"card":{"title":"转盘","text":"补上了"}}`)
	_, page = e.do(bobc, "POST", press, again, hx)
	contains(t, "再试一次", page, "补上了")
	if second, _ := f.last(); second["id"] != first["id"] {
		t.Fatal("再试一次换了编号：", first["id"], second["id"])
	}
	// 编号是论坛自己给的才认，别人编的、给别的按钮的不认
	again.Set("key", "press_000000000000000000000000"+strings.Repeat("0", 16))
	e.do(bobc, "POST", press, again, hx)
	if x, _ := f.last(); x["id"] == again.Get("key") {
		t.Fatal("认了编出来的编号")
	}
	// 答得不对：说没回应，后台写着为什么；一次没扣也说清楚
	for body, why := range map[string]string{
		`<html>`:                                "返回的内容不是有效的 JSON",
		`{"card":{"title":"x","color":"pink"}}`: "返回的卡片有误，card.color：不存在此颜色",
		`{"card":{"title":"x","image":"https://evil.example/a.png"}}`: "返回的卡片有误，card.image",
	} {
		f.reply(200, body)
		_, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
		contains(t, body, page, "应用当前没有响应", "截至目前，星砂未扣除")
		_, page = e.do(admin, "GET", "/admin/apps", nil, nil)
		contains(t, "后台", page, why)
	}
	// 接着用的那条连接刚好被应用关了：自己换一条再问，编号不变
	f.reply(200, `{"card":{"title":"转盘","text":"换了一条"}}`)
	_, had := f.last()
	f.mu.Lock()
	f.cut = 1
	f.mu.Unlock()
	_, page = e.do(admin, "POST", press, url.Values{"do": {"spin"}, "agree": {"1"}}, hx) // 一个人连着只能点 10 下，换个人点
	contains(t, "连接断了", page, "换了一条")
	f.mu.Lock()
	x, y := f.asked[len(f.asked)-2], f.asked[len(f.asked)-1]
	f.mu.Unlock()
	if _, now := f.last(); now != had+2 || x["id"] != y["id"] {
		t.Fatal("该用同一个编号问两次：", now-had, x["id"], y["id"])
	}
	// 应用关了：连不上，说的是人话
	f.Close()
	_, page = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	contains(t, "关了", page, "应用当前没有响应", "星砂未扣除")
	_, page = e.do(admin, "GET", "/admin/apps", nil, nil)
	contains(t, "后台", page, "该地址当前没有运行中的程序")
	lacksText(t, "后台", page, "card.why_")
	if strings.Contains(e.logs.String(), api.tok) {
		t.Error("日志里有密钥")
	}

	// 不想看到它：就地能放回来，设置里也能
	hide := "/apps/" + strconv.Itoa(a.ID) + "/hide"
	_, page = e.do(bobc, "POST", hide, url.Values{"card": {id}}, hx)
	contains(t, "收起来", page, "以后不再显示“小卖部”", "恢复显示")
	_, page = e.do(bobc, "GET", "/", nil, nil)
	lacksText(t, "收起来以后", page, "today-card xa")
	_, page = e.do(bobc, "GET", "/settings/security", nil, nil)
	contains(t, "设置", page, "已隐藏的应用", hide)
	res, _ = e.do(bobc, "POST", hide, url.Values{"show": {"1"}}, nil)
	goesTo(t, "放回来", res, "/settings/security?app=shown#apps")
	_, page = e.do(guest, "GET", "/apps/"+strconv.Itoa(a.ID), nil, nil)
	contains(t, "它能做什么", page, "小卖部", "加减星砂", "你尚未同意该应用执行任何操作")

	// 站长先收起来：马上不见，那个地址也打不开
	res, _ = e.do(admin, "POST", "/admin/apps/"+strconv.Itoa(a.ID)+"/face", url.Values{"do": {"away"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", "/", nil, nil)
	lacksText(t, "收起来了", page, "today-card xa")
	res, _ = e.do(guest, "GET", "/apps/"+strconv.Itoa(a.ID), nil, nil)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bobc, "POST", press, url.Values{"do": {"spin"}}, hx)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bobc, "POST", "/admin/apps/"+strconv.Itoa(a.ID)+"/face", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
}

// 楼主放进自己的帖子：应用接住了才留下，没接住不留一张空的；看不到主题的人碰不到里面的卡片。
func TestCardInThread(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, bobc, evec := regUser(t, e, "站长"), regUser(t, e, "bob"), regUser(t, e, "eve")
	f := newFakeApp(t)
	api, a := newCardApp(t, e, admin, f, []string{"thread", "user"}, forum.ScopeMembers)
	th := e.postThread(bobc, "缺一个辅助", "周六晚上")
	link := "/t/" + strconv.Itoa(th)
	_, page := e.do(bobc, "GET", link, nil, nil)
	contains(t, "楼主", page, link+"/card")
	_, page = e.do(evec, "GET", link, nil, nil)
	lacksText(t, "别人", page, link+"/card")
	res, _ := e.do(evec, "GET", link+"/card", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, page = e.do(bobc, "GET", link+"/card", nil, nil)
	expect(t, res, http.StatusOK)
	lacksText(t, "每一样都有图标", page, `stroke-linejoin="round"></svg>`)
	contains(t, "选应用", page, "小卖部", "获取你的身份", "在你的主页上显示一行内容", "同意并放置")

	in := url.Values{"app": {strconv.Itoa(a.ID)}}
	f.reply(500, "")
	res, page = e.do(bobc, "POST", link+"/card", in, nil)
	expect(t, res, http.StatusBadGateway)
	contains(t, "没接住", page, "放置失败")
	if n, _ := e.svc.DB().AppCard.Query().Count(ctx); n != 0 {
		t.Fatal("留了一张空的")
	}
	f.reply(200, `{"card":{"title":"还差 1 个","buttons":[{"id":"join","text":"我来"}]}}`)
	res, _ = e.do(bobc, "POST", link+"/card", in, nil)
	goesTo(t, "放进来", res, link)
	ev, _ := f.last()
	if ev["event"] != "card.placed" || at(ev, "data", "card", "thread", "id") != float64(th) || !strings.HasSuffix(fmt.Sprint(at(ev, "data", "card", "thread", "url")), link) {
		t.Fatal(ev)
	}
	_, page = e.do(evec, "GET", link, nil, nil)
	contains(t, "帖子里", page, "还差 1 个", "我来")
	press := "/apps/cards/" + cardID(t, page) + "/press"
	api.call(200, "POST", "/cards", obj{"place": "thread", "thread_id": th, "card": obj{"title": "坐满了"}})
	_, page = e.do(evec, "GET", link, nil, nil)
	contains(t, "换了", page, "坐满了")
	// 主页上的一行，要本人同意过
	eve := mustUser(t, e, "eve")
	line := obj{"place": "user", "member_id": eve.ID, "card": obj{"title": "生存服", "text": "玩了", "number": obj{"value": "213"}}}
	if got := api.call(403, "POST", "/cards", line); at(got, "error", "code") != "not_allowed" {
		t.Fatal(got)
	}
	if err := e.svc.AllowApp(ctx, eve, a); err != nil {
		t.Fatal(err)
	}
	api.call(200, "POST", "/cards", line)
	_, page = e.do(bobc, "GET", "/u/eve", nil, nil)
	contains(t, "主页", page, "正在使用", "生存服", "213")
	lacksText(t, "别人的主页", page, "选择显示的应用")
	res, _ = e.do(evec, "POST", "/settings/apps/"+strconv.Itoa(a.ID)+"/card", url.Values{"show": {"0"}}, nil)
	goesTo(t, "收掉", res, "/settings/security?app=card_off#apps")
	_, page = e.do(bobc, "GET", "/u/eve", nil, nil)
	lacksText(t, "收掉以后", page, "正在使用")

	// 主题删了、挪到看不到的版块，卡片也碰不到
	b, err := e.svc.DB().Thread.UpdateOneID(th).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DB().Board.UpdateOneID(b.BoardID).SetViewAccess("staff").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(evec, "POST", press, url.Values{"do": {"join"}}, hx)
	expect(t, res, http.StatusNotFound)
	if err := e.svc.DB().Board.UpdateOneID(b.BoardID).SetViewAccess("all").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	take := strings.TrimSuffix(press, "press") + "remove"
	res, _ = e.do(evec, "POST", take, url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(bobc, "POST", take, url.Values{}, nil)
	goesTo(t, "拿掉", res, link)
	_, page = e.do(bobc, "GET", link, nil, nil)
	lacksText(t, "拿掉以后", page, "坐满了")
	contains(t, "又能放了", page, link+"/card")
}

// 站长先存好设置，再把程序开起来：存的时候问不到，卡片先灰着；程序一开就来放卡片，过几秒自己亮，不用等下一分钟。
func TestCardWakes(t *testing.T) {
	e := newEnv(t)
	admin, guest := regUser(t, e, "站长"), e.client(false)
	f := newFakeApp(t)
	f.reply(500, "")
	key, a := newWebApp(t, e, "站长", 0)
	f.mu.Lock()
	f.key = key
	f.mu.Unlock()
	res, _ := e.do(admin, "POST", "/admin/apps/"+strconv.Itoa(a.ID)+"/face", url.Values{"place": {"home"}, "who": {"all"}, "pos": {"1"}, "card_url": {f.URL + "/forum"}}, nil)
	goesTo(t, "存好了，它没开着", res, fmt.Sprintf("/admin/apps?done=face_down&app=%d#app-%d", a.ID, a.ID))
	f.reply(200, `{}`)
	put := obj{"place": "home", "card": obj{"title": "转盘", "buttons": []obj{{"id": "spin", "text": "转一次"}}}}
	for range 3 { // 一口气发几次，也只去看一次
		(apiClient{e, key}).call(200, "POST", "/cards", put)
	}
	_, page := e.do(guest, "GET", "/", nil, nil)
	contains(t, "还灰着", page, "应用当前没有响应，请稍后再试")
	for range 100 {
		if _, page = e.do(guest, "GET", "/", nil, nil); strings.Contains(page, "转一次") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	contains(t, "自己亮了", page, "转一次")
	lacksText(t, "自己亮了", page, "应用当前没有响应")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asked) != 2 {
		t.Errorf("问了 %d 次，应该是存的时候一次、醒的时候一次", len(f.asked))
	}
}

// 论坛装在 /forum 下面：传图接口给的完整地址认得出是自己的图，画出来的图、按钮、来问的网址都带前缀。
func TestCardSubPath(t *testing.T) {
	e := newEnvArgs(t, "--base-url", subBase)
	c := e.client(true)
	e.do(c, "POST", "/forum/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	f := newFakeApp(t)
	f.reply(200, `{"card":{"title":"转盘","text":"中了"}}`)
	key, a := newWebApp(t, e, "站长", 0)
	f.key = key
	res, _ := e.do(c, "POST", "/forum/admin/apps/"+strconv.Itoa(a.ID)+"/face", url.Values{"place": {"home"}, "who": {"all"}, "pos": {"1"}, "card_url": {f.URL + "/forum"}}, nil)
	expect(t, res, http.StatusOK) // 这个客户端跟着跳转
	api := apiClient{e, key}
	res, got := api.raw("POST", "/forum/api/v1/images", string(testPNG(t, 64, 48, color.RGBA{200, 80, 40, 255})), "Content-Type", "image/png")
	expect(t, res, http.StatusCreated)
	pic, _ := parseObj(t, got)["url"].(string)
	if !strings.HasPrefix(pic, subBase+"/uploads/") {
		t.Fatal(got)
	}
	body, _ := json.Marshal(obj{"place": "home", "card": obj{"title": "转盘", "image": pic, "buttons": []obj{{"id": "spin", "text": "转一次"}, {"text": "规则", "link": "/t/1"}}}})
	res, got = api.raw("POST", "/forum/api/v1/cards", string(body))
	if res.StatusCode != http.StatusOK {
		t.Fatal(got)
	}
	_, page := e.do(c, "GET", "/forum/", nil, nil)
	contains(t, "首页", page, `<img src="/forum/uploads/`, `action="/forum/apps/cards/`, `href="/forum/t/1"`)
	lacksText(t, "首页", page, `"/apps/cards/`, "/forum/forum/")
	press := "/forum/apps/cards/" + cardID(t, page) + "/press"
	_, page = e.do(c, "POST", press, url.Values{"do": {"spin"}}, hx)
	contains(t, "问一声", page, `action="/forum/apps/cards/`)
	_, page = e.do(c, "POST", press, url.Values{"do": {"spin"}, "agree": {"1"}}, hx)
	contains(t, "结果", page, "中了")
	ev, _ := f.last()
	if at(ev, "data", "member", "url") != subBase+"/u/"+url.PathEscape("站长") {
		t.Fatal(ev)
	}
	res, _ = e.do(c, "POST", "/forum/apps/"+strconv.Itoa(a.ID)+"/hide", url.Values{"show": {"1"}}, nil)
	if got := res.Request.URL.Path; got != "/forum/settings/security" {
		t.Fatal("放回来以后去了", got)
	}
}
